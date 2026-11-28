-- Grove initial schema (PostgreSQL), per docs/architecture/ERD.md.
-- The running dev/test store uses pure-Go SQLite (core/store); this is the
-- production relational schema with composite tenant foreign keys.

CREATE TABLE tenant (
  id uuid PRIMARY KEY,
  name text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE principal (
  id uuid PRIMARY KEY,
  kind text NOT NULL CHECK (kind IN ('human','agent','service')),
  display_name text,
  created_at timestamptz NOT NULL DEFAULT now(),
  disabled_at timestamptz
);

CREATE TABLE tenant_membership (
  tenant_id uuid NOT NULL REFERENCES tenant(id),
  principal_id uuid NOT NULL REFERENCES principal(id),
  role text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant_id, principal_id)
);

CREATE TABLE external_identity (
  id uuid PRIMARY KEY,
  principal_id uuid NOT NULL REFERENCES principal(id),
  issuer text NOT NULL,
  subject text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (issuer, subject)
);

CREATE TABLE document (
  id uuid PRIMARY KEY,
  tenant_id uuid NOT NULL REFERENCES tenant(id),
  created_by uuid NOT NULL REFERENCES principal(id),
  kind text NOT NULL,
  title text NOT NULL,
  schema_id text NOT NULL,
  schema_version int NOT NULL,
  head_revision bigint NOT NULL,
  status text NOT NULL,
  metadata jsonb,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz,
  UNIQUE (id, tenant_id)
);

CREATE TABLE document_version (
  id uuid PRIMARY KEY,
  document_id uuid NOT NULL,
  tenant_id uuid NOT NULL,
  revision bigint NOT NULL,
  parent_version_id uuid,
  author_id uuid NOT NULL REFERENCES principal(id),
  source text NOT NULL,
  content_snapshot jsonb NOT NULL,
  content_hash text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (document_id, revision),
  FOREIGN KEY (document_id, tenant_id) REFERENCES document (id, tenant_id)
);

CREATE TABLE document_operation (
  id uuid PRIMARY KEY,
  document_id uuid NOT NULL,
  tenant_id uuid NOT NULL,
  base_version_id uuid,
  resulting_version_id uuid REFERENCES document_version(id),
  actor_id uuid NOT NULL REFERENCES principal(id),
  operation_type text NOT NULL,
  payload jsonb NOT NULL,
  idempotency_key text,
  outcome text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (document_id, tenant_id) REFERENCES document (id, tenant_id)
);
CREATE UNIQUE INDEX document_operation_idempotency
  ON document_operation (document_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;

CREATE TABLE document_permission (
  document_id uuid NOT NULL REFERENCES document(id),
  principal_id uuid NOT NULL REFERENCES principal(id),
  role text NOT NULL CHECK (role IN ('owner','editor','commenter','viewer')),
  granted_by uuid REFERENCES principal(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (document_id, principal_id)
);

CREATE TABLE asset (
  id uuid PRIMARY KEY,
  tenant_id uuid NOT NULL REFERENCES tenant(id),
  storage_key text NOT NULL,
  media_type text NOT NULL,
  size_bytes bigint NOT NULL,
  content_hash text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (id, tenant_id)
);

CREATE TABLE asset_reference (
  id uuid PRIMARY KEY,
  tenant_id uuid NOT NULL,
  document_id uuid NOT NULL,
  asset_id uuid NOT NULL,
  node_id text,
  usage text,
  FOREIGN KEY (document_id, tenant_id) REFERENCES document (id, tenant_id),
  FOREIGN KEY (asset_id, tenant_id) REFERENCES asset (id, tenant_id)
);
CREATE UNIQUE INDEX asset_reference_node
  ON asset_reference (document_id, asset_id, node_id)
  WHERE node_id IS NOT NULL;

CREATE TABLE agent_run (
  id uuid PRIMARY KEY,
  tenant_id uuid NOT NULL REFERENCES tenant(id),
  document_id uuid NOT NULL,
  principal_id uuid NOT NULL REFERENCES principal(id),
  status text NOT NULL,
  toolset_version text,
  base_revision bigint,
  result_revision bigint,
  started_at timestamptz NOT NULL DEFAULT now(),
  completed_at timestamptz,
  FOREIGN KEY (document_id, tenant_id) REFERENCES document (id, tenant_id)
);

CREATE TABLE agent_action (
  id uuid PRIMARY KEY,
  agent_run_id uuid NOT NULL REFERENCES agent_run(id),
  operation_id uuid REFERENCES document_operation(id),
  action_name text NOT NULL,
  input jsonb,
  result jsonb,
  status text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);