-- Retrieval traces: one row per recall search and per skill routing, written after the answer and off
-- its path (retrieval_traces.go). The query is cut to 512 characters and withheld when it carries a
-- secret; results hold at most 50 {id, score} pairs. Rows are never updated except by a space rename;
-- memoryd -audit-expiry deletes them past ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS (default 30).
CREATE TABLE arkism.retrieval_traces (
 id text PRIMARY KEY,
 workspace_id text NOT NULL, project_id text NOT NULL, user_id text NOT NULL DEFAULT '', agent_id text NOT NULL DEFAULT '',
 kind text NOT NULL CHECK (kind IN ('recall','skill_route')),
 query text NOT NULL CHECK (char_length(query) <= 512),
 query_withheld boolean NOT NULL DEFAULT false,
 results jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(results)='array' AND jsonb_array_length(results) <= 50),
 estimated_tokens integer NOT NULL CHECK (estimated_tokens >= 0),
 latency_ms integer NOT NULL CHECK (latency_ms >= 0),
 actor text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT statement_timestamp());

-- Newest first per space (the read API's keyset), and oldest first for retention.
CREATE INDEX retrieval_traces_page ON arkism.retrieval_traces (workspace_id,project_id,created_at DESC,id DESC);
CREATE INDEX retrieval_traces_expiry ON arkism.retrieval_traces (created_at);

ALTER TABLE arkism.retrieval_traces ENABLE ROW LEVEL SECURITY;
ALTER TABLE arkism.retrieval_traces FORCE ROW LEVEL SECURITY;
CREATE POLICY arkism_init_owner ON arkism.retrieval_traces FOR ALL TO PUBLIC
 USING (current_user='arkism_init') WITH CHECK (current_user='arkism_init');
CREATE POLICY arkism_read ON arkism.retrieval_traces FOR SELECT TO PUBLIC USING (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:read')));
CREATE POLICY arkism_insert ON arkism.retrieval_traces FOR INSERT TO PUBLIC WITH CHECK (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')));
CREATE POLICY arkism_update ON arkism.retrieval_traces FOR UPDATE TO PUBLIC USING (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')))
WITH CHECK (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')));
CREATE POLICY arkism_delete ON arkism.retrieval_traces FOR DELETE TO PUBLIC USING (
 (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')));
REVOKE ALL ON arkism.retrieval_traces FROM PUBLIC;
DO $$ DECLARE role_name text; BEGIN
 FOREACH role_name IN ARRAY ARRAY['anon','authenticated','service_role','arkism_app'] LOOP
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
   EXECUTE format('REVOKE ALL ON arkism.retrieval_traces FROM %I',role_name);
  END IF;
 END LOOP;
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='arkism_app') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON arkism.retrieval_traces TO arkism_app;
 END IF;
END $$;
CREATE TRIGGER recovery_write_gate BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE
 ON arkism.retrieval_traces FOR EACH STATEMENT
 EXECUTE FUNCTION arkism.check_recovery_write_gate();
