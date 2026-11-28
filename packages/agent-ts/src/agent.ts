// @grove/agent: a thin headless client over the language-neutral Grove agent HTTP
// contract. Any language can call the same endpoints; this is a TS convenience.
export interface AgentTool {
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
}

export interface GroveCommand {
  type: string;
  target?: { nodeId: string; from: number; to: number };
  text?: string;
  mark?: string;
  action?: string;
  href?: string;
  blockType?: string;
  level?: number;
  newId?: string;
  listType?: string;
}

export class AgentError extends Error {
  constructor(public code: string, message: string) {
    super(message);
    this.name = "AgentError";
  }
}

export interface AgentClientOptions {
  baseUrl: string;
  token?: string;
  fetch?: typeof fetch;
}

export class AgentClient {
  private baseUrl: string;
  private token?: string;
  private fetchImpl: typeof fetch;

  constructor(opts: AgentClientOptions) {
    this.baseUrl = opts.baseUrl.replace(/\/$/, "");
    this.token = opts.token;
    this.fetchImpl = opts.fetch ?? fetch;
  }

  private async req<T>(method: string, path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = { "Content-Type": "application/json" };
    if (this.token) headers["Authorization"] = "Bearer " + this.token;
    const resp = await this.fetchImpl(this.baseUrl + path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const data = (await resp.json()) as any;
    if (!resp.ok) {
      const e = data?.error ?? {};
      throw new AgentError(e.code ?? "internal", e.message ?? resp.statusText);
    }
    return data as T;
  }

  tools(): Promise<{ tools: AgentTool[] }> {
    return this.req("GET", "/v1/agent/tools");
  }

  readDocument(documentId: string): Promise<{ envelope: unknown; revision: number }> {
    return this.req("GET", `/v1/documents/${documentId}`);
  }

  applyCommand(
    documentId: string,
    baseRevision: number,
    command: GroveCommand,
    idempotencyKey?: string,
  ): Promise<{ revision: number; hash: string; snapshot: unknown; runId: string }> {
    return this.req("POST", "/v1/agent/apply", { documentId, baseRevision, command, idempotencyKey });
  }

  getVersions(documentId: string): Promise<{ versions: unknown[] }> {
    return this.req("GET", `/v1/documents/${documentId}/versions`);
  }
}