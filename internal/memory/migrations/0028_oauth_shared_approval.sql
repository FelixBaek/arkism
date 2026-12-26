-- Whether another person on this server could also answer a connection request (oauth_requests.go). A
-- request that names no space belongs to nobody yet, so where several people may allow one, each has to
-- type the number their own page shows. The answer is yes or no only: the runtime role cannot read who
-- else holds access. Without a valid token of a person the answer is true, the stricter one.
CREATE OR REPLACE FUNCTION arkism.oauth_shared_approval() RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog,arkism AS $$
 SELECT NOT EXISTS (SELECT 1 FROM arkism.current_principal() c WHERE c.role='human') OR EXISTS (
  SELECT 1 FROM arkism.principals p
  JOIN arkism.principal_token_history t ON t.token_sha256=p.token_sha256 AND t.principal_id=p.id AND t.expires_at>statement_timestamp()
  JOIN arkism.organization_memberships o ON o.principal_id=p.id AND o.active
  JOIN arkism.project_memberships m ON m.principal_id=p.id AND m.organization_id=o.organization_id AND m.active
  JOIN arkism.principal_permissions x ON x.principal_id=p.id AND x.organization_id=m.organization_id AND x.project_id=m.project_id AND x.allowed
  WHERE p.active AND p.role='human' AND x.action IN ('manage:oauth_grants','*')
   AND p.id NOT IN (SELECT c.id FROM arkism.current_principal() c))
$$;
REVOKE ALL ON FUNCTION arkism.oauth_shared_approval() FROM PUBLIC;
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='arkism_app') THEN
  GRANT EXECUTE ON FUNCTION arkism.oauth_shared_approval() TO arkism_app;
 END IF;
END $$;
