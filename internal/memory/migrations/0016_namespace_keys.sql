-- Namespace keys: one data key per encrypted space (space_keys.go). The 32-byte data key (DEK) is
-- stored only wrapped with AES-256-GCM under a key-encryption key (KEK) the server holds in memory
-- (MEMORY_KEK, or one derived from MEMORY_SESSION_ARCHIVE_KEY). kek_id names that KEK by a
-- fingerprint, never the key; kek_version counts re-wraps (memoryd -rewrap-keys). key_id is the id
-- every sealed record names, so a row stays readable when its space is renamed. A space has at most
-- one key; turning encryption off is not supported, so a row leaves only with its space.
CREATE TABLE arkism.namespace_keys (
 key_id text PRIMARY KEY CHECK (key_id ~ '^[0-9a-f]{32}$'),
 workspace_id text NOT NULL, project_id text NOT NULL,
 wrapped_dek text NOT NULL CHECK (char_length(wrapped_dek) BETWEEN 1 AND 256),
 kek_id text NOT NULL CHECK (kek_id ~ '^[0-9a-f]{16}$'),
 kek_version integer NOT NULL DEFAULT 1 CHECK (kek_version >= 1),
 created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
 rewrapped_at timestamptz,
 UNIQUE (workspace_id, project_id));

-- Rows a re-wrap still has to move to the current KEK.
CREATE INDEX namespace_keys_kek ON arkism.namespace_keys (kek_id);

ALTER TABLE arkism.namespace_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE arkism.namespace_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY arkism_init_owner ON arkism.namespace_keys FOR ALL TO PUBLIC
 USING (current_user='arkism_init') WITH CHECK (current_user='arkism_init');
CREATE POLICY arkism_read ON arkism.namespace_keys FOR SELECT TO PUBLIC USING (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:read')));
CREATE POLICY arkism_insert ON arkism.namespace_keys FOR INSERT TO PUBLIC WITH CHECK (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')));
CREATE POLICY arkism_update ON arkism.namespace_keys FOR UPDATE TO PUBLIC USING (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')))
WITH CHECK (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')));
CREATE POLICY arkism_delete ON arkism.namespace_keys FOR DELETE TO PUBLIC USING (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')));
REVOKE ALL ON arkism.namespace_keys FROM PUBLIC;
DO $$ DECLARE role_name text; BEGIN
 FOREACH role_name IN ARRAY ARRAY['anon','authenticated','service_role','arkism_app'] LOOP
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
   EXECUTE format('REVOKE ALL ON arkism.namespace_keys FROM %I',role_name);
  END IF;
 END LOOP;
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='arkism_app') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON arkism.namespace_keys TO arkism_app;
 END IF;
END $$;
CREATE TRIGGER recovery_write_gate BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE
 ON arkism.namespace_keys FOR EACH STATEMENT
 EXECUTE FUNCTION arkism.check_recovery_write_gate();
