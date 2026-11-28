import { test } from "node:test";
import assert from "node:assert/strict";
import { AgentClient, AgentError } from "./agent.js";

function mockFetch(routes: Record<string, { status: number; body: any }>, log: Array<{ url: string; method: string; headers: any; body?: string }>) {
  return (async (url: string, init: any) => {
    const path = url.replace("http://x", "");
    log.push({ url: path, method: init.method, headers: init.headers, body: init.body });
    const r = routes[path] ?? { status: 404, body: { error: { code: "not_found", message: "no" } } };
    return { ok: r.status < 400, status: r.status, json: async () => r.body };
  }) as unknown as typeof fetch;
}

test("client reads tools and applies commands with bearer auth", async () => {
  const log: any[] = [];
  const client = new AgentClient({
    baseUrl: "http://x",
    token: "tok",
    fetch: mockFetch(
      {
        "/v1/agent/tools": { status: 200, body: { tools: [{ name: "read_document" }, { name: "apply_command" }, { name: "get_version" }] } },
        "/v1/agent/apply": { status: 200, body: { revision: 2, hash: "h", snapshot: {}, runId: "r1" } },
        "/v1/documents/d1": { status: 200, body: { envelope: {}, revision: 1 } },
      },
      log,
    ),
  });
  const tools = await client.tools();
  assert.equal(tools.tools.length, 3);
  const res = await client.applyCommand("d1", 1, { type: "document.read" }, "k1");
  assert.equal(res.revision, 2);
  assert.equal(res.runId, "r1");
  const apply = log.find((l) => l.url === "/v1/agent/apply");
  assert.equal(apply.headers.Authorization, "Bearer tok");
  assert.equal(JSON.parse(apply.body).baseRevision, 1);
  const read = await client.readDocument("d1");
  assert.equal(read.revision, 1);
});

test("client surfaces typed errors", async () => {
  const client = new AgentClient({
    baseUrl: "http://x",
    fetch: mockFetch({ "/v1/agent/apply": { status: 409, body: { error: { code: "conflict", message: "stale" } } } }, []),
  });
  await assert.rejects(
    () => client.applyCommand("d1", 1, { type: "document.read" }),
    (e: unknown) => e instanceof AgentError && e.code === "conflict",
  );
});