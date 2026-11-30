-- Durable annotation event outbox (GROVE-187/188/190, GROVE-41 S4 followups).
-- Annotation lifecycle and anchor frames are queued here by committed mutations
-- and polled by document sync sockets on every replica after revalidating read
-- access, mirroring collaboration_presence. dedup suppresses exact idempotent
-- replays of the same committed entity version; NULL dedup values are distinct.
-- Apply before starting upgraded replicas, same rollout rule as 0004–0006.

CREATE TABLE annotation_event (
  seq bigserial PRIMARY KEY,
  document_id uuid NOT NULL,
  kind text NOT NULL,
  action text NOT NULL,
  payload text NOT NULL,
  dedup text,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX annotation_event_dedup
  ON annotation_event (document_id, dedup);
CREATE INDEX annotation_event_document_seq
  ON annotation_event (document_id, seq);
CREATE INDEX annotation_event_created
  ON annotation_event (created_at);