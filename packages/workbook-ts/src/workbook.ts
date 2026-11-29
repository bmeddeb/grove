// Headless TypeScript implementation of the Grove workbook contract. It mirrors
// the authoritative Go core (core/workbook) and is conformance-tested against the
// same shared corpus, so both implementations must produce identical canonical
// snapshots and SHA-256 hashes. Spreadsheet data uses its own grove.workbook@1
// schema; it is never forced into the document node tree.
import { sha256 } from "@noble/hashes/sha2.js";
import { bytesToHex } from "@noble/hashes/utils.js";
import { isFormula, parseFormula, recalculate, rewriteFormulas, shiftedInsertExceeds } from "./formula.js";

export const SCHEMA_NAME = "grove.workbook";
export const SCHEMA_VERSION = 1;

// KIND is the canonical unit-type name, mirroring the Go core's workbook.Kind. It
// is the discriminator the platform stores beside the snapshot, so schema id,
// routes, package, and persisted kind all agree on "workbook" (GROVE-52).
export const KIND = "workbook";

export interface Cell {
  row: number;
  col: number;
  value: any;
  formula?: string;
}

export interface Sheet {
  id: string;
  name: string;
  cells: Cell[];
}

export interface Workbook {
  sheets: Sheet[];
}

export interface Envelope {
  schema: string;
  schemaVersion: number;
  content: Workbook;
  metadata?: Record<string, unknown>;
}

// Target addresses a sheet and a cell, rectangular range, or row/column band using
// the workbook unit-type scheme: zero-based cell coordinates with inclusive range
// ends. This differs from the document unit type's Unicode code-point text offsets
// with an exclusive end (GROVE-52).
export interface Target {
  sheetId?: string;
  row?: number;
  col?: number;
  toRow?: number;
  toCol?: number;
  count?: number;
}

export interface Command {
  type: string;
  target: Target;
  value?: any;
  values?: any[][];
  name?: string;
  newId?: string;
}

export class GroveError extends Error {
  constructor(public code: string, message: string) {
    super(message);
    this.name = "GroveError";
  }
}

const err = (code: string, message: string) => new GroveError(code, message);

// MAX_COORDINATE bounds zero-based row/column indices and shift counts to the
// largest integer both Go and JavaScript represent and increment exactly (2^53-1).
// It mirrors the Go core's maxCoordinate so the coordinate/range contract stays
// aligned and client range loops never stall at unsafe numbers (GROVE-114/110).
export const MAX_COORDINATE = Number.MAX_SAFE_INTEGER;

const validCoord = (v: number): boolean => Number.isSafeInteger(v) && v >= 0 && v <= MAX_COORDINATE;

// Go's encoding/json decoder and norm.NFC replace invalid UTF-8 (an unpaired
// surrogate) with U+FFFD, while JavaScript's JSON.parse and String.prototype.normalize
// retain it. Coerce unpaired surrogates before NFC so the TS stored model and canonical
// snapshot match the Go core byte-for-byte; valid surrogate pairs (astral characters)
// are preserved (GROVE-132).
const LONE_SURROGATE = /[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/g;

// Go's norm.NFC also applies the UAX #15 Stream-Safe Text Format: while normalizing it
// inserts a Combining Grapheme Joiner (U+034F) before any rune that would push a run of
// consecutive non-starters past 30, bounding combining sequences. JavaScript's
// normalize("NFC") does not, so a long combining run (e.g. "x" + 31×U+0350) stores and
// hashes differently. Mirror the server exactly (GROVE-139): the count is driven by each
// INPUT rune's leading/trailing non-starter counts (from its canonical decomposition), and
// the CGJ is inserted into the input stream BEFORE composition — inserting it after NFC
// would miss runs that composition shortens (e.g. "a" + 31×U+0301). LEAD_TRAIL lists
// [lo,hi,lead,trail] code-point ranges generated from the authoritative Go core's
// golang.org/x/text/unicode/norm (Unicode 17.0.0): lead/trail are the counts of leading /
// trailing combining-class-nonzero runes in NFD(r); unlisted code points are (0,0).
// Regenerate when x/text bumps Unicode. The scan iterates code points so astral marks count.
const LEAD_TRAIL: ReadonlyArray<readonly [number, number, number, number]> = [[0xC0,0xC5,0,1],[0xC7,0xCF,0,1],[0xD1,0xD6,0,1],[0xD9,0xDD,0,1],[0xE0,0xE5,0,1],[0xE7,0xEF,0,1],[0xF1,0xF6,0,1],[0xF9,0xFD,0,1],[0xFF,0x10F,0,1],[0x112,0x125,0,1],[0x128,0x130,0,1],[0x134,0x137,0,1],[0x139,0x13E,0,1],[0x143,0x148,0,1],[0x14C,0x151,0,1],[0x154,0x165,0,1],[0x168,0x17E,0,1],[0x1A0,0x1A1,0,1],[0x1AF,0x1B0,0,1],[0x1CD,0x1D4,0,1],[0x1D5,0x1DC,0,2],[0x1DE,0x1E1,0,2],[0x1E2,0x1E3,0,1],[0x1E6,0x1EB,0,1],[0x1EC,0x1ED,0,2],[0x1EE,0x1F0,0,1],[0x1F4,0x1F5,0,1],[0x1F8,0x1F9,0,1],[0x1FA,0x1FB,0,2],[0x1FC,0x21B,0,1],[0x21E,0x21F,0,1],[0x226,0x229,0,1],[0x22A,0x22D,0,2],[0x22E,0x22F,0,1],[0x230,0x231,0,2],[0x232,0x233,0,1],[0x300,0x343,1,1],[0x344,0x344,2,2],[0x345,0x34E,1,1],[0x350,0x36F,1,1],[0x385,0x386,0,1],[0x388,0x38A,0,1],[0x38C,0x38C,0,1],[0x38E,0x38F,0,1],[0x390,0x390,0,2],[0x3AA,0x3AF,0,1],[0x3B0,0x3B0,0,2],[0x3CA,0x3CE,0,1],[0x3D3,0x3D4,0,1],[0x400,0x401,0,1],[0x403,0x403,0,1],[0x407,0x407,0,1],[0x40C,0x40E,0,1],[0x419,0x419,0,1],[0x439,0x439,0,1],[0x450,0x451,0,1],[0x453,0x453,0,1],[0x457,0x457,0,1],[0x45C,0x45E,0,1],[0x476,0x477,0,1],[0x483,0x487,1,1],[0x4C1,0x4C2,0,1],[0x4D0,0x4D3,0,1],[0x4D6,0x4D7,0,1],[0x4DA,0x4DF,0,1],[0x4E2,0x4E7,0,1],[0x4EA,0x4F5,0,1],[0x4F8,0x4F9,0,1],[0x591,0x5BD,1,1],[0x5BF,0x5BF,1,1],[0x5C1,0x5C2,1,1],[0x5C4,0x5C5,1,1],[0x5C7,0x5C7,1,1],[0x610,0x61A,1,1],[0x622,0x626,0,1],[0x64B,0x65F,1,1],[0x670,0x670,1,1],[0x6C0,0x6C0,0,1],[0x6C2,0x6C2,0,1],[0x6D3,0x6D3,0,1],[0x6D6,0x6DC,1,1],[0x6DF,0x6E4,1,1],[0x6E7,0x6E8,1,1],[0x6EA,0x6ED,1,1],[0x711,0x711,1,1],[0x730,0x74A,1,1],[0x7EB,0x7F3,1,1],[0x7FD,0x7FD,1,1],[0x816,0x819,1,1],[0x81B,0x823,1,1],[0x825,0x827,1,1],[0x829,0x82D,1,1],[0x859,0x85B,1,1],[0x898,0x89F,1,1],[0x8CA,0x8E1,1,1],[0x8E3,0x8FF,1,1],[0x929,0x929,0,1],[0x931,0x931,0,1],[0x934,0x934,0,1],[0x93C,0x93C,1,1],[0x94D,0x94D,1,1],[0x951,0x954,1,1],[0x958,0x95F,0,1],[0x9BC,0x9BC,1,1],[0x9CD,0x9CD,1,1],[0x9DC,0x9DD,0,1],[0x9DF,0x9DF,0,1],[0x9FE,0x9FE,1,1],[0xA33,0xA33,0,1],[0xA36,0xA36,0,1],[0xA3C,0xA3C,1,1],[0xA4D,0xA4D,1,1],[0xA59,0xA5B,0,1],[0xA5E,0xA5E,0,1],[0xABC,0xABC,1,1],[0xACD,0xACD,1,1],[0xB3C,0xB3C,1,1],[0xB4D,0xB4D,1,1],[0xB5C,0xB5D,0,1],[0xBCD,0xBCD,1,1],[0xC3C,0xC3C,1,1],[0xC48,0xC48,0,1],[0xC4D,0xC4D,1,1],[0xC55,0xC56,1,1],[0xCBC,0xCBC,1,1],[0xCCD,0xCCD,1,1],[0xD3B,0xD3C,1,1],[0xD4D,0xD4D,1,1],[0xDCA,0xDCA,1,1],[0xDDA,0xDDA,0,1],[0xDDD,0xDDD,0,1],[0xE38,0xE3A,1,1],[0xE48,0xE4B,1,1],[0xEB8,0xEBA,1,1],[0xEC8,0xECB,1,1],[0xF18,0xF19,1,1],[0xF35,0xF35,1,1],[0xF37,0xF37,1,1],[0xF39,0xF39,1,1],[0xF71,0xF72,1,1],[0xF73,0xF73,2,2],[0xF74,0xF74,1,1],[0xF75,0xF75,2,2],[0xF76,0xF76,0,1],[0xF78,0xF78,0,1],[0xF7A,0xF7D,1,1],[0xF80,0xF80,1,1],[0xF81,0xF81,2,2],[0xF82,0xF84,1,1],[0xF86,0xF87,1,1],[0xFC6,0xFC6,1,1],[0x1037,0x1037,1,1],[0x1039,0x103A,1,1],[0x108D,0x108D,1,1],[0x135D,0x135F,1,1],[0x1714,0x1715,1,1],[0x1734,0x1734,1,1],[0x17D2,0x17D2,1,1],[0x17DD,0x17DD,1,1],[0x18A9,0x18A9,1,1],[0x1939,0x193B,1,1],[0x1A17,0x1A18,1,1],[0x1A60,0x1A60,1,1],[0x1A75,0x1A7C,1,1],[0x1A7F,0x1A7F,1,1],[0x1AB0,0x1ABD,1,1],[0x1ABF,0x1ACE,1,1],[0x1B34,0x1B34,1,1],[0x1B44,0x1B44,1,1],[0x1B6B,0x1B73,1,1],[0x1BAA,0x1BAB,1,1],[0x1BE6,0x1BE6,1,1],[0x1BF2,0x1BF3,1,1],[0x1C37,0x1C37,1,1],[0x1CD0,0x1CD2,1,1],[0x1CD4,0x1CE0,1,1],[0x1CE2,0x1CE8,1,1],[0x1CED,0x1CED,1,1],[0x1CF4,0x1CF4,1,1],[0x1CF8,0x1CF9,1,1],[0x1DC0,0x1DFF,1,1],[0x1E00,0x1E07,0,1],[0x1E08,0x1E09,0,2],[0x1E0A,0x1E13,0,1],[0x1E14,0x1E17,0,2],[0x1E18,0x1E1B,0,1],[0x1E1C,0x1E1D,0,2],[0x1E1E,0x1E2D,0,1],[0x1E2E,0x1E2F,0,2],[0x1E30,0x1E37,0,1],[0x1E38,0x1E39,0,2],[0x1E3A,0x1E4B,0,1],[0x1E4C,0x1E53,0,2],[0x1E54,0x1E5B,0,1],[0x1E5C,0x1E5D,0,2],[0x1E5E,0x1E63,0,1],[0x1E64,0x1E69,0,2],[0x1E6A,0x1E77,0,1],[0x1E78,0x1E7B,0,2],[0x1E7C,0x1E99,0,1],[0x1E9B,0x1E9B,0,1],[0x1EA0,0x1EA3,0,1],[0x1EA4,0x1EB7,0,2],[0x1EB8,0x1EBD,0,1],[0x1EBE,0x1EC7,0,2],[0x1EC8,0x1ECF,0,1],[0x1ED0,0x1EE3,0,2],[0x1EE4,0x1EE7,0,1],[0x1EE8,0x1EF1,0,2],[0x1EF2,0x1EF9,0,1],[0x1F00,0x1F01,0,1],[0x1F02,0x1F07,0,2],[0x1F08,0x1F09,0,1],[0x1F0A,0x1F0F,0,2],[0x1F10,0x1F11,0,1],[0x1F12,0x1F15,0,2],[0x1F18,0x1F19,0,1],[0x1F1A,0x1F1D,0,2],[0x1F20,0x1F21,0,1],[0x1F22,0x1F27,0,2],[0x1F28,0x1F29,0,1],[0x1F2A,0x1F2F,0,2],[0x1F30,0x1F31,0,1],[0x1F32,0x1F37,0,2],[0x1F38,0x1F39,0,1],[0x1F3A,0x1F3F,0,2],[0x1F40,0x1F41,0,1],[0x1F42,0x1F45,0,2],[0x1F48,0x1F49,0,1],[0x1F4A,0x1F4D,0,2],[0x1F50,0x1F51,0,1],[0x1F52,0x1F57,0,2],[0x1F59,0x1F59,0,1],[0x1F5B,0x1F5B,0,2],[0x1F5D,0x1F5D,0,2],[0x1F5F,0x1F5F,0,2],[0x1F60,0x1F61,0,1],[0x1F62,0x1F67,0,2],[0x1F68,0x1F69,0,1],[0x1F6A,0x1F6F,0,2],[0x1F70,0x1F7D,0,1],[0x1F80,0x1F81,0,2],[0x1F82,0x1F87,0,3],[0x1F88,0x1F89,0,2],[0x1F8A,0x1F8F,0,3],[0x1F90,0x1F91,0,2],[0x1F92,0x1F97,0,3],[0x1F98,0x1F99,0,2],[0x1F9A,0x1F9F,0,3],[0x1FA0,0x1FA1,0,2],[0x1FA2,0x1FA7,0,3],[0x1FA8,0x1FA9,0,2],[0x1FAA,0x1FAF,0,3],[0x1FB0,0x1FB1,0,1],[0x1FB2,0x1FB2,0,2],[0x1FB3,0x1FB3,0,1],[0x1FB4,0x1FB4,0,2],[0x1FB6,0x1FB6,0,1],[0x1FB7,0x1FB7,0,2],[0x1FB8,0x1FBC,0,1],[0x1FC1,0x1FC1,0,1],[0x1FC2,0x1FC2,0,2],[0x1FC3,0x1FC3,0,1],[0x1FC4,0x1FC4,0,2],[0x1FC6,0x1FC6,0,1],[0x1FC7,0x1FC7,0,2],[0x1FC8,0x1FD1,0,1],[0x1FD2,0x1FD3,0,2],[0x1FD6,0x1FD6,0,1],[0x1FD7,0x1FD7,0,2],[0x1FD8,0x1FDB,0,1],[0x1FDD,0x1FE1,0,1],[0x1FE2,0x1FE3,0,2],[0x1FE4,0x1FE6,0,1],[0x1FE7,0x1FE7,0,2],[0x1FE8,0x1FEE,0,1],[0x1FF2,0x1FF2,0,2],[0x1FF3,0x1FF3,0,1],[0x1FF4,0x1FF4,0,2],[0x1FF6,0x1FF6,0,1],[0x1FF7,0x1FF7,0,2],[0x1FF8,0x1FFC,0,1],[0x20D0,0x20DC,1,1],[0x20E1,0x20E1,1,1],[0x20E5,0x20F0,1,1],[0x212B,0x212B,0,1],[0x219A,0x219B,0,1],[0x21AE,0x21AE,0,1],[0x21CD,0x21CF,0,1],[0x2204,0x2204,0,1],[0x2209,0x2209,0,1],[0x220C,0x220C,0,1],[0x2224,0x2224,0,1],[0x2226,0x2226,0,1],[0x2241,0x2241,0,1],[0x2244,0x2244,0,1],[0x2247,0x2247,0,1],[0x2249,0x2249,0,1],[0x2260,0x2260,0,1],[0x2262,0x2262,0,1],[0x226D,0x2271,0,1],[0x2274,0x2275,0,1],[0x2278,0x2279,0,1],[0x2280,0x2281,0,1],[0x2284,0x2285,0,1],[0x2288,0x2289,0,1],[0x22AC,0x22AF,0,1],[0x22E0,0x22E3,0,1],[0x22EA,0x22ED,0,1],[0x2ADC,0x2ADC,0,1],[0x2CEF,0x2CF1,1,1],[0x2D7F,0x2D7F,1,1],[0x2DE0,0x2DFF,1,1],[0x302A,0x302F,1,1],[0x304C,0x304C,0,1],[0x304E,0x304E,0,1],[0x3050,0x3050,0,1],[0x3052,0x3052,0,1],[0x3054,0x3054,0,1],[0x3056,0x3056,0,1],[0x3058,0x3058,0,1],[0x305A,0x305A,0,1],[0x305C,0x305C,0,1],[0x305E,0x305E,0,1],[0x3060,0x3060,0,1],[0x3062,0x3062,0,1],[0x3065,0x3065,0,1],[0x3067,0x3067,0,1],[0x3069,0x3069,0,1],[0x3070,0x3071,0,1],[0x3073,0x3074,0,1],[0x3076,0x3077,0,1],[0x3079,0x307A,0,1],[0x307C,0x307D,0,1],[0x3094,0x3094,0,1],[0x3099,0x309A,1,1],[0x309E,0x309E,0,1],[0x30AC,0x30AC,0,1],[0x30AE,0x30AE,0,1],[0x30B0,0x30B0,0,1],[0x30B2,0x30B2,0,1],[0x30B4,0x30B4,0,1],[0x30B6,0x30B6,0,1],[0x30B8,0x30B8,0,1],[0x30BA,0x30BA,0,1],[0x30BC,0x30BC,0,1],[0x30BE,0x30BE,0,1],[0x30C0,0x30C0,0,1],[0x30C2,0x30C2,0,1],[0x30C5,0x30C5,0,1],[0x30C7,0x30C7,0,1],[0x30C9,0x30C9,0,1],[0x30D0,0x30D1,0,1],[0x30D3,0x30D4,0,1],[0x30D6,0x30D7,0,1],[0x30D9,0x30DA,0,1],[0x30DC,0x30DD,0,1],[0x30F4,0x30F4,0,1],[0x30F7,0x30FA,0,1],[0x30FE,0x30FE,0,1],[0xA66F,0xA66F,1,1],[0xA674,0xA67D,1,1],[0xA69E,0xA69F,1,1],[0xA6F0,0xA6F1,1,1],[0xA806,0xA806,1,1],[0xA82C,0xA82C,1,1],[0xA8C4,0xA8C4,1,1],[0xA8E0,0xA8F1,1,1],[0xA92B,0xA92D,1,1],[0xA953,0xA953,1,1],[0xA9B3,0xA9B3,1,1],[0xA9C0,0xA9C0,1,1],[0xAAB0,0xAAB0,1,1],[0xAAB2,0xAAB4,1,1],[0xAAB7,0xAAB8,1,1],[0xAABE,0xAABF,1,1],[0xAAC1,0xAAC1,1,1],[0xAAF6,0xAAF6,1,1],[0xABED,0xABED,1,1],[0xFB1D,0xFB1D,0,1],[0xFB1E,0xFB1E,1,1],[0xFB1F,0xFB1F,0,1],[0xFB2A,0xFB2B,0,1],[0xFB2C,0xFB2D,0,2],[0xFB2E,0xFB36,0,1],[0xFB38,0xFB3C,0,1],[0xFB3E,0xFB3E,0,1],[0xFB40,0xFB41,0,1],[0xFB43,0xFB44,0,1],[0xFB46,0xFB4E,0,1],[0xFE20,0xFE2F,1,1],[0x101FD,0x101FD,1,1],[0x102E0,0x102E0,1,1],[0x10376,0x1037A,1,1],[0x10A0D,0x10A0D,1,1],[0x10A0F,0x10A0F,1,1],[0x10A38,0x10A3A,1,1],[0x10A3F,0x10A3F,1,1],[0x10AE5,0x10AE6,1,1],[0x10D24,0x10D27,1,1],[0x10EAB,0x10EAC,1,1],[0x10EFD,0x10EFF,1,1],[0x10F46,0x10F50,1,1],[0x10F82,0x10F85,1,1],[0x11046,0x11046,1,1],[0x11070,0x11070,1,1],[0x1107F,0x1107F,1,1],[0x1109A,0x1109A,0,1],[0x1109C,0x1109C,0,1],[0x110AB,0x110AB,0,1],[0x110B9,0x110BA,1,1],[0x11100,0x11102,1,1],[0x11133,0x11134,1,1],[0x11173,0x11173,1,1],[0x111C0,0x111C0,1,1],[0x111CA,0x111CA,1,1],[0x11235,0x11236,1,1],[0x112E9,0x112EA,1,1],[0x1133B,0x1133C,1,1],[0x1134D,0x1134D,1,1],[0x11366,0x1136C,1,1],[0x11370,0x11374,1,1],[0x11442,0x11442,1,1],[0x11446,0x11446,1,1],[0x1145E,0x1145E,1,1],[0x114C2,0x114C3,1,1],[0x115BF,0x115C0,1,1],[0x1163F,0x1163F,1,1],[0x116B6,0x116B7,1,1],[0x1172B,0x1172B,1,1],[0x11839,0x1183A,1,1],[0x1193D,0x1193E,1,1],[0x11943,0x11943,1,1],[0x119E0,0x119E0,1,1],[0x11A34,0x11A34,1,1],[0x11A47,0x11A47,1,1],[0x11A99,0x11A99,1,1],[0x11C3F,0x11C3F,1,1],[0x11D42,0x11D42,1,1],[0x11D44,0x11D45,1,1],[0x11D97,0x11D97,1,1],[0x11F41,0x11F42,1,1],[0x16AF0,0x16AF4,1,1],[0x16B30,0x16B36,1,1],[0x16FF0,0x16FF1,1,1],[0x1BC9E,0x1BC9E,1,1],[0x1D15E,0x1D15F,0,1],[0x1D160,0x1D164,0,2],[0x1D165,0x1D169,1,1],[0x1D16D,0x1D172,1,1],[0x1D17B,0x1D182,1,1],[0x1D185,0x1D18B,1,1],[0x1D1AA,0x1D1AD,1,1],[0x1D1BB,0x1D1BC,0,1],[0x1D1BD,0x1D1C0,0,2],[0x1D242,0x1D244,1,1],[0x1E000,0x1E006,1,1],[0x1E008,0x1E018,1,1],[0x1E01B,0x1E021,1,1],[0x1E023,0x1E024,1,1],[0x1E026,0x1E02A,1,1],[0x1E08F,0x1E08F,1,1],[0x1E130,0x1E136,1,1],[0x1E2AE,0x1E2AE,1,1],[0x1E2EC,0x1E2EF,1,1],[0x1E4EC,0x1E4EF,1,1],[0x1E8D0,0x1E8D6,1,1],[0x1E944,0x1E94A,1,1]];

function leadTrail(cp: number): readonly [number, number] {
  // Hangul is accounted for algorithmically by norm, not via ccc: a syllable's trailing
  // Jamo V/T count as non-starters even though their canonical combining class is 0. A
  // syllable without a final Jongseong (LV) trails 1 non-starter; with one (LVT) trails 2.
  // Standalone Jamo V (1161..1175) and T (11A8..11C2) each lead and trail 1. These ranges
  // are absent from LEAD_TRAIL (NFD+ccc would give 0), so handle them before the search.
  if (cp >= 0xac00 && cp <= 0xd7a3) return [0, (cp - 0xac00) % 28 === 0 ? 1 : 2];
  if ((cp >= 0x1161 && cp <= 0x1175) || (cp >= 0x11a8 && cp <= 0x11c2)) return [1, 1];
  let lo = 0;
  let hi = LEAD_TRAIL.length - 1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    const r = LEAD_TRAIL[mid];
    if (cp < r[0]) hi = mid - 1;
    else if (cp > r[1]) lo = mid + 1;
    else return [r[2], r[3]];
  }
  return [0, 0];
}

// streamSafeInput reproduces norm's streamSafe counter over the input runes, inserting
// U+034F at each overflow; the result is then NFC-normalized so composition matches Go.
function streamSafeInput(s: string): string {
  let out = "";
  let ss = 0;
  for (const ch of s) {
    const [lead, trail] = leadTrail(ch.codePointAt(0)!);
    if (ss + lead > 30) {
      out += "\u034F";
      ss = lead;
    } else {
      ss += lead;
      if (lead === 0) ss = trail;
    }
    out += ch;
  }
  return out;
}

export const normalizeString = (s: string) => streamSafeInput(s.replace(LONE_SURROGATE, "\uFFFD")).normalize("NFC");

// ---- canonical JSON (RFC 8785 subset) + hash ----
// Number formatting uses String(n), which is the ES Number::toString algorithm the
// Go core reproduces; key order uses the default UTF-16 sort, matching JCS.

function jcsString(s: string): string {
  let out = '"';
  for (const ch of s) {
    const c = ch.codePointAt(0)!;
    if (ch === '"') out += '\\"';
    else if (ch === "\\") out += "\\\\";
    else if (c === 8) out += "\\b";
    else if (c === 12) out += "\\f";
    else if (c === 10) out += "\\n";
    else if (c === 13) out += "\\r";
    else if (c === 9) out += "\\t";
    else if (c < 0x20) out += "\\u" + c.toString(16).padStart(4, "0");
    else out += ch;
  }
  return out + '"';
}

function canonical(v: any): string {
  if (v === null || v === undefined) return "null";
  if (typeof v === "boolean") return v ? "true" : "false";
  if (typeof v === "number") return String(v);
  if (typeof v === "string") return jcsString(v);
  if (Array.isArray(v)) return "[" + v.map(canonical).join(",") + "]";
  const keys = Object.keys(v)
    .filter((k) => v[k] !== undefined)
    .sort();
  return "{" + keys.map((k) => jcsString(k) + ":" + canonical(v[k])).join(",") + "}";
}

export function canonicalJSON(v: any): string {
  return canonical(v);
}

export function contentHash(e: Envelope): string {
  const n = structuredClone(e);
  normalize(n);
  return bytesToHex(sha256(new TextEncoder().encode(canonical(n))));
}

// ---- model helpers ----

export function newSheet(id: string, name: string): Sheet {
  return { id, name, cells: [] };
}

export function newEnvelope(): Envelope {
  return {
    schema: SCHEMA_NAME,
    schemaVersion: SCHEMA_VERSION,
    content: { sheets: [newSheet("s1", "Sheet1")] },
  };
}

export function findSheet(e: Envelope, id: string): Sheet | null {
  for (const s of e.content?.sheets ?? []) if (s && s.id === id) return s;
  return null;
}

function sheetIndex(e: Envelope, id: string): number {
  const sheets = e.content?.sheets ?? [];
  for (let i = 0; i < sheets.length; i++) if (sheets[i] && sheets[i].id === id) return i;
  return -1;
}

const isEmptyValue = (v: any): boolean => v === null || v === undefined || v === "";

// cellSearch returns the index of (row, col) and whether it exists; when absent the
// index is the insertion point that keeps (row, col) order. Cells are kept sorted.
function cellSearch(s: Sheet, row: number, col: number): [number, boolean] {
  let lo = 0;
  let hi = s.cells.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    const c = s.cells[mid];
    if (c.row < row || (c.row === row && c.col < col)) lo = mid + 1;
    else hi = mid;
  }
  if (lo < s.cells.length && s.cells[lo].row === row && s.cells[lo].col === col) return [lo, true];
  return [lo, false];
}

function setCellLiteral(s: Sheet, row: number, col: number, value: any): void {
  const [idx, found] = cellSearch(s, row, col);
  if (isEmptyValue(value)) {
    if (found) s.cells.splice(idx, 1);
    return;
  }
  const c: Cell = { row, col, value };
  if (found) s.cells[idx] = c;
  else s.cells.splice(idx, 0, c);
}

function setFormulaCell(s: Sheet, row: number, col: number, formula: string): void {
  const [idx, found] = cellSearch(s, row, col);
  const c: Cell = { row, col, value: null, formula };
  if (found) s.cells[idx] = c;
  else s.cells.splice(idx, 0, c);
}

// ---- normalization ----

export function normalize(e: Envelope): void {
  // Go encodes Metadata with `omitempty`, so a nil or empty map is absent from the
  // canonical snapshot. Drop it here so the TS object and hash match (GROVE-111).
  if (e && (e.metadata == null || Object.keys(e.metadata).length === 0)) delete e.metadata;
  if (!e?.content) return;
  for (const s of e.content.sheets) {
    if (!s) continue;
    s.name = normalizeString(s.name);
    s.cells = normalizeCells(s.cells ?? []);
  }
}

function normalizeCells(cells: Cell[]): Cell[] {
  const out: Cell[] = [];
  for (const c of cells) {
    if (!c) continue;
    // Go decodes omitted/null row/col into 0; default them so canonical form matches.
    if (c.row == null) c.row = 0;
    if (c.col == null) c.col = 0;
    if (typeof c.value === "string") c.value = normalizeString(c.value);
    if (c.formula) c.formula = normalizeString(c.formula);
    else delete c.formula;
    if (!c.formula && isEmptyValue(c.value)) continue;
    if (c.value === undefined) c.value = null;
    out.push(c);
  }
  out.sort((a, b) => (a.row !== b.row ? a.row - b.row : a.col - b.col));
  const dedup: Cell[] = [];
  for (const c of out) {
    const n = dedup.length;
    if (n > 0 && dedup[n - 1].row === c.row && dedup[n - 1].col === c.col) dedup[n - 1] = c;
    else dedup.push(c);
  }
  return dedup;
}

// ---- validation ----

export function validate(e: Envelope): void {
  if (!e) throw err("invalid_schema", "nil envelope");
  if (e.schema !== SCHEMA_NAME) throw err("invalid_schema", `schema must be ${SCHEMA_NAME}`);
  if (e.schemaVersion !== SCHEMA_VERSION) throw err("invalid_schema", "unsupported schemaVersion");
  if (!e.content) throw err("invalid_schema", "content must be a workbook");
  if (!e.content.sheets || e.content.sheets.length === 0)
    throw err("invalid_schema", "workbook must contain at least one sheet");
  const seen = new Set<string>();
  for (const s of e.content.sheets) {
    if (!s) throw err("invalid_schema", "nil sheet");
    if (!s.id) throw err("invalid_schema", "sheet missing stable id");
    if (seen.has(s.id)) throw err("invalid_schema", `duplicate sheet id ${s.id}`);
    seen.add(s.id);
    if (!s.name) throw err("invalid_schema", `sheet ${s.id} missing name`);
    validateCells(s);
  }
}

function validateCells(s: Sheet): void {
  let prev: { row: number; col: number } | null = null;
  for (const c of s.cells ?? []) {
    if (!c) throw err("invalid_schema", `nil cell in sheet ${s.id}`);
    const row = c.row ?? 0;
    const col = c.col ?? 0;
    if (!validCoord(row) || !validCoord(col))
      throw err("invalid_offset", `cell address (${row},${col}) out of range`);
    if (!validValue(c.value))
      throw err("invalid_value", `cell (${row},${col}) value must be a string, number, bool, or null`);
    if (c.formula) {
      if (!isFormula(c.formula))
        throw err("invalid_schema", `cell (${row},${col}) formula must start with '='`);
      try {
        parseFormula(c.formula);
      } catch (e) {
        throw err("invalid_schema", `cell (${row},${col}) invalid formula: ${(e as Error).message}`);
      }
    }
    if (prev && prev.row === row && prev.col === col)
      throw err("invalid_schema", `duplicate cell address (${row},${col}) in sheet ${s.id}`);
    prev = { row, col };
  }
}

// validValue reports whether v is an allowed cell value: a JSON scalar (string,
// finite number, bool) or null. Objects and arrays are rejected.
export function validValue(v: any): boolean {
  if (v === null || v === undefined) return true;
  const t = typeof v;
  if (t === "string" || t === "boolean") return true;
  if (t === "number") return Number.isFinite(v);
  return false;
}

// ---- commands ----

export function apply(e: Envelope, cmd: Command): Envelope {
  validate(e);
  // Validate runtime wire shapes before optimistic application (GROVE-110): Go
  // decodes sheetId as a string and values as [][]any, rejecting other shapes.
  if (cmd.target?.sheetId !== undefined && typeof cmd.target.sheetId !== "string")
    throw err("invalid_command", "sheetId must be a string");
  const out = structuredClone(e);
  for (const s of out.content.sheets) {
    if (!s) continue;
    if (!s.cells) s.cells = [];
    // Go decodes omitted/null cell coordinates to zero BEFORE executing, so a
    // stored {value:"old"} cell lives at A1. Default them on the clone here too,
    // or set/clear/insert would address a different cell than Go (GROVE-115).
    for (const c of s.cells) {
      if (!c) continue;
      if (c.row == null) c.row = 0;
      if (c.col == null) c.col = 0;
    }
  }
  switch (cmd.type) {
    case "workbook.read":
      return finish(out);
    case "workbook.setCell":
      setCell(out, cmd);
      break;
    case "workbook.clearCell":
      clearCell(out, cmd);
      break;
    case "workbook.setRange":
      setRange(out, cmd);
      break;
    case "workbook.clearRange":
      clearRange(out, cmd);
      break;
    case "workbook.insertRows":
      shiftRows(out, cmd, true);
      break;
    case "workbook.deleteRows":
      shiftRows(out, cmd, false);
      break;
    case "workbook.insertCols":
      shiftCols(out, cmd, true);
      break;
    case "workbook.deleteCols":
      shiftCols(out, cmd, false);
      break;
    case "workbook.addSheet":
      addSheet(out, cmd);
      break;
    case "workbook.removeSheet":
      removeSheet(out, cmd);
      break;
    case "workbook.renameSheet":
      renameSheet(out, cmd);
      break;
    default:
      throw err("invalid_command", `unknown command ${cmd.type}`);
  }
  return finish(out);
}

// finish normalizes, recomputes every formula cell, and normalizes again so the
// result is canonical and stable.
function finish(out: Envelope): Envelope {
  normalize(out);
  recalculate(out);
  normalize(out);
  return out;
}

function requireSheet(e: Envelope, id: string | undefined): Sheet {
  const s = findSheet(e, id ?? "");
  if (!s) throw err("node_not_found", `no sheet with id ${id}`);
  return s;
}

const normalizeValue = (v: any): any => (typeof v === "string" ? normalizeString(v) : v);

// applyCellValue stores a cell value, treating a "=" -prefixed string as a formula
// (validated for syntax here; its value is computed by recalculation).
function applyCellValue(s: Sheet, row: number, col: number, value: any): void {
  if (typeof value === "string" && isFormula(value)) {
    const f = normalizeString(value);
    try {
      parseFormula(f);
    } catch (e) {
      throw err("invalid_command", `invalid formula: ${(e as Error).message}`);
    }
    setFormulaCell(s, row, col, f);
    return;
  }
  setCellLiteral(s, row, col, normalizeValue(value));
}

function setCell(e: Envelope, cmd: Command): void {
  const t = cmd.target;
  const row = t.row ?? 0;
  const col = t.col ?? 0;
  if (!validCoord(row) || !validCoord(col)) throw err("invalid_offset", `cell address (${row},${col}) out of range`);
  if (!validValue(cmd.value)) throw err("invalid_value", "cell value must be a string, number, bool, or null");
  const s = requireSheet(e, t.sheetId);
  applyCellValue(s, row, col, cmd.value);
}

function clearCell(e: Envelope, cmd: Command): void {
  const t = cmd.target;
  const row = t.row ?? 0;
  const col = t.col ?? 0;
  if (!validCoord(row) || !validCoord(col)) throw err("invalid_offset", `cell address (${row},${col}) out of range`);
  const s = requireSheet(e, t.sheetId);
  setCellLiteral(s, row, col, null);
}

function validateRange(t: Target): void {
  const row = t.row ?? 0;
  const col = t.col ?? 0;
  const toRow = t.toRow ?? 0;
  const toCol = t.toCol ?? 0;
  if (!validCoord(row) || !validCoord(col)) throw err("invalid_offset", `range start (${row},${col}) out of range`);
  if (!validCoord(toRow) || !validCoord(toCol)) throw err("invalid_offset", `range end (${toRow},${toCol}) out of range`);
  if (toRow < row || toCol < col)
    throw err("invalid_target", `range end (${toRow},${toCol}) must be at or after start (${row},${col})`);
}

function setRange(e: Envelope, cmd: Command): void {
  const t = cmd.target;
  validateRange(t);
  const row = t.row ?? 0;
  const col = t.col ?? 0;
  const rows = (t.toRow ?? 0) - row + 1;
  const cols = (t.toCol ?? 0) - col + 1;
  const values = cmd.values;
  if (!Array.isArray(values)) throw err("invalid_target", "setRange values must be an array of rows");
  if (values.length !== rows)
    throw err("invalid_target", `setRange expects ${rows} rows of values, got ${values.length}`);
  for (let i = 0; i < values.length; i++) {
    if (!Array.isArray(values[i])) throw err("invalid_target", `setRange row ${i} must be an array`);
    if (values[i].length !== cols)
      throw err("invalid_target", `setRange row ${i} expects ${cols} values, got ${values[i].length}`);
    for (const v of values[i])
      if (!validValue(v)) throw err("invalid_value", "range value must be a string, number, bool, or null");
  }
  const s = requireSheet(e, t.sheetId);
  for (let r = 0; r < rows; r++)
    for (let c = 0; c < cols; c++) applyCellValue(s, row + r, col + c, values[r][c]);
}

function clearRange(e: Envelope, cmd: Command): void {
  const t = cmd.target;
  validateRange(t);
  const s = requireSheet(e, t.sheetId);
  const row = t.row ?? 0;
  const col = t.col ?? 0;
  const toRow = t.toRow ?? 0;
  const toCol = t.toCol ?? 0;
  s.cells = s.cells.filter((c) => !(c.row >= row && c.row <= toRow && c.col >= col && c.col <= toCol));
}

function shiftRows(e: Envelope, cmd: Command, insert: boolean): void {
  const t = cmd.target;
  const count = t.count ?? 0;
  const row = t.row ?? 0;
  if (count < 1 || !validCoord(count)) throw err("invalid_command", "row count must be in [1, 2^53-1]");
  if (!validCoord(row)) throw err("invalid_offset", `row index ${row} out of range`);
  const s = requireSheet(e, t.sheetId);
  if (insert) {
    // Reject before mutating if a shifted cell would leave the coordinate contract,
    // so distinct addresses never round together at unsafe numbers (GROVE-110).
    for (const c of s.cells) if (c.row >= row && c.row + count > MAX_COORDINATE)
      throw err("invalid_offset", "row insert would exceed the coordinate limit");
    if (shiftedInsertExceeds(s, "row", row, count))
      throw err("invalid_offset", "row insert would exceed the coordinate limit");
    for (const c of s.cells) if (c.row >= row) c.row += count;
    rewriteFormulas(s, "row", row, count, true);
    return;
  }
  if (row + count > MAX_COORDINATE) throw err("invalid_offset", "row delete band exceeds the coordinate limit");
  const kept: Cell[] = [];
  for (const c of s.cells) {
    if (c.row >= row && c.row < row + count) continue;
    if (c.row >= row + count) c.row -= count;
    kept.push(c);
  }
  s.cells = kept;
  rewriteFormulas(s, "row", row, count, false);
}

function shiftCols(e: Envelope, cmd: Command, insert: boolean): void {
  const t = cmd.target;
  const count = t.count ?? 0;
  const col = t.col ?? 0;
  if (count < 1 || !validCoord(count)) throw err("invalid_command", "column count must be in [1, 2^53-1]");
  if (!validCoord(col)) throw err("invalid_offset", `column index ${col} out of range`);
  const s = requireSheet(e, t.sheetId);
  if (insert) {
    for (const c of s.cells) if (c.col >= col && c.col + count > MAX_COORDINATE)
      throw err("invalid_offset", "column insert would exceed the coordinate limit");
    if (shiftedInsertExceeds(s, "col", col, count))
      throw err("invalid_offset", "column insert would exceed the coordinate limit");
    for (const c of s.cells) if (c.col >= col) c.col += count;
    rewriteFormulas(s, "col", col, count, true);
    return;
  }
  if (col + count > MAX_COORDINATE) throw err("invalid_offset", "column delete band exceeds the coordinate limit");
  const kept: Cell[] = [];
  for (const c of s.cells) {
    if (c.col >= col && c.col < col + count) continue;
    if (c.col >= col + count) c.col -= count;
    kept.push(c);
  }
  s.cells = kept;
  rewriteFormulas(s, "col", col, count, false);
}

function addSheet(e: Envelope, cmd: Command): void {
  if (!cmd.newId) throw err("invalid_command", "addSheet requires newId");
  if (!cmd.name) throw err("invalid_command", "addSheet requires a name");
  if (findSheet(e, cmd.newId)) throw err("invalid_command", `sheet id ${cmd.newId} already exists`);
  e.content.sheets.push(newSheet(cmd.newId, normalizeString(cmd.name)));
}

function removeSheet(e: Envelope, cmd: Command): void {
  const idx = sheetIndex(e, cmd.target.sheetId ?? "");
  if (idx < 0) throw err("node_not_found", `no sheet with id ${cmd.target.sheetId}`);
  if (e.content.sheets.length === 1) throw err("invalid_command", "cannot remove the last sheet");
  e.content.sheets.splice(idx, 1);
}

function renameSheet(e: Envelope, cmd: Command): void {
  if (!cmd.name) throw err("invalid_command", "renameSheet requires a name");
  const s = requireSheet(e, cmd.target.sheetId);
  s.name = normalizeString(cmd.name);
}