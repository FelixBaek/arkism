package memory

import (
	"context"
	"strings"
)

// privacySays is true when the text %s says one of the phrase's forms ($3) in any letter case.
const privacySays = `(SELECT bool_or(strpos(d.said,lower(form))>0) FROM (SELECT lower(%s) AS said OFFSET 0) d, unnest($3::text[]) AS form)`

// privacyRowsSQL reads the next rows of a store in the order of its scope index: the key of every row it looks at, and
// the document of the ones that may say the phrase. $1 and $2 are the space, $4 the users, $5 the ids when byID, $6 to $8
// the key to start after, $9 the limit. An encrypted space hides its words from the database, and a kept conversation is
// read in Go, so those rows always bring their document.
func privacyRowsSQL(store string, byID bool) string {
	of := func(id string) string {
		ids := ` AND $5::text[] IS NULL`
		if byID {
			ids = ` AND ` + id + `=ANY($5::text[])`
		}
		return ` AND ($4::text[] IS NULL OR user_id||''=ANY($4))` + ids + ` AND (user_id,agent_id,` + id + `)>($6,$7,$8)`
	}
	says := func(text string) string { return strings.Replace(privacySays, "%s", text, 1) }
	switch store {
	case storeEntities:
		return `SELECT user_id,agent_id,external_id,CASE WHEN ` + says(`metadata::text`) + ` THEN convert_to(metadata::text,'UTF8') END
 FROM entities WHERE organization_id=$1 AND project_id=$2 AND kind='named_entity'` + of(`external_id`) + `
 ORDER BY user_id,agent_id,external_id LIMIT $9`
	case storeRetrievalTraces: // no index follows this order, so only the matches are paged
		return `SELECT user_id,agent_id,id,convert_to(to_jsonb(query)::text,'UTF8')
 FROM retrieval_traces WHERE workspace_id=$1 AND project_id=$2` + of(`id`) + ` AND ` + says(`to_jsonb(query)::text`) + `
 ORDER BY user_id,agent_id,id LIMIT $9`
	}
	return `SELECT user_id,agent_id,id,CASE WHEN $11 OR doc ? 'space_sealed' OR ` + says(`doc::text`) + ` THEN payload END
 FROM (SELECT user_id,agent_id,id,doc,payload FROM memory_records WHERE collection=$10 AND workspace_id=$1 AND project_id=$2` + of(`id`) + `
 ORDER BY user_id,agent_id,id LIMIT $9) page ORDER BY user_id,agent_id,id`
}

func (p *Postgres) PrivacyRows(ctx context.Context, q privacyRowsQuery) ([]privacyRow, privacyKey, int, error) {
	last, seen := q.After, 0
	if !validScope(q.Space) || q.Limit < 1 {
		return nil, last, seen, ErrInvalid
	}
	args := []any{q.Space.WorkspaceID, q.Space.ProjectID, q.Phrase.quoted, q.Users, q.IDs, q.After.UserID, q.After.AgentID, q.After.ID, q.Limit}
	records := q.Store != storeEntities && q.Store != storeRetrievalTraces
	if records {
		args = append(args, q.Store, q.Store == colSessionArchives)
	}
	rows, err := p.q().Query(ctx, privacyRowsSQL(q.Store, q.IDs != nil), args...)
	if err != nil {
		return nil, last, seen, pgErr(err)
	}
	defer rows.Close()
	found := []privacyRow{}
	for ; rows.Next(); seen++ {
		var row privacyRow
		if err := rows.Scan(&row.UserID, &row.AgentID, &row.ID, &row.doc); err != nil {
			return nil, last, seen, ErrUnavailable
		}
		if last = row.privacyKey; row.doc != nil {
			found = append(found, row)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, last, seen, pgErr(err)
	}
	if records {
		rows.Close() // reading the key of an encrypted space asks the database again
		for i := range found {
			if p.openPrivacyRow(ctx, &found[i]) != nil {
				found[i].doc = nil
			}
		}
	}
	return found, last, seen, ctx.Err()
}

// openPrivacyRow decodes a record. In an encrypted space its document is the one with the opened words.
func (p *Postgres) openPrivacyRow(ctx context.Context, row *privacyRow) error {
	rec, err := pgDecode(row.doc)
	if err == nil && rec.SpaceSealed != nil {
		if rec, err = p.decode(ctx, row.doc); err == nil {
			row.doc, err = storeMarshal(rec)
		}
	}
	row.rec = rec
	return err
}

// DeleteRetrievalTrace removes one remembered search of the scope.
func (p *Postgres) DeleteRetrievalTrace(ctx context.Context, scope Scope, id string) error {
	if checkScope(scope) != nil || id == "" {
		return ErrInvalid
	}
	_, err := p.q().Exec(ctx, `DELETE FROM retrieval_traces WHERE id=$1 AND workspace_id=$2 AND project_id=$3 AND user_id=$4 AND agent_id=$5`,
		id, scope.WorkspaceID, scope.ProjectID, scope.UserID, scope.AgentID)
	return pgErr(err)
}
