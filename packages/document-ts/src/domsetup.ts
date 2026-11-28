// Minimal DOM globals (jsdom) for surface tests. Imported before editor modules so
// document/DOMParser exist when toolbar/paste run. EditorView is not instantiated
// in these tests (headless EditorState), so a full browser is not required.
import { JSDOM } from "jsdom";

const dom = new JSDOM("<!doctype html><html><head></head><body></body></html>");
const g = globalThis as any;
g.window = dom.window;
g.document = dom.window.document;
g.DOMParser = dom.window.DOMParser;
g.HTMLElement = dom.window.HTMLElement;
g.Element = dom.window.Element;
g.Node = dom.window.Node;