package memory

import "context"

// Preserve the same SQL scope and RLS as Get. Keep the SQL key separate
// from the payload and decode in page order so one missing or malformed
// version gets the ordinary per-item withholding or failure.
func skillPageVersions(ctx context.Context, tx Tx, scope Scope, skills []Record) (map[string][]byte, error) {
	p, ok := tx.(*Postgres)
	if !ok || len(skills) < 2 {
		return nil, nil
	}
	ids := make([]string, len(skills))
	for i := range skills {
		ids[i] = skills[i].ActiveVersion
	}
	rows, err := p.q().Query(ctx, `SELECT id,payload FROM memory_records WHERE collection=$1 AND id=ANY($2::text[]) AND workspace_id=$3 AND project_id=$4 AND user_id=$5 AND agent_id=$6`, colSkillVersions, ids, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	versions := make(map[string][]byte, len(ids))
	for rows.Next() {
		var id string
		var payload []byte
		if err := rows.Scan(&id, &payload); err != nil {
			return nil, pgErr(err)
		}
		versions[id] = payload
	}
	return versions, pgErr(rows.Err())
}

func skillPageVersion(ctx context.Context, tx Tx, scope Scope, id string, versions map[string][]byte) (Record, error) {
	if versions == nil {
		return tx.Get(ctx, colSkillVersions, scope, id)
	}
	payload, ok := versions[id]
	if !ok {
		return Record{}, ErrNotFound
	}
	r, err := pgDecode(payload)
	if err != nil {
		return Record{}, err
	}
	if !sameScope(r.Scope, scope) || r.ID != id {
		return Record{}, ErrNotFound
	}
	return r, nil
}
