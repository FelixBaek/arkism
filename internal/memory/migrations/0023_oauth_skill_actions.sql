-- The action sets of OAuth grants (0018) lacked two actions the offered tools need. Loading a skill
-- checks the records its approval rests on (evaluations, and for a learned skill its lessons and runs),
-- so load_skill was refused for every skill version approved with an evaluation. read:skill_evidence
-- lets a grant be told that those records still stand; it reads none of them. Recording a skill's use
-- also writes the agent run it belongs to, so record_skill_usage was always refused. Nothing else
-- changes in either set.
CREATE OR REPLACE FUNCTION arkism.oauth_actions(access text) RETURNS text[]
LANGUAGE sql IMMUTABLE SET search_path=pg_catalog,arkism AS $$
 SELECT CASE WHEN access IN ('read','write') THEN
  ARRAY['db:read','db:write','external:transfer','external:embedding','context:read',
   'read:memories','read:memory_at','read:memory_list','search:memories','read:sources',
   'read:skills','read:skill_versions','search:skill_versions','read:skill_evidence',
   'read:wiki_pages','read:wiki_links','read:knowledge_sources','read:knowledge_documents','retrieve:knowledge',
   'read:topic_digests','read:user_digests','read:memory_relations','read:entities','read:mental_models',
   'read:observations','read:directives','read:work_checkpoints']
  || CASE WHEN access='write' THEN
  ARRAY['read:memory_candidates','write:memory_candidates','write:sources','external:file_parser',
   'write:work_checkpoints','write:execution_traces','write:agent_runs','write:directives','write:mental_models',
   'write:maintenance_proposals','write:merge_proposals','write:knowledge_sources','write:knowledge_chunks']
  ELSE ARRAY[]::text[] END
 END
$$;

-- An approver must hold every action a connection hands out (oauth_owner). A person whose permissions are
-- listed one by one, and who could approve until now, gets the new actions of the access they could
-- approve, or the upgrade would take that away. '*' covers them already, and a row that says no stays.
DO $$ DECLARE h record; BEGIN
 FOR h IN
  SELECT DISTINCT l.principal_id, l.organization_id, l.project_id, a.action
  FROM (SELECT x.principal_id, x.organization_id, x.project_id, array_agg(x.action) AS held
   FROM arkism.principal_permissions x JOIN arkism.principals p ON p.id=x.principal_id AND p.role='human'
   WHERE x.allowed GROUP BY 1,2,3) l
  CROSS JOIN (VALUES ('read'),('write')) AS k(access)
  CROSS JOIN LATERAL unnest(arkism.oauth_actions(k.access)) AS a(action)
  WHERE a.action IN ('read:skill_evidence','write:agent_runs') AND '*'<>ALL(l.held)
   AND l.held @> array_append(array_remove(array_remove(arkism.oauth_actions(k.access),'read:skill_evidence'),'write:agent_runs'),'manage:oauth_grants')
   AND NOT EXISTS (SELECT 1 FROM arkism.principal_permissions x WHERE x.principal_id=l.principal_id
    AND x.organization_id=l.organization_id AND x.project_id=l.project_id AND x.action=a.action)
 LOOP
  INSERT INTO arkism.principal_permissions(principal_id,organization_id,project_id,action,allowed)
   VALUES(h.principal_id,h.organization_id,h.project_id,h.action,true);
 END LOOP;
END $$;

-- A grant holds its own copy of the actions, so the live ones get the two as well: only where the
-- person who approved the connection still holds the action in that space, as a new approval requires.
-- Like 0020, a row is written only when one is missing: a database whose recovery write gate is paused
-- and that holds no live grant upgrades without a write.
DO $$ DECLARE g record; BEGIN
 FOR g IN
  SELECT 'oauth:'||o.id AS principal_id, o.workspace_id, o.project_id, a.action
  FROM arkism.oauth_grants o
  CROSS JOIN LATERAL unnest(arkism.oauth_actions(o.access)) AS a(action)
  WHERE o.revoked_at IS NULL AND a.action IN ('read:skill_evidence','write:agent_runs')
   AND EXISTS (SELECT 1 FROM arkism.principals p
    JOIN arkism.organization_memberships om ON om.principal_id=p.id AND om.organization_id=o.workspace_id AND om.active
    JOIN arkism.project_memberships pm ON pm.principal_id=p.id AND pm.organization_id=o.workspace_id AND pm.project_id=o.project_id AND pm.active
    JOIN arkism.principal_permissions x ON x.principal_id=p.id AND x.organization_id=o.workspace_id AND x.project_id=o.project_id AND x.allowed
    WHERE p.id=o.granted_by AND p.active AND x.action IN (a.action,'*'))
   AND EXISTS (SELECT 1 FROM arkism.project_memberships m WHERE m.principal_id='oauth:'||o.id AND m.organization_id=o.workspace_id AND m.project_id=o.project_id)
   AND NOT EXISTS (SELECT 1 FROM arkism.principal_permissions x WHERE x.principal_id='oauth:'||o.id
    AND x.organization_id=o.workspace_id AND x.project_id=o.project_id AND x.action=a.action)
 LOOP
  INSERT INTO arkism.principal_permissions(principal_id,organization_id,project_id,action,allowed)
   VALUES(g.principal_id,g.workspace_id,g.project_id,g.action,true);
 END LOOP;
END $$;
