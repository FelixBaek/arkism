-- OAuth for the remote MCP endpoint (oauth_server.go). A cloud assistant (claude.ai, ChatGPT, Meta Muse)
-- registers a client, the owner approves it on a consent page, and the assistant receives a short-lived
-- access token plus a rotating refresh token.
--
-- Each approval (a grant) becomes its own principal, 'oauth:<grant id>' with role 'agent', holding a fixed
-- action set in exactly one space. Its access token IS that principal's token: the same expiry, row-level
-- security and permission checks as every other credential apply, and the owner token is never handed out.
-- A refresh replaces the principal's token digest, so only the newest access token works. Revoking a grant
-- deactivates the principal at once.
--
-- No raw secret is stored: client ids are public, codes and tokens are kept as SHA-256 digests. The tables
-- have no grant for the application role; it reaches them only through the SECURITY DEFINER functions
-- below, each of which checks its own caller (the owner's token for consent, list and revoke; the client's
-- code or refresh token for the token endpoint).
CREATE TABLE arkism.oauth_clients (
 client_id text PRIMARY KEY CHECK (client_id ~ '^[A-Za-z0-9_-]{22,64}$'),
 client_name text NOT NULL CHECK (char_length(client_name) BETWEEN 1 AND 120),
 redirect_uris text[] NOT NULL CHECK (cardinality(redirect_uris) BETWEEN 1 AND 8),
 created_at timestamptz NOT NULL DEFAULT statement_timestamp());

CREATE TABLE arkism.oauth_grants (
 id text PRIMARY KEY CHECK (id ~ '^[0-9a-f]{32}$'),
 client_id text NOT NULL REFERENCES arkism.oauth_clients(client_id) ON DELETE RESTRICT,
 workspace_id text NOT NULL, project_id text NOT NULL,
 access text NOT NULL CHECK (access IN ('read','write')),
 resource text NOT NULL CHECK (char_length(resource) BETWEEN 1 AND 2048),
 granted_by text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
 refreshed_at timestamptz,
 access_expires_at timestamptz NOT NULL,
 revoked_at timestamptz,
 revoke_reason text CHECK (revoke_reason IS NULL OR revoke_reason IN ('owner','client','refresh_reuse','code_reuse','space_removed')));
CREATE INDEX oauth_grants_space ON arkism.oauth_grants (workspace_id,project_id,created_at DESC);
CREATE INDEX oauth_grants_client ON arkism.oauth_grants (client_id);

-- An authorization code the owner approved: one use, a few minutes, bound to the client, redirect URI,
-- PKCE challenge (S256) and resource.
CREATE TABLE arkism.oauth_codes (
 code_sha256 bytea PRIMARY KEY CHECK (octet_length(code_sha256)=32),
 client_id text NOT NULL REFERENCES arkism.oauth_clients(client_id) ON DELETE CASCADE,
 redirect_uri text NOT NULL, code_challenge text NOT NULL CHECK (code_challenge ~ '^[A-Za-z0-9_-]{43}$'),
 resource text NOT NULL, workspace_id text NOT NULL, project_id text NOT NULL,
 access text NOT NULL CHECK (access IN ('read','write')),
 granted_by text NOT NULL,
 expires_at timestamptz NOT NULL, used_at timestamptz,
 grant_id text REFERENCES arkism.oauth_grants(id) ON DELETE CASCADE);

-- Refresh tokens of one grant. A used one is kept until it expires: presenting it again is reuse,
-- which revokes the whole grant.
CREATE TABLE arkism.oauth_refresh_tokens (
 token_sha256 bytea PRIMARY KEY CHECK (octet_length(token_sha256)=32),
 grant_id text NOT NULL REFERENCES arkism.oauth_grants(id) ON DELETE CASCADE,
 issued_at timestamptz NOT NULL DEFAULT statement_timestamp(),
 expires_at timestamptz NOT NULL, used_at timestamptz);
CREATE INDEX oauth_refresh_tokens_grant ON arkism.oauth_refresh_tokens (grant_id);

DO $$ DECLARE t text; role_name text; BEGIN
 FOREACH t IN ARRAY ARRAY['oauth_clients','oauth_grants','oauth_codes','oauth_refresh_tokens'] LOOP
  EXECUTE format('ALTER TABLE arkism.%I ENABLE ROW LEVEL SECURITY', t);
  EXECUTE format('ALTER TABLE arkism.%I FORCE ROW LEVEL SECURITY', t);
  EXECUTE format('CREATE POLICY arkism_init_owner ON arkism.%I FOR ALL TO PUBLIC USING (current_user=''arkism_init'') WITH CHECK (current_user=''arkism_init'')', t);
  EXECUTE format('REVOKE ALL ON arkism.%I FROM PUBLIC', t);
  FOREACH role_name IN ARRAY ARRAY['anon','authenticated','service_role','arkism_app'] LOOP
   IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
    EXECUTE format('REVOKE ALL ON arkism.%I FROM %I', t, role_name);
   END IF;
  END LOOP;
  EXECUTE format('CREATE TRIGGER recovery_write_gate BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON arkism.%I FOR EACH STATEMENT EXECUTE FUNCTION arkism.check_recovery_write_gate()', t);
 END LOOP;
END $$;

-- The fixed action sets. 'read' recalls and searches; 'write' adds proposing memories, saving work and
-- adding documents. Neither may approve, delete, apply skills or manage providers. db:write is in both:
-- reads leave audit rows and retrieval traces in the space, and the action checks above decide every
-- real write.
CREATE OR REPLACE FUNCTION arkism.oauth_actions(access text) RETURNS text[]
LANGUAGE sql IMMUTABLE SET search_path=pg_catalog,arkism AS $$
 SELECT CASE access
  WHEN 'read' THEN ARRAY['db:read','db:write','external:transfer','context:read',
   'read:memories','search:memories','read:skills','read:skill_versions','search:skill_versions',
   'read:wiki_pages','read:wiki_links','read:knowledge_sources','read:knowledge_documents','retrieve:knowledge',
   'read:topic_digests','read:user_digests','read:memory_relations','read:entities','read:mental_models',
   'read:observations','read:directives','read:work_checkpoints']
  WHEN 'write' THEN ARRAY['db:read','db:write','external:transfer','context:read',
   'read:memories','search:memories','read:skills','read:skill_versions','search:skill_versions',
   'read:wiki_pages','read:wiki_links','read:knowledge_sources','read:knowledge_documents','retrieve:knowledge',
   'read:topic_digests','read:user_digests','read:memory_relations','read:entities','read:mental_models',
   'read:observations','read:directives','read:work_checkpoints',
   'read:memory_candidates','write:memory_candidates','write:work_checkpoints','write:execution_traces',
   'write:maintenance_proposals','write:merge_proposals','write:knowledge_sources','write:knowledge_chunks']
 END
$$;

-- oauth_owner raises unless the current token is a human principal that may manage OAuth grants in the
-- space and holds every action a grant there would hand out.
CREATE OR REPLACE FUNCTION arkism.oauth_owner(org text, project text, access text) RETURNS text
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE who text; a text;
BEGIN
 SELECT p.id INTO who FROM arkism.current_principal() p WHERE p.role='human';
 IF who IS NULL OR NOT arkism.has_permission(org,project,'manage:oauth_grants') THEN
  RAISE EXCEPTION 'oauth owner required' USING ERRCODE='AKO02';
 END IF;
 IF access IS NOT NULL THEN
  FOREACH a IN ARRAY arkism.oauth_actions(access) LOOP
   IF NOT arkism.has_permission(org,project,a) THEN
    RAISE EXCEPTION 'oauth owner lacks a delegated action' USING ERRCODE='AKO02';
   END IF;
  END LOOP;
 END IF;
 RETURN who;
END $$;

CREATE OR REPLACE FUNCTION arkism.oauth_revoke(grant_id text, reason text) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE changed boolean;
BEGIN
 UPDATE arkism.oauth_grants SET revoked_at=statement_timestamp(), revoke_reason=reason
  WHERE id=grant_id AND revoked_at IS NULL;
 changed := FOUND;
 UPDATE arkism.principals SET active=false WHERE id='oauth:'||grant_id;
 DELETE FROM arkism.oauth_refresh_tokens WHERE oauth_refresh_tokens.grant_id=oauth_revoke.grant_id;
 RETURN changed;
END $$;

-- Registration also expires clients nobody approved within a day, and stale codes.
CREATE OR REPLACE FUNCTION arkism.oauth_register_client(id text, name text, uris text[], max_clients integer) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 DELETE FROM arkism.oauth_codes WHERE expires_at < statement_timestamp()-interval '1 day';
 DELETE FROM arkism.oauth_clients c WHERE c.created_at < statement_timestamp()-interval '1 day'
  AND NOT EXISTS (SELECT 1 FROM arkism.oauth_grants g WHERE g.client_id=c.client_id);
 IF (SELECT count(*) FROM arkism.oauth_clients) >= max_clients THEN
  RAISE EXCEPTION 'oauth client limit' USING ERRCODE='AKO03';
 END IF;
 INSERT INTO arkism.oauth_clients(client_id,client_name,redirect_uris) VALUES(id,name,uris);
END $$;

CREATE OR REPLACE FUNCTION arkism.oauth_client(id text) RETURNS TABLE(client_name text, redirect_uris text[])
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
 SELECT c.client_name,c.redirect_uris FROM arkism.oauth_clients c WHERE c.client_id=id
$$;

CREATE OR REPLACE FUNCTION arkism.oauth_issue_code(code bytea, client text, redirect text, challenge text, res text,
 org text, project text, access text, ttl_seconds integer) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE who text;
BEGIN
 who := arkism.oauth_owner(org,project,access);
 IF ttl_seconds < 30 OR ttl_seconds > 600 OR NOT EXISTS (SELECT 1 FROM arkism.oauth_clients c WHERE c.client_id=client AND redirect=ANY(c.redirect_uris)) THEN
  RAISE EXCEPTION 'oauth code refused' USING ERRCODE='AKO01';
 END IF;
 INSERT INTO arkism.oauth_codes(code_sha256,client_id,redirect_uri,code_challenge,resource,workspace_id,project_id,access,granted_by,expires_at)
 VALUES(code,client,redirect,challenge,res,org,project,access,who,statement_timestamp()+ttl_seconds*interval '1 second');
 RETURN who;
END $$;

-- oauth_put_token makes the grant's principal hold access_hash as its only token. Expired earlier tokens
-- of the principal are dropped; each rotation starts a new history chain.
CREATE OR REPLACE FUNCTION arkism.oauth_put_token(grant_id text, access_hash bytea, access_ttl integer) RETURNS timestamptz
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE pid text := 'oauth:'||grant_id; ends timestamptz := statement_timestamp()+access_ttl*interval '1 second';
BEGIN
 INSERT INTO arkism.principal_token_history(token_sha256,principal_id,issued_at,expires_at)
  VALUES(access_hash,pid,statement_timestamp(),ends);
 UPDATE arkism.principals SET token_sha256=access_hash WHERE id=pid;
 DELETE FROM arkism.principal_token_history h WHERE h.principal_id=pid AND h.token_sha256<>access_hash
  AND h.expires_at<statement_timestamp();
 UPDATE arkism.oauth_grants SET access_expires_at=ends WHERE id=grant_id;
 RETURN ends;
END $$;

CREATE OR REPLACE FUNCTION arkism.oauth_redeem_code(code bytea, client text, redirect text, challenge text, res text,
 new_grant text, access_hash bytea, access_ttl integer, refresh_hash bytea, refresh_ttl integer)
RETURNS TABLE(grant_id text, workspace_id text, project_id text, access text, access_expires_at timestamptz)
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE c arkism.oauth_codes; pid text := 'oauth:'||new_grant; a text; ends timestamptz;
BEGIN
 SELECT * INTO c FROM arkism.oauth_codes WHERE code_sha256=code FOR UPDATE;
 IF NOT FOUND THEN
  RETURN;
 END IF;
 IF c.used_at IS NOT NULL THEN
  -- A code presented twice may have been stolen: the grant it produced ends (RFC 6749 4.1.2).
  IF c.grant_id IS NOT NULL THEN
   PERFORM arkism.oauth_revoke(c.grant_id,'code_reuse');
  END IF;
  RETURN;
 END IF;
 UPDATE arkism.oauth_codes SET used_at=statement_timestamp() WHERE code_sha256=code;
 IF c.expires_at<=statement_timestamp() OR c.client_id<>client OR c.redirect_uri<>redirect
  OR c.code_challenge<>challenge OR c.resource<>res THEN
  RETURN;
 END IF;
 INSERT INTO arkism.oauth_grants(id,client_id,workspace_id,project_id,access,resource,granted_by,access_expires_at)
  VALUES(new_grant,c.client_id,c.workspace_id,c.project_id,c.access,c.resource,c.granted_by,statement_timestamp());
 UPDATE arkism.oauth_codes SET grant_id=new_grant WHERE code_sha256=code;
 INSERT INTO arkism.principals(id,role,token_sha256,active) VALUES(pid,'agent',access_hash,true);
 INSERT INTO arkism.organization_memberships(organization_id,principal_id,active) VALUES(c.workspace_id,pid,true);
 INSERT INTO arkism.project_memberships(organization_id,project_id,principal_id,active) VALUES(c.workspace_id,c.project_id,pid,true);
 FOREACH a IN ARRAY arkism.oauth_actions(c.access) LOOP
  INSERT INTO arkism.principal_permissions(principal_id,organization_id,project_id,action,allowed) VALUES(pid,c.workspace_id,c.project_id,a,true);
 END LOOP;
 ends := arkism.oauth_put_token(new_grant,access_hash,access_ttl);
 INSERT INTO arkism.oauth_refresh_tokens(token_sha256,grant_id,expires_at)
  VALUES(refresh_hash,new_grant,statement_timestamp()+refresh_ttl*interval '1 second');
 RETURN QUERY SELECT new_grant,c.workspace_id,c.project_id,c.access,ends;
END $$;

-- A refresh token used a second time revokes its grant and answers with reused=true, so the revocation
-- commits; the caller refuses the request.
CREATE OR REPLACE FUNCTION arkism.oauth_refresh(old_hash bytea, client text, res text,
 access_hash bytea, access_ttl integer, refresh_hash bytea, refresh_ttl integer)
RETURNS TABLE(grant_id text, workspace_id text, project_id text, access text, access_expires_at timestamptz, reused boolean)
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE t arkism.oauth_refresh_tokens; g arkism.oauth_grants; ends timestamptz;
BEGIN
 SELECT * INTO t FROM arkism.oauth_refresh_tokens WHERE token_sha256=old_hash FOR UPDATE;
 IF NOT FOUND THEN
  RETURN;
 END IF;
 SELECT * INTO g FROM arkism.oauth_grants WHERE id=t.grant_id FOR UPDATE;
 IF g.client_id<>client THEN
  RETURN;
 END IF;
 IF t.used_at IS NOT NULL THEN
  PERFORM arkism.oauth_revoke(g.id,'refresh_reuse');
  RETURN QUERY SELECT g.id,g.workspace_id,g.project_id,g.access,g.access_expires_at,true;
  RETURN;
 END IF;
 IF g.revoked_at IS NOT NULL OR t.expires_at<=statement_timestamp() OR (res<>'' AND res<>g.resource) THEN
  RETURN;
 END IF;
 UPDATE arkism.oauth_refresh_tokens SET used_at=statement_timestamp() WHERE token_sha256=old_hash;
 DELETE FROM arkism.oauth_refresh_tokens r WHERE r.grant_id=g.id AND r.expires_at<statement_timestamp();
 INSERT INTO arkism.oauth_refresh_tokens(token_sha256,grant_id,expires_at)
  VALUES(refresh_hash,g.id,statement_timestamp()+refresh_ttl*interval '1 second');
 ends := arkism.oauth_put_token(g.id,access_hash,access_ttl);
 UPDATE arkism.oauth_grants SET refreshed_at=statement_timestamp() WHERE id=g.id;
 RETURN QUERY SELECT g.id,g.workspace_id,g.project_id,g.access,ends,false;
END $$;

-- RFC 7009: the client revokes an access or refresh token it holds; the whole grant ends.
CREATE OR REPLACE FUNCTION arkism.oauth_revoke_token(token bytea, client text)
RETURNS TABLE(grant_id text, workspace_id text, project_id text)
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE g arkism.oauth_grants;
BEGIN
 SELECT x.* INTO g FROM arkism.oauth_grants x WHERE x.client_id=client AND x.revoked_at IS NULL AND (
  x.id IN (SELECT r.grant_id FROM arkism.oauth_refresh_tokens r WHERE r.token_sha256=token) OR
  'oauth:'||x.id IN (SELECT p.id FROM arkism.principals p WHERE p.token_sha256=token));
 IF NOT FOUND THEN
  RETURN;
 END IF;
 PERFORM arkism.oauth_revoke(g.id,'client');
 RETURN QUERY SELECT g.id,g.workspace_id,g.project_id;
END $$;

-- The grant behind the current token, for the MCP endpoint that checks its audience.
CREATE OR REPLACE FUNCTION arkism.oauth_token_session()
RETURNS TABLE(grant_id text, client_id text, client_name text, workspace_id text, project_id text, access text, resource text, expires_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
 SELECT g.id,g.client_id,c.client_name,g.workspace_id,g.project_id,g.access,g.resource,g.access_expires_at
 FROM arkism.current_principal() p
 JOIN arkism.oauth_grants g ON p.id='oauth:'||g.id AND g.revoked_at IS NULL
 JOIN arkism.oauth_clients c ON c.client_id=g.client_id
$$;

CREATE OR REPLACE FUNCTION arkism.oauth_list_grants(org text, project text)
RETURNS TABLE(grant_id text, client_id text, client_name text, access text, resource text, granted_by text,
 created_at timestamptz, refreshed_at timestamptz, access_expires_at timestamptz, revoked_at timestamptz, revoke_reason text)
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 PERFORM arkism.oauth_owner(org,project,NULL);
 RETURN QUERY SELECT g.id,g.client_id,c.client_name,g.access,g.resource,g.granted_by,g.created_at,g.refreshed_at,
  g.access_expires_at,g.revoked_at,g.revoke_reason
 FROM arkism.oauth_grants g JOIN arkism.oauth_clients c ON c.client_id=g.client_id
 WHERE g.workspace_id=org AND g.project_id=project ORDER BY g.created_at DESC LIMIT 200;
END $$;

CREATE OR REPLACE FUNCTION arkism.oauth_owner_revoke(org text, project text, id text) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 PERFORM arkism.oauth_owner(org,project,NULL);
 IF NOT EXISTS (SELECT 1 FROM arkism.oauth_grants g WHERE g.id=oauth_owner_revoke.id AND g.workspace_id=org AND g.project_id=project) THEN
  RAISE EXCEPTION 'oauth grant not found' USING ERRCODE='AKO04';
 END IF;
 RETURN arkism.oauth_revoke(id,'owner');
END $$;

-- A space that is erased or renamed loses its grants. Revoking only takes access away, so a caller that
-- may write the space may do it.
CREATE OR REPLACE FUNCTION arkism.oauth_revoke_space(org text, project text) RETURNS integer
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE n integer := 0; gid text;
BEGIN
 IF NOT arkism.has_permission(org,project,'db:write') THEN
  RETURN 0;
 END IF;
 FOR gid IN SELECT g.id FROM arkism.oauth_grants g WHERE g.workspace_id=org AND g.project_id=project AND g.revoked_at IS NULL LOOP
  PERFORM arkism.oauth_revoke(gid,'space_removed');
  n := n+1;
 END LOOP;
 RETURN n;
END $$;

REVOKE ALL ON FUNCTION arkism.oauth_actions(text), arkism.oauth_owner(text,text,text), arkism.oauth_revoke(text,text),
 arkism.oauth_register_client(text,text,text[],integer), arkism.oauth_client(text),
 arkism.oauth_issue_code(bytea,text,text,text,text,text,text,text,integer), arkism.oauth_put_token(text,bytea,integer),
 arkism.oauth_redeem_code(bytea,text,text,text,text,text,bytea,integer,bytea,integer),
 arkism.oauth_refresh(bytea,text,text,bytea,integer,bytea,integer), arkism.oauth_revoke_token(bytea,text),
 arkism.oauth_token_session(), arkism.oauth_list_grants(text,text), arkism.oauth_owner_revoke(text,text,text),
 arkism.oauth_revoke_space(text,text) FROM PUBLIC;
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='arkism_app') THEN
  GRANT EXECUTE ON FUNCTION arkism.oauth_actions(text), arkism.oauth_register_client(text,text,text[],integer),
   arkism.oauth_client(text), arkism.oauth_issue_code(bytea,text,text,text,text,text,text,text,integer),
   arkism.oauth_redeem_code(bytea,text,text,text,text,text,bytea,integer,bytea,integer),
   arkism.oauth_refresh(bytea,text,text,bytea,integer,bytea,integer), arkism.oauth_revoke_token(bytea,text),
   arkism.oauth_token_session(), arkism.oauth_list_grants(text,text), arkism.oauth_owner_revoke(text,text,text),
   arkism.oauth_revoke_space(text,text) TO arkism_app;
 END IF;
END $$;
