-- Offline sync (offline_sync.go): a client keeps a cache of the active memories and approved skills of
-- one scope and pulls what changed since its cursor; writes it made offline come back through
-- POST /v1/sync/push and the normal service paths.
--
-- Every insert or update of a memories or skills row takes the next value of one sequence
-- (change_seq) and the id of the writing transaction (change_xid). A pull returns rows ordered by
-- (change_xid, change_seq) and only from transactions older than the oldest one still running, so a
-- transaction that took a lower number but commits later can never be skipped by a cursor that
-- already moved past it. origin_node names the client node whose pushed mutation wrote the row
-- (empty for every other write); the server sets it per transaction, never from the request body.
-- Rows that existed before this migration keep NULL until memoryd's start-up backfill numbers them.
CREATE SEQUENCE arkism.memory_change_seq AS bigint;
ALTER TABLE arkism.memory_records ADD COLUMN change_seq bigint, ADD COLUMN change_xid xid8,
 ADD COLUMN origin_node text NOT NULL DEFAULT '';

-- A pull's keyset per exact scope; the backfill's pending rows.
CREATE INDEX memory_records_sync_changes ON arkism.memory_records
 (workspace_id,project_id,user_id,agent_id,change_xid,change_seq)
 WHERE change_seq IS NOT NULL AND collection IN ('memories','skills');
CREATE INDEX memory_records_sync_pending ON arkism.memory_records (collection,id)
 WHERE change_seq IS NULL AND collection IN ('memories','skills');

CREATE OR REPLACE FUNCTION arkism.memory_records_sync_mark() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 NEW.change_seq := nextval('arkism.memory_change_seq');
 NEW.change_xid := pg_current_xact_id();
 NEW.origin_node := left(COALESCE(current_setting('arkism.origin_node', true), ''), 128);
 RETURN NEW;
END $$;
CREATE TRIGGER memory_records_sync_mark BEFORE INSERT OR UPDATE ON arkism.memory_records FOR EACH ROW
 WHEN (NEW.collection IN ('memories','skills')) EXECUTE FUNCTION arkism.memory_records_sync_mark();

-- A deleted row leaves only its identity, so a cache drops it on the next pull. A space erase
-- removes these rows of its space after the records (space_delete_postgres.go).
CREATE TABLE arkism.sync_tombstones (
 workspace_id text NOT NULL, project_id text NOT NULL, user_id text NOT NULL DEFAULT '', agent_id text NOT NULL DEFAULT '',
 collection text NOT NULL CHECK (collection IN ('memories','skills')),
 record_id text NOT NULL,
 change_seq bigint NOT NULL DEFAULT nextval('arkism.memory_change_seq'),
 change_xid xid8 NOT NULL DEFAULT pg_current_xact_id(),
 deleted_at timestamptz NOT NULL DEFAULT statement_timestamp(),
 PRIMARY KEY (workspace_id,project_id,user_id,agent_id,change_xid,change_seq));

CREATE OR REPLACE FUNCTION arkism.memory_records_sync_tombstone() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 INSERT INTO arkism.sync_tombstones (workspace_id,project_id,user_id,agent_id,collection,record_id)
  VALUES (OLD.workspace_id,OLD.project_id,OLD.user_id,OLD.agent_id,OLD.collection,OLD.id);
 RETURN OLD;
END $$;
CREATE TRIGGER memory_records_sync_tombstone AFTER DELETE ON arkism.memory_records FOR EACH ROW
 WHEN (OLD.collection IN ('memories','skills')) EXECUTE FUNCTION arkism.memory_records_sync_tombstone();

-- One row per pushed mutation and principal: the idempotency ledger and the conflict history.
-- payload_hash detects a reused mutation id; conflict keeps the server state a last-write-wins
-- push replaced, which already passed the service's own checks when it was written.
CREATE TABLE arkism.sync_mutations (
 workspace_id text NOT NULL, project_id text NOT NULL,
 principal text NOT NULL CHECK (char_length(principal) BETWEEN 1 AND 256),
 mutation_id text NOT NULL CHECK (char_length(mutation_id) BETWEEN 1 AND 128),
 origin_node text NOT NULL CHECK (char_length(origin_node) BETWEEN 1 AND 128),
 kind text NOT NULL CHECK (kind IN ('remember','save_work','record_memory_usage','record_skill_usage')),
 payload_hash text NOT NULL,
 status text NOT NULL CHECK (status IN ('applied','conflict_recorded','rejected')),
 result jsonb NOT NULL DEFAULT '{}'::jsonb,
 conflict jsonb,
 received_at timestamptz NOT NULL DEFAULT statement_timestamp(),
 PRIMARY KEY (workspace_id,project_id,principal,mutation_id));

-- The conflict history of a space, newest first.
CREATE INDEX sync_mutations_conflicts ON arkism.sync_mutations (workspace_id,project_id,received_at DESC)
 WHERE status='conflict_recorded';

DO $$ DECLARE t text; role_name text; BEGIN
 FOREACH t IN ARRAY ARRAY['sync_tombstones','sync_mutations'] LOOP
  EXECUTE format('ALTER TABLE arkism.%I ENABLE ROW LEVEL SECURITY', t);
  EXECUTE format('ALTER TABLE arkism.%I FORCE ROW LEVEL SECURITY', t);
  EXECUTE format($p$CREATE POLICY arkism_init_owner ON arkism.%I FOR ALL TO PUBLIC
   USING (current_user='arkism_init') WITH CHECK (current_user='arkism_init')$p$, t);
  EXECUTE format($p$CREATE POLICY arkism_read ON arkism.%I FOR SELECT TO PUBLIC USING (
   (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:read')))$p$, t);
  EXECUTE format($p$CREATE POLICY arkism_insert ON arkism.%I FOR INSERT TO PUBLIC WITH CHECK (
   (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')))$p$, t);
  EXECUTE format($p$CREATE POLICY arkism_update ON arkism.%I FOR UPDATE TO PUBLIC USING (
   (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')))
   WITH CHECK ((workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')))$p$, t);
  EXECUTE format($p$CREATE POLICY arkism_delete ON arkism.%I FOR DELETE TO PUBLIC USING (
   (workspace_id,project_id) IN (SELECT org,project FROM arkism.permitted_scopes('db:write')))$p$, t);
  EXECUTE format('REVOKE ALL ON arkism.%I FROM PUBLIC', t);
  FOREACH role_name IN ARRAY ARRAY['anon','authenticated','service_role','arkism_app'] LOOP
   IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
    EXECUTE format('REVOKE ALL ON arkism.%I FROM %I', t, role_name);
   END IF;
  END LOOP;
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='arkism_app') THEN
   EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON arkism.%I TO arkism_app', t);
  END IF;
  EXECUTE format($p$CREATE TRIGGER recovery_write_gate BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE
   ON arkism.%I FOR EACH STATEMENT EXECUTE FUNCTION arkism.check_recovery_write_gate()$p$, t);
 END LOOP;
END $$;
REVOKE ALL ON SEQUENCE arkism.memory_change_seq FROM PUBLIC;
REVOKE ALL ON FUNCTION arkism.memory_records_sync_mark() FROM PUBLIC;
REVOKE ALL ON FUNCTION arkism.memory_records_sync_tombstone() FROM PUBLIC;
