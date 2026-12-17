-- API keys (api_keys.go): credentials the owner makes in the app for an assistant app that calls the REST
-- API with "Authorization: Bearer <key>" and no browser sign-in.
--
-- Each key becomes its own principal, 'app:<key id>' with role 'agent', holding a fixed action set in
-- exactly one space. The key IS that principal's token: the same expiry (at most 2160 hours, as every
-- principal token), row-level security and permission checks apply as to every other credential, and the
-- owner's token is never handed out. Revoking a key deactivates the principal at once.
--
-- No raw key is stored: the principal keeps its SHA-256 digest like every token, and api_keys keeps only
-- the first characters for recognition. The table has no grant for the application role; it reaches it
-- only through the SECURITY DEFINER functions below, which check their own caller (the owner's token for
-- create, list and revoke; the key itself for its session and last-used time).
CREATE TABLE arkism.api_keys (
 id text PRIMARY KEY CHECK (id ~ '^[0-9a-f]{32}$'),
 name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
 hint text NOT NULL CHECK (hint ~ '^ark_[A-Za-z0-9_-]{6}$'),
 workspace_id text NOT NULL, project_id text NOT NULL,
 user_id text CHECK (user_id IS NULL OR char_length(user_id) BETWEEN 1 AND 128),
 access text NOT NULL CHECK (access IN ('read','write')),
 created_by text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
 expires_at timestamptz NOT NULL,
 last_used_at timestamptz,
 revoked_at timestamptz,
 revoke_reason text CHECK (revoke_reason IS NULL OR revoke_reason IN ('owner','space_removed')),
 CHECK (expires_at > created_at AND expires_at <= created_at + interval '2160 hours'));
CREATE INDEX api_keys_space ON arkism.api_keys (workspace_id,project_id,created_at DESC);

ALTER TABLE arkism.api_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE arkism.api_keys FORCE ROW LEVEL SECURITY;
CREATE POLICY arkism_init_owner ON arkism.api_keys FOR ALL TO PUBLIC
 USING (current_user='arkism_init') WITH CHECK (current_user='arkism_init');
REVOKE ALL ON arkism.api_keys FROM PUBLIC;
DO $$ DECLARE role_name text; BEGIN
 FOREACH role_name IN ARRAY ARRAY['anon','authenticated','service_role','arkism_app'] LOOP
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
   EXECUTE format('REVOKE ALL ON arkism.api_keys FROM %I',role_name);
  END IF;
 END LOOP;
END $$;
CREATE TRIGGER recovery_write_gate BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON arkism.api_keys
 FOR EACH STATEMENT EXECUTE FUNCTION arkism.check_recovery_write_gate();

-- The fixed action sets. 'read' recalls, searches and reads the profile; 'write' adds remembering
-- (capture into review), forgetting by proposal and saving work. Neither may approve, delete, apply skills
-- or manage keys and providers: what a key writes waits for the owner like any agent's claim. db:write is
-- in both: reads leave audit rows and retrieval traces in the space, and the action checks decide every
-- real write.
CREATE OR REPLACE FUNCTION arkism.api_key_actions(access text) RETURNS text[]
LANGUAGE sql IMMUTABLE SET search_path=pg_catalog,arkism AS $$
 SELECT CASE WHEN access IN ('read','write') THEN
  ARRAY['db:read','db:write','external:transfer','external:embedding','context:read',
   'read:memories','read:memory_at','read:memory_list','search:memories','read:sources',
   'read:topic_digests','read:user_digests','read:memory_relations','read:entities','read:mental_models',
   'read:observations','read:directives','read:work_checkpoints']
  || CASE WHEN access='write' THEN
  ARRAY['read:memory_candidates','write:memory_candidates','write:sources',
   'write:work_checkpoints','write:execution_traces','write:maintenance_proposals']
  ELSE ARRAY[]::text[] END
 END
$$;

-- api_key_owner raises unless the current token is a human principal that may manage API keys in the
-- space and holds every action a key there would hand out.
CREATE OR REPLACE FUNCTION arkism.api_key_owner(org text, project text, access text) RETURNS text
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE who text; a text;
BEGIN
 SELECT p.id INTO who FROM arkism.current_principal() p WHERE p.role='human';
 IF who IS NULL OR NOT arkism.has_permission(org,project,'manage:api_keys') THEN
  RAISE EXCEPTION 'api key owner required' USING ERRCODE='AKK02';
 END IF;
 IF access IS NOT NULL THEN
  FOREACH a IN ARRAY arkism.api_key_actions(access) LOOP
   IF NOT arkism.has_permission(org,project,a) THEN
    RAISE EXCEPTION 'api key owner lacks a delegated action' USING ERRCODE='AKK02';
   END IF;
  END LOOP;
 END IF;
 RETURN who;
END $$;

CREATE OR REPLACE FUNCTION arkism.api_key_create(key_id text, key_hash bytea, key_name text, key_hint text,
 org text, project text, uid text, access text, ttl_hours integer)
RETURNS TABLE(created_by text, created_at timestamptz, expires_at timestamptz)
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE who text; pid text := 'app:'||key_id; a text; now_at timestamptz := statement_timestamp(); ends timestamptz;
BEGIN
 who := arkism.api_key_owner(org,project,access);
 IF ttl_hours < 1 OR ttl_hours > 2160 OR octet_length(key_hash) <> 32 THEN
  RAISE EXCEPTION 'api key refused' USING ERRCODE='AKK01';
 END IF;
 IF (SELECT count(*) FROM arkism.api_keys k WHERE k.workspace_id=org AND k.project_id=project AND k.revoked_at IS NULL
  AND k.expires_at>now_at) >= 50 THEN
  RAISE EXCEPTION 'api key limit' USING ERRCODE='AKK03';
 END IF;
 ends := now_at+ttl_hours*interval '1 hour';
 INSERT INTO arkism.api_keys(id,name,hint,workspace_id,project_id,user_id,access,created_by,created_at,expires_at)
  VALUES(key_id,key_name,key_hint,org,project,NULLIF(uid,''),access,who,now_at,ends);
 INSERT INTO arkism.principals(id,role,token_sha256,active) VALUES(pid,'agent',key_hash,true);
 INSERT INTO arkism.principal_token_history(token_sha256,principal_id,issued_at,expires_at) VALUES(key_hash,pid,now_at,ends);
 INSERT INTO arkism.organization_memberships(organization_id,principal_id,active) VALUES(org,pid,true);
 INSERT INTO arkism.project_memberships(organization_id,project_id,principal_id,active) VALUES(org,project,pid,true);
 FOREACH a IN ARRAY arkism.api_key_actions(access) LOOP
  INSERT INTO arkism.principal_permissions(principal_id,organization_id,project_id,action,allowed) VALUES(pid,org,project,a,true);
 END LOOP;
 RETURN QUERY SELECT who,now_at,ends;
END $$;

CREATE OR REPLACE FUNCTION arkism.api_key_list(org text, project text)
RETURNS TABLE(key_id text, name text, hint text, user_id text, access text, created_by text, created_at timestamptz,
 expires_at timestamptz, last_used_at timestamptz, revoked_at timestamptz, revoke_reason text)
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 PERFORM arkism.api_key_owner(org,project,NULL);
 RETURN QUERY SELECT k.id,k.name,k.hint,k.user_id,k.access,k.created_by,k.created_at,k.expires_at,k.last_used_at,
  k.revoked_at,k.revoke_reason
 FROM arkism.api_keys k WHERE k.workspace_id=org AND k.project_id=project ORDER BY k.created_at DESC LIMIT 200;
END $$;

CREATE OR REPLACE FUNCTION arkism.api_key_end(key_id text, reason text) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE changed boolean;
BEGIN
 UPDATE arkism.api_keys SET revoked_at=statement_timestamp(), revoke_reason=reason WHERE id=key_id AND revoked_at IS NULL;
 changed := FOUND;
 UPDATE arkism.principals SET active=false WHERE id='app:'||key_id;
 RETURN changed;
END $$;

CREATE OR REPLACE FUNCTION arkism.api_key_revoke(org text, project text, key_id text) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 PERFORM arkism.api_key_owner(org,project,NULL);
 IF NOT EXISTS (SELECT 1 FROM arkism.api_keys k WHERE k.id=key_id AND k.workspace_id=org AND k.project_id=project) THEN
  RAISE EXCEPTION 'api key not found' USING ERRCODE='AKK04';
 END IF;
 RETURN arkism.api_key_end(key_id,'owner');
END $$;

-- The key behind the current token: its space and user scope, for the assistant API. Empty for any other
-- token, and for a revoked or expired key (current_principal() checks both).
CREATE OR REPLACE FUNCTION arkism.api_key_session()
RETURNS TABLE(key_id text, name text, workspace_id text, project_id text, user_id text, access text, expires_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
 SELECT k.id,k.name,k.workspace_id,k.project_id,k.user_id,k.access,k.expires_at
 FROM arkism.current_principal() p JOIN arkism.api_keys k ON p.id='app:'||k.id AND k.revoked_at IS NULL
$$;

-- Records that the current key was used, at most once a minute.
CREATE OR REPLACE FUNCTION arkism.api_key_touch() RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 UPDATE arkism.api_keys k SET last_used_at=statement_timestamp()
 FROM arkism.current_principal() p
 WHERE p.id='app:'||k.id AND k.revoked_at IS NULL
  AND (k.last_used_at IS NULL OR k.last_used_at < statement_timestamp()-interval '1 minute');
 RETURN FOUND;
END $$;

-- A space that is erased or renamed loses its keys. Revoking only takes access away, so a caller that may
-- write the space may do it.
CREATE OR REPLACE FUNCTION arkism.api_key_revoke_space(org text, project text) RETURNS integer
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE n integer := 0; kid text;
BEGIN
 IF NOT arkism.has_permission(org,project,'db:write') THEN
  RETURN 0;
 END IF;
 FOR kid IN SELECT k.id FROM arkism.api_keys k WHERE k.workspace_id=org AND k.project_id=project AND k.revoked_at IS NULL LOOP
  PERFORM arkism.api_key_end(kid,'space_removed');
  n := n+1;
 END LOOP;
 RETURN n;
END $$;

REVOKE ALL ON FUNCTION arkism.api_key_actions(text), arkism.api_key_owner(text,text,text),
 arkism.api_key_create(text,bytea,text,text,text,text,text,text,integer), arkism.api_key_list(text,text),
 arkism.api_key_end(text,text), arkism.api_key_revoke(text,text,text), arkism.api_key_session(),
 arkism.api_key_touch(), arkism.api_key_revoke_space(text,text) FROM PUBLIC;
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='arkism_app') THEN
  GRANT EXECUTE ON FUNCTION arkism.api_key_actions(text),
   arkism.api_key_create(text,bytea,text,text,text,text,text,text,integer), arkism.api_key_list(text,text),
   arkism.api_key_revoke(text,text,text), arkism.api_key_session(), arkism.api_key_touch(),
   arkism.api_key_revoke_space(text,text) TO arkism_app;
 END IF;
END $$;
