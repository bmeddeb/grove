import { GroveError } from "./document.js";

export function newAnnotationKey(): string {
  return Array.from(globalThis.crypto.getRandomValues(new Uint8Array(16)),
    (byte) => byte.toString(16).padStart(2, "0")).join("");
}

const rejected = new Set(["conflict", "invalid_command", "invalid_offset", "not_found",
  "node_not_found", "unauthenticated", "permission_denied", "idempotency_mismatch"]);

// A receipt belongs to the input generation that submitted it. An ambiguous
// failure keeps the exact payload, including its reviewed revision and key.
export class AnnotationDraft<Request> {
  #value = "";
  #generation = 0;
  #attempt?: { request: Request; generation: number };
  pending = false;

  get value(): string { return this.#value; }

  get retry(): Request | undefined {
    return this.#attempt?.generation === this.#generation ? this.#attempt.request : undefined;
  }

  change(value: string): void {
    if (value === this.#value) return;
    this.#value = value;
    this.#generation++;
  }

  start(request: Request): void {
    this.#attempt = { request, generation: this.#generation };
    this.pending = true;
  }

  succeed(): void {
    if (this.#attempt?.generation === this.#generation) this.change("");
    this.#attempt = undefined;
    this.pending = false;
  }

  fail(error: unknown): void {
    if (this.#attempt?.generation !== this.#generation ||
        (error instanceof GroveError && rejected.has(error.code))) this.#attempt = undefined;
    this.pending = false;
  }
}
