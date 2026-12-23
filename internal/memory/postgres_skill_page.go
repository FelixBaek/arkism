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
	return p.payloadsByID(ctx, colSkillVersions, scope, ids)
}

func (p *Postgres) payloadsByID(ctx context.Context, collection string, scope Scope, ids []string) (map[string][]byte, error) {
	rows, err := p.q().Query(ctx, `SELECT id,payload FROM memory_records WHERE collection=$1 AND id=ANY($2::text[]) AND workspace_id=$3 AND project_id=$4 AND user_id=$5 AND agent_id=$6`, collection, ids, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := make(map[string][]byte, len(ids))
	for rows.Next() {
		var id string
		var payload []byte
		if err := rows.Scan(&id, &payload); err != nil {
			return nil, pgErr(err)
		}
		out[id] = payload
	}
	return out, pgErr(rows.Err())
}

// readAhead answers Get and SourceMetadata of one transaction from payloads it already read. A record that
// is not in it is read as usual, so it only saves round trips: row security checks each one anew (1.2 ms).
type readAhead struct {
	scope    Scope
	payloads map[string]map[string][]byte
}

func (a *readAhead) payload(collection string, scope Scope, id string) ([]byte, bool) {
	if a == nil || a.scope != scope {
		return nil, false
	}
	b, ok := a.payloads[collection][id]
	return b, ok
}

func (a *readAhead) all(collection string, scope Scope, ids []string) ([][]byte, bool) {
	out := make([][]byte, 0, len(ids))
	for _, id := range ids {
		b, ok := a.payload(collection, scope, id)
		if !ok {
			return nil, false
		}
		out = append(out, b)
	}
	return out, true
}

// readSkillsAhead reads the skills of one group and the sources they cite together: checking a skill reads
// both, and a list of 100 skills made 600 single reads. The returned func ends the read-ahead.
func readSkillsAhead(ctx context.Context, tx Tx, scope Scope, skills []Record) (func(), error) {
	p, ok := tx.(*Postgres)
	if !ok || p.tx == nil || len(skills) < 2 {
		return func() {}, nil
	}
	var skillIDs, sourceIDs []string
	for _, skill := range skills {
		skillIDs = append(skillIDs, skill.ID)
		for _, source := range skill.Sources {
			sourceIDs = append(sourceIDs, source.SourceID)
		}
	}
	ahead := &readAhead{scope: scope, payloads: map[string]map[string][]byte{}}
	for collection, ids := range map[string][]string{colSkills: skillIDs, "sources": sourceIDs} {
		if len(ids) == 0 {
			continue
		}
		payloads, err := p.payloadsByID(ctx, collection, scope, ids)
		if err != nil {
			return func() {}, err
		}
		ahead.payloads[collection] = payloads
	}
	p.page = ahead
	return func() { p.page = nil }, nil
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
