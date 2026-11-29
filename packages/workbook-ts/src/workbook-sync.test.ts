import assert from "node:assert/strict";
import { test } from "node:test";
import { newEnvelope } from "./workbook.js";
import {
  readWorkbookSyncMessage,
  validWorkbookSelection,
  workbookSyncProtocol,
  workbookSyncURL,
  type WorkbookRangeSelection,
} from "./workbook-sync.js";

const read = (message: unknown) => readWorkbookSyncMessage(JSON.stringify(message));

test("workbook sync URL retains the existing path and encodes the ID as one segment", () => {
  assert.equal(workbookSyncProtocol, "grove.sync.v1");
  assert.equal(
    workbookSyncURL("https://example.test/grove%20app/workspace/?token=ignored#fragment", "a/b ?#é"),
    "wss://example.test/grove%20app/workspace/v1/workbooks/a%2Fb%20%3F%23%C3%A9/sync",
  );
  assert.equal(workbookSyncURL("http://example.test:8080", "book"), "ws://example.test:8080/v1/workbooks/book/sync");
  assert.equal(workbookSyncURL("ws://example.test/grove", "book"), "ws://example.test/grove/v1/workbooks/book/sync");
  assert.equal(workbookSyncURL("wss://example.test", "book"), "wss://example.test/v1/workbooks/book/sync");
  for (const baseUrl of ["ftp://example.test", "/grove", "https://user:secret@example.test", "wss://user@example.test"]) {
    assert.throws(() => workbookSyncURL(baseUrl, "book"), TypeError);
  }
  for (const id of ["", ".", ".."]) assert.throws(() => workbookSyncURL("https://example.test", id), TypeError);
});

test("reads authoritative snapshots and acknowledgements without reinterpreting formulas", () => {
  const snapshot = newEnvelope();
  snapshot.metadata = { source: "service" };
  snapshot.content.sheets[0].cells = [
    { row: 0, col: 0, value: 17, formula: "=BKTXHSOGHKKF1" },
    { row: 1, col: 0, value: null, formula: "=SERVER_ONLY!" },
    { row: 1, col: 2, value: false },
  ];
  const head = { revision: Number.MAX_SAFE_INTEGER, snapshot };
  assert.deepEqual(read({ type: "snapshot", ...head }), { type: "snapshot", ...head });
  const ack = { type: "ack", key: "edit-key", hash: "a".repeat(64), ...head };
  assert.deepEqual(read(ack), ack);
  assert.deepEqual(read({ ...ack, replayed: true }), { ...ack, replayed: true });
  assert.deepEqual(read({ ...ack, replayed: false }), { ...ack, replayed: false });
});

test("converts the server's optional error revision and snapshot to a head", () => {
  const error = { type: "error", code: "conflict", message: "collaborator updated the workbook", key: "edit-key" };
  const head = { revision: 3, snapshot: newEnvelope() };
  assert.deepEqual(read({ ...error, ...head }), { ...error, head });
  assert.deepEqual(read(error), error);
  const disconnected = { type: "error", code: "unauthenticated", message: "a valid bearer token is required" };
  assert.deepEqual(read(disconnected), disconnected);
  for (const malformed of [
    { ...error, revision: head.revision },
    { ...error, snapshot: head.snapshot },
    { ...error, ...head, revision: 0 },
    { ...error, code: null },
    { ...error, message: false },
    { ...error, key: 17 },
  ]) assert.equal(read(malformed), undefined);
});

test("preserves zero-valued A1 coordinates and null selections in presence", () => {
  const a1: WorkbookRangeSelection = { sheetId: "s1", row: 0, col: 0, toRow: 0, toCol: 0 };
  assert.equal(validWorkbookSelection(a1), true);
  assert.equal(validWorkbookSelection({ ...a1, toRow: Number.MAX_SAFE_INTEGER, toCol: 3 }), true);
  const peer = { id: "connection-1", principalId: "principal-1", selection: a1 };
  const away = { id: "connection-2", principalId: "principal-1", selection: null };
  const online = { type: "presence", peers: [peer, away] };
  assert.deepEqual(read(online), online);
  assert.deepEqual(read({ type: "presence", peers: [] }), { type: "presence", peers: [] });

  for (const selection of [
    { ...a1, row: undefined }, { ...a1, col: null }, { ...a1, toRow: -1 }, { ...a1, toCol: 1.5 },
    { ...a1, row: 1 }, { ...a1, col: 1 }, { ...a1, toCol: Number.MAX_SAFE_INTEGER + 1 }, { ...a1, sheetId: "" },
  ]) {
    assert.equal(validWorkbookSelection(selection), false);
    assert.equal(read({ type: "presence", peers: [{ ...peer, selection }] }), undefined);
  }
  assert.equal(read({ type: "presence", peers: [{ ...peer, selection: undefined }] }), undefined);
  assert.equal(read({ type: "presence", peers: [{ ...peer, principalId: 2 }] }), undefined);
  assert.equal(read({ type: "presence", peers: {} }), undefined);
});

test("ignores malformed frames, revisions, acknowledgements and workbook snapshots", () => {
  for (const frame of [null, {}, [], new TextEncoder().encode('{"type":"snapshot"}'), "not JSON", "false", "null", "[]"]) {
    assert.equal(readWorkbookSyncMessage(frame), undefined);
  }
  assert.equal(read({ type: "submit" }), undefined);

  const snapshot = newEnvelope();
  const start = { type: "snapshot", revision: 1, snapshot };
  for (const revision of [undefined, null, "1", -1, 0, 1.5, Number.MAX_SAFE_INTEGER + 1]) {
    assert.equal(read({ ...start, revision }), undefined);
  }
  const ack = { ...start, type: "ack", key: "edit-key", hash: "abc" };
  for (const bad of [{ key: undefined }, { key: "" }, { hash: undefined }, { hash: 7 }, { replayed: "true" }]) {
    assert.equal(read({ ...ack, ...bad }), undefined);
  }

  const [sheet] = snapshot.content.sheets;
  const cell = { row: 0, col: 0, value: 1 };
  const withSheets = (...sheets: unknown[]) => ({ ...snapshot, content: { sheets } });
  const withCells = (...cells: unknown[]) => withSheets({ ...sheet, cells });
  for (const bad of [
    undefined, null, { ...snapshot, schema: "grove.document" }, { ...snapshot, schemaVersion: 2 },
    { ...snapshot, metadata: [] }, { ...snapshot, content: { sheets: {} } },
    withSheets(), withSheets(null), withSheets(sheet, sheet), withSheets({ ...sheet, id: 5 }),
    withSheets({ ...sheet, name: "" }), withSheets({ ...sheet, cells: null }),
    withCells(null), withCells(cell, cell), withCells({ ...cell, row: 1 }, cell),
    withCells({ ...cell, row: undefined }), withCells({ ...cell, col: null }), withCells({ ...cell, col: -1 }),
    withCells({ ...cell, row: Number.MAX_SAFE_INTEGER + 1 }), withCells({ ...cell, value: undefined }),
    withCells({ ...cell, value: {} }), withCells({ ...cell, formula: 2 }),
  ]) assert.equal(read({ ...start, snapshot: bad }), undefined);

  const nonFinite = JSON.stringify({ ...start, snapshot: withCells({ ...cell, value: "overflow" }) })
    .replace('"overflow"', "1e309");
  assert.equal(readWorkbookSyncMessage(nonFinite), undefined);
});
