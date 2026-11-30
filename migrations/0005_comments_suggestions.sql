-- Grove comments and suggestions (PostgreSQL), per docs/architecture/ERD.md
-- and COMMENTS_SUGGESTIONS.md (GROVE-41 S3). Annotations are durable entities
-- keyed by unit; they never advance head_revision or change content_hash.
-- Apply before starting upgraded replicas, same rollout rule as 0004.

CREATE TABLE comment_thread (
  id uuid PRIMARY KEY,
  document_id uuid NOT NULL,
  tenant_id uuid NOT NULL,
  anchor jsonb,
  orphaned integer NOT NULL DEFAULT 0,
  resolved integer NOT NULL DEFAULT 0,
  created_by uuid NOT NULL REFERENCES principal(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  resolved_by uuid REFERENCES principal(id),
  resolved_at timestamptz,
  version bigint NOT NULL DEFAULT 1,
  idempotency_key text,
  request_hash text,
  FOREIGN KEY (document_id, tenant_id) REFERENCES unit (id, tenant_id)
);
CREATE UNIQUE INDEX comment_thread_idempotency
  ON comment_thread (document_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;
CREATE INDEX comment_thread_document_resolved
  ON comment_thread (document_id, resolved);

CREATE TABLE comment_message (
  id uuid PRIMARY KEY,
  thread_id uuid NOT NULL REFERENCES comment_thread(id),
  document_id uuid NOT NULL,
  tenant_id uuid NOT NULL,
  author_id uuid NOT NULL REFERENCES principal(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  edited_at timestamptz,
  body text NOT NULL,
  deleted integer NOT NULL DEFAULT 0,
  version bigint NOT NULL DEFAULT 1,
  idempotency_key text,
  request_hash text,
  FOREIGN KEY (document_id, tenant_id) REFERENCES unit (id, tenant_id)
);
CREATE UNIQUE INDEX comment_message_idempotency
  ON comment_message (document_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;
CREATE INDEX comment_message_thread
  ON comment_message (thread_id, created_at, id);

CREATE TABLE suggestion (
  id uuid PRIMARY KEY,
  document_id uuid NOT NULL,
  tenant_id uuid NOT NULL,
  command jsonb NOT NULL,
  base_revision bigint NOT NULL,
  anchor jsonb,
  orphaned integer NOT NULL DEFAULT 0,
  status text NOT NULL DEFAULT 'open'
    CHECK (status IN ('open','accepted','rejected','withdrawn')),
  author_id uuid NOT NULL REFERENCES principal(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  decided_by uuid REFERENCES principal(id),
  decided_at timestamptz,
  result_revision bigint,
  version bigint NOT NULL DEFAULT 1,
  idempotency_key text,
  request_hash text,
  FOREIGN KEY (document_id, tenant_id) REFERENCES unit (id, tenant_id)
);
CREATE UNIQUE INDEX suggestion_idempotency
  ON suggestion (document_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;
CREATE INDEX suggestion_document_status
  ON suggestion (document_id, status);