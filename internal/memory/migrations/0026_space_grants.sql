-- Nobody reads or writes a project without a grant there, and only the schema owner could write grants. So
-- copying a space to a new name and renaming one were refused on every real install. These functions do that
-- much and no more, for the person who administers the source space (a human principal with
-- write:space_configs and as_user:* there) and for the schema owner itself (memoryd --space-rename):
--   * a copy starts a new name with the grants of that person and of the server's own workers;
--   * a rename gives the new name every grant of the old one, and takes them from the old name at the end.
-- Each grant is as it is in the source, so nobody gets more than they have there. A name that keeps a row
-- of any table, or that another person or agent has a grant for, is in use and is refused. Of a deleted space
-- two things stay under its name: the audit row that says who deleted it, which holds the name until the audit
-- retention removes it, and the decision counts, which nothing removes. Those alone do not hold a name; the
-- space that takes it starts counting anew.

-- The administrator's principal id; NULL for the schema owner's own connection.
CREATE OR REPLACE FUNCTION arkism.space_admin(org text, project text) RETURNS text
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE who text; who_role text;
BEGIN
 SELECT p.id,p.role INTO who,who_role FROM arkism.current_principal() p WHERE p.active;
 IF who IS NULL AND EXISTS (SELECT 1 FROM pg_catalog.pg_roles
   WHERE rolname=COALESCE(NULLIF(current_setting('role',true),'none'),session_user::text)
   AND (rolsuper OR rolbypassrls OR rolname='arkism_init')) THEN
  RETURN NULL;
 END IF;
 IF who_role IS DISTINCT FROM 'human' OR NOT arkism.has_permission(org,project,'write:space_configs')
  OR NOT arkism.user_scope_permitted(org,project,'*') THEN
  RAISE EXCEPTION 'space administrator required' USING ERRCODE='AKS01';
 END IF;
 RETURN who;
END $$;

-- What is kept under a project name: records per collection and rows per table. The collections come from a
-- loose index scan, so a name nobody uses costs one probe per collection, not a pass over every record.
CREATE OR REPLACE FUNCTION arkism.space_contents(org text, project text) RETURNS TABLE(part text, name text, n bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
 WITH RECURSIVE c(collection) AS (
  SELECT min(r.collection) FROM arkism.memory_records r
  UNION ALL
  SELECT (SELECT min(r.collection) FROM arkism.memory_records r WHERE r.collection>c.collection) FROM c WHERE c.collection IS NOT NULL)
 SELECT 'record',c.collection,x.n FROM c CROSS JOIN LATERAL (SELECT count(*) AS n FROM arkism.memory_records r
  WHERE r.collection=c.collection AND r.workspace_id=org AND r.project_id=project) x WHERE c.collection IS NOT NULL
 UNION ALL SELECT 'table','entities',count(*) FROM arkism.entities WHERE organization_id=org AND project_id=project
 UNION ALL SELECT 'table','relations',count(*) FROM arkism.relations WHERE organization_id=org AND project_id=project
 UNION ALL SELECT 'table','execution_traces',count(*) FROM arkism.execution_traces WHERE organization_id=org AND project_id=project
 UNION ALL SELECT 'table','source_events',count(*) FROM arkism.source_events WHERE organization_id=org AND project_id=project
 UNION ALL SELECT 'table','code_repos',count(*) FROM arkism.code_repos WHERE organization_id=org AND project_id=project
 UNION ALL SELECT 'table','code_symbols',count(*) FROM arkism.code_symbols WHERE organization_id=org AND project_id=project
 UNION ALL SELECT 'table','code_edges',count(*) FROM arkism.code_edges WHERE organization_id=org AND project_id=project
 UNION ALL SELECT 'table','decision_daily_counts',count(*) FROM arkism.decision_daily_counts WHERE workspace_id=org AND project_id=project
 UNION ALL SELECT 'table','retrieval_traces',count(*) FROM arkism.retrieval_traces WHERE workspace_id=org AND project_id=project
 UNION ALL SELECT 'table','task_leases',count(*) FROM arkism.task_leases WHERE workspace_id=org AND project_id=project
 UNION ALL SELECT 'table','namespace_keys',count(*) FROM arkism.namespace_keys WHERE workspace_id=org AND project_id=project
 UNION ALL SELECT 'table','sync_tombstones',count(*) FROM arkism.sync_tombstones WHERE workspace_id=org AND project_id=project
 UNION ALL SELECT 'table','sync_mutations',count(*) FROM arkism.sync_mutations WHERE workspace_id=org AND project_id=project
 UNION ALL SELECT 'table','oauth_grants',count(*) FROM arkism.oauth_grants WHERE workspace_id=org AND project_id=project AND revoked_at IS NULL
 UNION ALL SELECT 'table','api_keys',count(*) FROM arkism.api_keys WHERE workspace_id=org AND project_id=project AND revoked_at IS NULL
 UNION ALL SELECT 'grant','project_memberships',count(*) FROM arkism.project_memberships WHERE organization_id=org AND project_id=project
 UNION ALL SELECT 'grant','principal_permissions',count(*) FROM arkism.principal_permissions WHERE organization_id=org AND project_id=project
$$;

CREATE OR REPLACE FUNCTION arkism.space_inventory(org text, project text) RETURNS TABLE(part text, name text, n bigint)
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 PERFORM arkism.space_admin(org,project);
 RETURN QUERY SELECT x.part,x.name,x.n FROM arkism.space_contents(org,project) x WHERE x.n>0;
END $$;

-- Whether a space may take a project name. A rename (moving) looks past the administrator's own grant for the
-- new name; for a copy that grant decides on its own what they may do there.
CREATE OR REPLACE FUNCTION arkism.space_name_free(org text, source text, target text, moving boolean) RETURNS boolean
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE who text := arkism.space_admin(org,source);
BEGIN
 RETURN source<>target
  AND NOT EXISTS (SELECT 1 FROM arkism.space_contents(org,target) x WHERE x.n>0 AND x.part<>'grant' AND x.name<>'decision_daily_counts')
  AND NOT EXISTS (SELECT 1 FROM arkism.project_memberships m JOIN arkism.principals p ON p.id=m.principal_id
   WHERE m.organization_id=org AND m.project_id=target AND p.role IN ('human','agent')
    AND p.id IS DISTINCT FROM CASE WHEN moving THEN who END);
END $$;

CREATE OR REPLACE FUNCTION arkism.open_space(org text, source text, target text, moving boolean) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE who text := arkism.space_admin(org,source);
BEGIN
 IF NOT arkism.space_name_free(org,source,target,moving) THEN
  RAISE EXCEPTION 'project name in use' USING ERRCODE='AKS02';
 END IF;
 DELETE FROM arkism.decision_daily_counts WHERE workspace_id=org AND project_id=target;
 INSERT INTO arkism.project_memberships AS t (organization_id,project_id,principal_id,active)
  SELECT org,target,m.principal_id,m.active FROM arkism.project_memberships m JOIN arkism.principals p ON p.id=m.principal_id
  WHERE m.organization_id=org AND m.project_id=source AND (moving OR p.id=who OR p.role NOT IN ('human','agent'))
  ON CONFLICT (organization_id,project_id,principal_id) DO UPDATE SET active=t.active OR excluded.active;
 INSERT INTO arkism.principal_permissions AS t (principal_id,organization_id,project_id,action,allowed)
  SELECT x.principal_id,org,target,x.action,x.allowed FROM arkism.principal_permissions x JOIN arkism.principals p ON p.id=x.principal_id
  WHERE x.organization_id=org AND x.project_id=source AND (moving OR p.id=who OR p.role NOT IN ('human','agent'))
  ON CONFLICT (principal_id,organization_id,project_id,action) DO UPDATE SET allowed=t.allowed OR excluded.allowed;
END $$;

-- Whether an export or an import of a space, or a copy from or to it, was started since then and has not ended:
-- the space may then not be deleted, cleared or renamed. The row of a copy lies in its source.
CREATE OR REPLACE FUNCTION arkism.space_copying(org text, project text, since timestamptz) RETURNS boolean
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 IF NOT arkism.has_permission(org,project,'db:write') AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles
   WHERE rolname=COALESCE(NULLIF(current_setting('role',true),'none'),session_user::text) AND (rolsuper OR rolbypassrls OR rolname='arkism_init')) THEN
  RAISE EXCEPTION 'write permission required' USING ERRCODE='AKS01';
 END IF;
 RETURN EXISTS (SELECT 1 FROM arkism.memory_records WHERE collection='jobs' AND kind IN ('space_export','space_import','space_clone')
  AND updated_at>since AND workspace_id=org AND doc->'space_job'->>'state'='queued'
  AND (project_id=project OR doc->'space_job'->'target'->>'project_id'=project));
END $$;

-- Those of the names that have no access to the space, for whoever may write for everybody there: an import
-- says which people's memories it stored that nobody can see yet.
CREATE OR REPLACE FUNCTION arkism.space_strangers(org text, project text, names text[]) RETURNS SETOF text
LANGUAGE plpgsql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
BEGIN
 IF NOT arkism.user_scope_permitted(org,project,'*') THEN
  RAISE EXCEPTION 'space administrator required' USING ERRCODE='AKS01';
 END IF;
 RETURN QUERY SELECT x FROM unnest(names) x WHERE NOT EXISTS (SELECT 1 FROM arkism.project_memberships m
  JOIN arkism.principals p ON p.id=m.principal_id WHERE m.organization_id=org AND m.project_id=project AND m.principal_id=x AND m.active AND p.active);
END $$;

-- A space that is erased or renamed also takes back the codes an assistant has not redeemed yet: each would
-- still make a grant for the old name (0018 ends only the grants that exist).
CREATE OR REPLACE FUNCTION arkism.oauth_revoke_space(org text, project text) RETURNS integer
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE n integer := 0; gid text;
BEGIN
 IF NOT arkism.has_permission(org,project,'db:write') THEN
  RETURN 0;
 END IF;
 DELETE FROM arkism.oauth_codes WHERE workspace_id=org AND project_id=project AND used_at IS NULL;
 FOR gid IN SELECT g.id FROM arkism.oauth_grants g WHERE g.workspace_id=org AND g.project_id=project AND g.revoked_at IS NULL LOOP
  PERFORM arkism.oauth_revoke(gid,'space_removed');
  n := n+1;
 END LOOP;
 RETURN n;
END $$;

-- The end of a rename, when the rows have moved: the decision counts follow, the OAuth grants, unredeemed
-- codes and API keys that name the old space end (0018, 0019), and nobody keeps a grant for the old name. A
-- row left behind undoes the whole rename.
CREATE OR REPLACE FUNCTION arkism.close_space(org text, source text, target text) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
DECLARE k text;
BEGIN
 PERFORM arkism.space_admin(org,source), arkism.space_admin(org,target);
 DELETE FROM arkism.oauth_codes WHERE workspace_id=org AND project_id=source AND used_at IS NULL;
 FOR k IN SELECT g.id FROM arkism.oauth_grants g WHERE g.workspace_id=org AND g.project_id=source AND g.revoked_at IS NULL LOOP
  PERFORM arkism.oauth_revoke(k,'space_removed');
 END LOOP;
 FOR k IN SELECT a.id FROM arkism.api_keys a WHERE a.workspace_id=org AND a.project_id=source AND a.revoked_at IS NULL LOOP
  PERFORM arkism.api_key_end(k,'space_removed');
 END LOOP;
 UPDATE arkism.decision_daily_counts SET project_id=target WHERE workspace_id=org AND project_id=source;
 IF EXISTS (SELECT 1 FROM arkism.space_contents(org,source) x WHERE x.n>0 AND x.part<>'grant') THEN
  RAISE EXCEPTION 'rows left under the old name' USING ERRCODE='AKS03';
 END IF;
 DELETE FROM arkism.project_memberships WHERE organization_id=org AND project_id=source;
END $$;

REVOKE ALL ON FUNCTION arkism.space_admin(text,text), arkism.space_contents(text,text), arkism.space_inventory(text,text),
 arkism.space_name_free(text,text,text,boolean), arkism.open_space(text,text,text,boolean), arkism.close_space(text,text,text),
 arkism.space_strangers(text,text,text[]), arkism.space_copying(text,text,timestamptz) FROM PUBLIC;
DO $$ DECLARE role_name text; BEGIN
 FOREACH role_name IN ARRAY ARRAY['anon','authenticated','service_role','arkism_app'] LOOP
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
   EXECUTE format('GRANT EXECUTE ON FUNCTION arkism.space_inventory(text,text), arkism.space_name_free(text,text,text,boolean), arkism.open_space(text,text,text,boolean), arkism.close_space(text,text,text), arkism.space_strangers(text,text,text[]), arkism.space_copying(text,text,timestamptz) TO %I', role_name);
  END IF;
 END LOOP;
END $$;
