-- PostgreSQL synchronization. Apply after 0001_init.sql before enabling replicas.
CREATE TABLE collaboration_submission (
  document_id uuid NOT NULL REFERENCES document(id),
  actor_id uuid NOT NULL REFERENCES principal(id),
  idempotency_key text NOT NULL,
  request_hash text NOT NULL,
  outcome text NOT NULL CHECK (outcome IN ('accepted', 'conflict', 'rejected')),
  result_revision bigint,
  error_code text,
  error_message text,
  PRIMARY KEY (document_id, actor_id, idempotency_key),
  FOREIGN KEY (document_id, result_revision) REFERENCES document_version(document_id, revision),
  CHECK ((outcome = 'accepted') = (result_revision IS NOT NULL))
);
CREATE INDEX collaboration_operation_version ON document_operation (resulting_version_id);

-- Current presence is shared by replicas but excluded from durable history.
CREATE UNLOGGED TABLE collaboration_presence (
  document_id uuid NOT NULL,
  id text NOT NULL,
  principal_id uuid NOT NULL,
  selection jsonb NOT NULL,
  expires_at bigint NOT NULL,
  PRIMARY KEY (document_id, id)
);
CREATE INDEX collaboration_presence_expiry ON collaboration_presence (expires_at);

-- The previous proposal workflow created its table only in the local store.
CREATE TABLE IF NOT EXISTS agent_proposal (
  id uuid PRIMARY KEY,
  document_id uuid NOT NULL REFERENCES document(id),
  principal_id uuid NOT NULL REFERENCES principal(id),
  base_revision bigint NOT NULL,
  command jsonb NOT NULL,
  status text NOT NULL,
  created_at timestamptz NOT NULL
);
