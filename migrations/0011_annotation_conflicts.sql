-- Terminal execution conflicts for keyed agent annotation creates (GROVE-210),
-- mirroring agent_submission in 0003. An exact retry of a failed create replays
-- the recorded conflict even after the head advances; a changed payload under
-- the same key mismatches. Kind namespaces the per-table annotation key spaces.
-- Apply before starting upgraded replicas, same rollout rule as 0004.

CREATE TABLE annotation_conflict (
  document_id uuid NOT NULL,
  tenant_id uuid NOT NULL,
  kind text NOT NULL CHECK (kind IN ('thread','suggestion')),
  idempotency_key text NOT NULL,
  request_hash text NOT NULL,
  error_code text NOT NULL,
  error_message text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (document_id, kind, idempotency_key),
  FOREIGN KEY (document_id, tenant_id) REFERENCES unit (id, tenant_id)
);