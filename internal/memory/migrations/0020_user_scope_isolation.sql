-- User scope isolation. A project grant used to open every user scope of the project: one member
-- could read, search and expand another member's user-scope memories. Now a principal reaches a
-- scope with a non-empty user_id only when
--   * the user_id is its own principal id,
--   * it holds the grant action 'as_user:<user_id>' in that project (an agent acting for a person),
--   * it holds 'as_user:*' in that project (the project's owner or administrator), or
--   * its role is service, pipeline or classifier (the worker, pipelines and the reviewer, which
--     process every scope of the projects they are granted), or
--   * it is a delegated credential (arkism.delegated_user_scopes): a live OAuth grant principal
--     (oauth:<grant>, migration 0018) acts for the person who approved it, and a live API key
--     principal (app:<key>, migration 0019) acts for the key's user while the person who created
--     the key may still act for that user.
-- Project-level scopes (user_id '') stay shared by every member, as before. The '*' action does
-- not imply 'as_user:*': a full grant still stops at other people's user scopes.
-- The service checks this in authorize_principal's caller (postgres_authorizer.go) and forced RLS
-- checks it again on every table that carries a user_id, through one restrictive policy each.

-- The user scopes a delegated credential reaches: (organization, project, user) per live grant or key.
-- An API key bound to a user works for that user only while its creator is that user, acts for that
-- user or administers the project, so a key cannot carry a person into a scope they cannot reach.
CREATE OR REPLACE FUNCTION arkism.delegated_user_scopes(principal text) RETURNS TABLE(org text, project text, subject text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
 SELECT g.workspace_id, g.project_id, g.granted_by
 FROM arkism.oauth_grants g
 WHERE principal='oauth:'||g.id AND g.revoked_at IS NULL AND g.granted_by<>'*'
 UNION
 SELECT k.workspace_id, k.project_id, k.user_id
 FROM arkism.api_keys k
 WHERE principal='app:'||k.id AND k.revoked_at IS NULL AND k.user_id IS NOT NULL AND k.user_id<>'*'
  AND (k.created_by=k.user_id OR EXISTS (SELECT 1 FROM arkism.principal_permissions x
   WHERE x.principal_id=k.created_by AND x.organization_id=k.workspace_id AND x.project_id=k.project_id AND x.allowed
    AND x.action IN ('as_user:'||k.user_id,'as_user:*')))
$$;

CREATE OR REPLACE FUNCTION arkism.user_scope_permitted(org text, project text, subject text) RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
 SELECT subject='' OR EXISTS (
  SELECT 1 FROM arkism.current_principal() p
  JOIN arkism.organization_memberships o ON o.principal_id=p.id AND o.organization_id=org AND o.active
  JOIN arkism.project_memberships m ON m.principal_id=p.id AND m.organization_id=org AND m.project_id=project AND m.active
  WHERE (p.id=subject AND subject<>'*')
   OR p.role IN ('service','pipeline','classifier')
   OR EXISTS (SELECT 1 FROM arkism.principal_permissions x
    WHERE x.principal_id=p.id AND x.organization_id=org AND x.project_id=project AND x.allowed
      AND x.action IN ('as_user:'||subject,'as_user:*'))
   OR (subject<>'*' AND (org,project,subject) IN (SELECT d.org,d.project,d.subject FROM arkism.delegated_user_scopes(p.id) d))
 )
$$;

-- The (organization, project, user) triples the current principal reaches; user '*' means every
-- user of that project. Used by the restrictive policies below, once per statement.
CREATE OR REPLACE FUNCTION arkism.permitted_user_scopes() RETURNS TABLE(org text, project text, subject text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
 SELECT m.organization_id, m.project_id,
  CASE WHEN p.role IN ('service','pipeline','classifier') THEN '*' ELSE p.id END
 FROM arkism.current_principal() p
 JOIN arkism.organization_memberships o ON o.principal_id=p.id AND o.active
 JOIN arkism.project_memberships m ON m.principal_id=p.id AND m.organization_id=o.organization_id AND m.active
 WHERE p.role IN ('service','pipeline','classifier') OR p.id<>'*'
 UNION
 SELECT x.organization_id, x.project_id, substr(x.action, 9)
 FROM arkism.current_principal() p
 JOIN arkism.organization_memberships o ON o.principal_id=p.id AND o.active
 JOIN arkism.project_memberships m ON m.principal_id=p.id AND m.organization_id=o.organization_id AND m.active
 JOIN arkism.principal_permissions x ON x.principal_id=p.id AND x.organization_id=m.organization_id AND x.project_id=m.project_id AND x.allowed
 WHERE starts_with(x.action,'as_user:') AND length(x.action) > 8
 UNION
 SELECT d.org, d.project, d.subject
 FROM arkism.current_principal() p
 CROSS JOIN LATERAL arkism.delegated_user_scopes(p.id) d
 JOIN arkism.organization_memberships o ON o.principal_id=p.id AND o.organization_id=d.org AND o.active
 JOIN arkism.project_memberships m ON m.principal_id=p.id AND m.organization_id=d.org AND m.project_id=d.project AND m.active
$$;

REVOKE ALL ON FUNCTION arkism.user_scope_permitted(text,text,text), arkism.permitted_user_scopes(), arkism.delegated_user_scopes(text) FROM PUBLIC;
DO $$ DECLARE role_name text; BEGIN
 FOREACH role_name IN ARRAY ARRAY['anon','authenticated','service_role','arkism_app'] LOOP
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname=role_name) THEN
   EXECUTE format('GRANT EXECUTE ON FUNCTION arkism.user_scope_permitted(text,text,text), arkism.permitted_user_scopes() TO %I', role_name);
  END IF;
 END LOOP;
END $$;

-- One restrictive policy per table: it is ANDed with the existing project policies, so a row is
-- reachable only when both the project grant and the user scope allow it. arkism_init (migrations,
-- provisioning and the SECURITY DEFINER triggers it owns) keeps its full access.
DO $$ DECLARE t text; col text; BEGIN
 FOR t, col IN VALUES ('memory_records','workspace_id'), ('execution_traces','organization_id'),
   ('source_events','organization_id'), ('entities','organization_id'), ('relations','organization_id'),
   ('retrieval_traces','workspace_id'), ('sync_tombstones','workspace_id') LOOP
  EXECUTE format($p$CREATE POLICY arkism_user_scope ON arkism.%I AS RESTRICTIVE FOR ALL TO PUBLIC
   USING (current_user='arkism_init' OR user_id='' OR
    (%2$I,project_id,user_id) IN (SELECT org,project,subject FROM arkism.permitted_user_scopes()) OR
    (%2$I,project_id) IN (SELECT org,project FROM arkism.permitted_user_scopes() WHERE subject='*'))
   WITH CHECK (current_user='arkism_init' OR user_id='' OR
    (%2$I,project_id,user_id) IN (SELECT org,project,subject FROM arkism.permitted_user_scopes()) OR
    (%2$I,project_id) IN (SELECT org,project FROM arkism.permitted_user_scopes() WHERE subject='*'))$p$, t, col);
 END LOOP;
END $$;

-- Keep existing single-person installs working. In a project with exactly one human member (the
-- desktop app and the Docker setup), that person administers every user scope and each agent of
-- the project acts for that person. The documented owner principal 'management:owner' administers
-- every project it belongs to. Projects shared by several people get no such grant: their agents
-- need an explicit 'as_user:<user>' grant (memory-principal --users).
-- The grants are written only when there is something to write, so a database whose recovery
-- write gate is paused and that holds no such principal upgrades without a write; one that needs
-- the grants fails the upgrade until writes are resumed.
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM (
  SELECT m.principal_id, m.organization_id, m.project_id, 'as_user:*' AS action
  FROM arkism.project_memberships m JOIN arkism.principals p ON p.id=m.principal_id
  WHERE p.role='human' AND (p.id='management:owner' OR
   (SELECT count(*) FROM arkism.project_memberships h JOIN arkism.principals hp ON hp.id=h.principal_id
    WHERE h.organization_id=m.organization_id AND h.project_id=m.project_id AND hp.role='human')=1)
  UNION
  SELECT a.principal_id, a.organization_id, a.project_id, 'as_user:'||h.principal_id
  FROM arkism.project_memberships a JOIN arkism.principals ap ON ap.id=a.principal_id AND ap.role='agent'
  JOIN arkism.project_memberships h ON h.organization_id=a.organization_id AND h.project_id=a.project_id
  JOIN arkism.principals hp ON hp.id=h.principal_id AND hp.role='human'
  WHERE (SELECT count(*) FROM arkism.project_memberships c JOIN arkism.principals cp ON cp.id=c.principal_id
    WHERE c.organization_id=a.organization_id AND c.project_id=a.project_id AND cp.role='human')=1
 ) b WHERE NOT EXISTS (SELECT 1 FROM arkism.principal_permissions x
   WHERE (x.principal_id,x.organization_id,x.project_id,x.action)=(b.principal_id,b.organization_id,b.project_id,b.action))) THEN
  INSERT INTO arkism.principal_permissions(principal_id,organization_id,project_id,action,allowed)
  SELECT b.principal_id, b.organization_id, b.project_id, b.action, true FROM (
  SELECT m.principal_id, m.organization_id, m.project_id, 'as_user:*' AS action
  FROM arkism.project_memberships m JOIN arkism.principals p ON p.id=m.principal_id
  WHERE p.role='human' AND (p.id='management:owner' OR
   (SELECT count(*) FROM arkism.project_memberships h JOIN arkism.principals hp ON hp.id=h.principal_id
    WHERE h.organization_id=m.organization_id AND h.project_id=m.project_id AND hp.role='human')=1)
  UNION
  SELECT a.principal_id, a.organization_id, a.project_id, 'as_user:'||h.principal_id
  FROM arkism.project_memberships a JOIN arkism.principals ap ON ap.id=a.principal_id AND ap.role='agent'
  JOIN arkism.project_memberships h ON h.organization_id=a.organization_id AND h.project_id=a.project_id
  JOIN arkism.principals hp ON hp.id=h.principal_id AND hp.role='human'
  WHERE (SELECT count(*) FROM arkism.project_memberships c JOIN arkism.principals cp ON cp.id=c.principal_id
    WHERE c.organization_id=a.organization_id AND c.project_id=a.project_id AND cp.role='human')=1
  ) b ON CONFLICT DO NOTHING;
 END IF;
END $$;
