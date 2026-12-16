-- Task leases: short locks agents take on a file or task in one space so two of them do not edit the
-- same thing at once (task_leases.go). Acquire is one INSERT ... ON CONFLICT DO UPDATE that only takes
-- a row whose lease ran out or that the caller already holds. A lease lasts 10 seconds to one hour;
-- an expired row is simply taken over by the next acquire. The holder is the authenticated principal
-- plus the caller's agent and session label, set by the server, never by the caller alone.
CREATE TABLE arkism.task_leases (
 workspace_id text NOT NULL, project_id text NOT NULL,
 resource_key text NOT NULL CHECK (char_length(resource_key) BETWEEN 1 AND 512),
 holder text NOT NULL CHECK (char_length(holder) BETWEEN 1 AND 1024),
 acquired_at timestamptz NOT NULL DEFAULT statement_timestamp(),
 expires_at timestamptz NOT NULL,
 CHECK (expires_at > acquired_at),
 PRIMARY KEY (workspace_id, project_id, resource_key));

-- Live leases of a space, soonest to expire first.
CREATE INDEX task_leases_expiry ON arkism.task_leases (workspace_id,project_id,expires_at);

ALTER TABLE arkism.task_leases ENABLE ROW LEVEL SECURITY;
ALTER TABLE arkism.task_leases FORCE ROW LEVEL SECURITY;
CREATE POLICY arkism_init_owner ON arkism.task_leases FOR ALL TO PUBLIC
 USING (current_user='arkism_init') WITH CHECK (current_user='arkism_init');
CREATE POLICY arkism_read ON arkism.task_leases FOR SELECT TO PUBLIC USING (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:read')));
CREATE POLICY arkism_insert ON arkism.task_leases FOR INSERT TO PUBLIC WITH CHECK (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')));
CREATE POLICY arkism_update ON arkism.task_leases FOR UPDATE TO PUBLIC USING (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')))
WITH CHECK (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')));
CREATE POLICY arkism_delete ON arkism.task_leases FOR DELETE TO PUBLIC USING (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')));
REVOKE ALL ON arkism.task_leases FROM PUBLIC;
DO $$ DECLARE role_name text; BEGIN
 FOREACH role_name IN ARRAY ARRAY['anon','authenticated','service_role','arkism_app'] LOOP
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
   EXECUTE format('REVOKE ALL ON arkism.task_leases FROM %I',role_name);
  END IF;
 END LOOP;
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='arkism_app') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON arkism.task_leases TO arkism_app;
 END IF;
END $$;
CREATE TRIGGER recovery_write_gate BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE
 ON arkism.task_leases FOR EACH STATEMENT
 EXECUTE FUNCTION arkism.check_recovery_write_gate();
