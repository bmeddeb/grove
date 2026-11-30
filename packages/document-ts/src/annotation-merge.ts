// Reconciliation for annotation panel state (GROVE-204). Lists, REST receipts
// and live frames can arrive out of order: a delayed list response must never
// revive a tombstone or roll a decision back. Thread versions alone cannot
// order frames because message edits and replies leave the thread version
// unchanged, so messages merge per message version (tombstones win ties) while
// thread-level lifecycle fields follow the higher thread version.
import type { CommentMessage, CommentThread, Suggestion } from "./annotation-client.js";

function mergeMessages(a: CommentMessage[] | undefined, b: CommentMessage[] | undefined): CommentMessage[] {
  const byId = new Map<string, CommentMessage>();
  for (const message of a ?? []) byId.set(message.id, message);
  for (const message of b ?? []) {
    const current = byId.get(message.id);
    if (!current || message.version > current.version
      || (message.version === current.version && message.deleted && !current.deleted)) {
      byId.set(message.id, message);
    }
  }
  return [...byId.values()].sort((x, y) =>
    x.createdAt < y.createdAt ? -1 : x.createdAt > y.createdAt ? 1 : x.id < y.id ? -1 : 1);
}

/** Merge an incoming thread over the displayed one without regressing state. */
export function mergeThread(existing: CommentThread | undefined, incoming: CommentThread): CommentThread {
  if (!existing) return incoming;
  const newer = incoming.version > existing.version ? incoming : existing;
  const older = newer === incoming ? existing : incoming;
  return { ...newer, messages: mergeMessages(newer.messages, older.messages) };
}

/** A suggestion decision bumps its version, so the higher version wins outright. */
export function mergeSuggestion(existing: Suggestion | undefined, incoming: Suggestion): Suggestion {
  if (!existing) return incoming;
  return incoming.version > existing.version ? incoming : existing;
}