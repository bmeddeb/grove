// Reconciliation for annotation panel state (GROVE-204). Lists, REST receipts
// and live frames can arrive out of order: a delayed list response must never
// revive a tombstone or roll a decision back. Thread versions alone cannot
// order frames because message edits and replies leave the thread version
// unchanged. Messages merge by message version with irreversible tombstones.
// Anchors and lifecycle state each have their own version.
import type { CommentMessage, CommentThread, Suggestion } from "./annotation-client.js";

function mergeMessages(a: CommentMessage[] | undefined, b: CommentMessage[] | undefined): CommentMessage[] {
  const byId = new Map<string, CommentMessage>();
  for (const message of a ?? []) byId.set(message.id, message);
  for (const message of b ?? []) {
    const current = byId.get(message.id);
    if (!current) {
      byId.set(message.id, message);
      continue;
    }
    const newer = message.version > current.version ? message : current;
    // Queued historical frames can be redacted after the message was deleted
    // while preserving their original version. An intervening higher-version
    // receipt still cannot resurrect the body.
    const deleted = current.deleted || message.deleted;
    byId.set(message.id, deleted ? { ...newer, body: "", deleted: true } : newer);
  }
  return [...byId.values()].sort((x, y) =>
    x.createdAt < y.createdAt ? -1 : x.createdAt > y.createdAt ? 1 : x.id < y.id ? -1 : 1);
}

/** Merge an incoming thread over the displayed one without regressing state. */
function mergeLifecycle<T extends CommentThread | Suggestion>(existing: T, incoming: T): T {
  const lifecycle = incoming.version > existing.version ? incoming : existing;
  const other = lifecycle === incoming ? existing : incoming;
  // Older snapshots can omit anchorVersion. In a tie, keep the anchor from
  // the chosen lifecycle record, including when both records are legacy.
  if ((other.anchorVersion ?? 0) <= (lifecycle.anchorVersion ?? 0)) return lifecycle;
  return { ...lifecycle, anchor: other.anchor, orphaned: other.orphaned, anchorVersion: other.anchorVersion };
}

export function mergeThread(existing: CommentThread | undefined, incoming: CommentThread): CommentThread {
  if (!existing) return incoming;
  return { ...mergeLifecycle(existing, incoming), messages: mergeMessages(existing.messages, incoming.messages) };
}

export function mergeSuggestion(existing: Suggestion | undefined, incoming: Suggestion): Suggestion {
  return existing ? mergeLifecycle(existing, incoming) : incoming;
}
