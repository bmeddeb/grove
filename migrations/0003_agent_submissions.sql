-- Bind agent retries to their original operation and audit run.
CREATE TABLE agent_submission (
  document_id uuid NOT NULL REFERENCES document(id),
  actor_id uuid NOT NULL REFERENCES principal(id),
  idempotency_key text NOT NULL,
  request_hash text NOT NULL,
  run_id uuid NOT NULL REFERENCES agent_run(id),
  result_revision bigint,
  error_code text,
  error_message text,
  PRIMARY KEY (document_id, actor_id, idempotency_key),
  FOREIGN KEY (document_id, result_revision) REFERENCES document_version(document_id, revision),
  CHECK ((result_revision IS NOT NULL) <> (error_code IS NOT NULL))
);
