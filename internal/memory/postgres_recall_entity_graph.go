package memory

import "context"

// entityGraphNeighborsSQL is one entity_graph recall step (recall_entity_graph.go): the named
// entities the seed memories mention, the entities one relation valid now away from them in either
// direction whose evidence memory is still active (at most $7, strongest first), and the other
// memories that mention those.
const entityGraphNeighborsSQL = `WITH seed AS (SELECT unnest($5::text[]) AS id),
seed_entity AS (SELECT DISTINCT m.target_id AS id FROM relations m JOIN seed s ON m.source_id=s.id
 WHERE m.organization_id=$1 AND m.project_id=$2 AND m.user_id=$3 AND m.agent_id=$4
 AND m.source_kind IN ('memory','lesson') AND m.target_kind='named_entity' AND m.relation_kind='mentions'),
step AS (
 SELECT r.target_id AS id, r.weight, r.metadata FROM relations r JOIN seed_entity e ON r.source_id=e.id
  WHERE r.organization_id=$1 AND r.project_id=$2 AND r.user_id=$3 AND r.agent_id=$4
  AND r.source_kind='asserted_named_entity' AND r.target_kind='asserted_named_entity' AND starts_with(r.relation_kind,'asserted_') AND ` + relationActiveSQL + `
 UNION ALL
 SELECT r.source_id, r.weight, r.metadata FROM relations r JOIN seed_entity e ON r.target_id=e.id
  WHERE r.organization_id=$1 AND r.project_id=$2 AND r.user_id=$3 AND r.agent_id=$4
  AND r.source_kind='asserted_named_entity' AND r.target_kind='asserted_named_entity' AND starts_with(r.relation_kind,'asserted_') AND ` + relationActiveSQL + `),
related AS (SELECT st.id, max(st.weight) AS weight FROM step st
 WHERE st.id NOT IN (SELECT id FROM seed_entity) AND EXISTS (SELECT 1 FROM memory_records mr WHERE mr.collection='memories'
  AND mr.workspace_id=$1 AND mr.project_id=$2 AND mr.user_id=$3 AND mr.agent_id=$4 AND mr.id=st.metadata->'evidence'->>'id' AND mr.status='active')
 GROUP BY st.id ORDER BY max(st.weight) DESC, st.id LIMIT $7)
SELECT m.source_id FROM related x JOIN relations m ON m.organization_id=$1 AND m.project_id=$2 AND m.user_id=$3 AND m.agent_id=$4
 AND m.target_kind='named_entity' AND m.target_id=x.id AND m.relation_kind='mentions' AND m.source_kind IN ('memory','lesson')
WHERE m.source_id <> ALL($5::text[])
GROUP BY m.source_id ORDER BY max(x.weight) DESC, m.source_id LIMIT $6`

// EntityGraphNeighbors is one entity_graph step (entityGraphNeighborStore).
func (p *Postgres) EntityGraphNeighbors(ctx context.Context, scope Scope, seeds []string, limit int) ([]string, error) {
	if checkScope(scope) != nil || len(seeds) == 0 || len(seeds) > 50 || limit < 1 || limit > 100 {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, entityGraphNeighborsSQL, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID, seeds, limit, graphFanOut)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, pgErr(err)
		}
		out = append(out, id)
	}
	return out, pgErr(rows.Err())
}
