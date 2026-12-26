package memory

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// privacySays is true when the text %s says one of the phrase's forms ($3) in any letter case.
const privacySays = `(SELECT bool_or(strpos(d.said,lower(form))>0) FROM (SELECT lower(%s) AS said OFFSET 0) d, unnest($3::text[]) AS form)`

// privacyRowsSQL reads the next rows of a store in the order of its scope index: the key of every row it looks at, and
// the document of the ones that may say the phrase. $1 and $2 are the space, $4 the one user when byUser (the index then
// leads to that user's rows alone), $5 the ids when byID, $6 to $8 the key to start after, $9 the limit. An encrypted space hides its words from the database, and a kept conversation is
// read in Go, so those rows always bring their document.
func privacyRowsSQL(store string, byUser, byID bool) string {
	of := func(id string) string {
		ids := ` AND $5::text[] IS NULL`
		if byID {
			ids = ` AND ` + id + `=ANY($5::text[])`
		}
		users := ` AND $4::text IS NULL`
		if byUser {
			users = ` AND user_id=$4::text`
		}
		return users + ids + ` AND (user_id,agent_id,` + id + `)>($6,$7,$8)`
	}
	says := func(text string) string { return strings.Replace(privacySays, "%s", text, 1) }
	switch store {
	case storeEntities:
		return `SELECT user_id,agent_id,external_id,CASE WHEN ` + says(`metadata::text`) + ` THEN convert_to(metadata::text,'UTF8') END
 FROM entities WHERE organization_id=$1 AND project_id=$2 AND kind='named_entity'` + of(`external_id`) + `
 ORDER BY user_id,agent_id,external_id LIMIT $9`
	case storeRelations:
		id := `concat_ws('/',source_kind,source_id,relation_kind,target_kind,target_id)`
		said := `jsonb_build_object('text',concat_ws(' ',source_id,replace(substr(relation_kind,10),'_',' '),target_id))::text`
		return `SELECT user_id,agent_id,` + id + `,CASE WHEN ` + says(said) + ` THEN convert_to(` + said + `,'UTF8') END
 FROM relations WHERE organization_id=$1 AND project_id=$2 AND relation_kind LIKE 'asserted\_%'` + of(id) + `
 ORDER BY user_id,agent_id,3 LIMIT $9`
	case storeRetrievalTraces: // no index follows this order, so only the matches are paged
		return `SELECT user_id,agent_id,id,convert_to(to_jsonb(query)::text,'UTF8')
 FROM retrieval_traces WHERE workspace_id=$1 AND project_id=$2` + of(`id`) + ` AND ` + says(`to_jsonb(query)::text`) + `
 ORDER BY user_id,agent_id,id LIMIT $9`
	}
	return `SELECT user_id,agent_id,id,CASE WHEN $11 OR doc ? 'space_sealed' OR ` + says(`doc::text`) + ` THEN payload END
 FROM (SELECT user_id,agent_id,id,doc,payload FROM memory_records WHERE collection=$10 AND workspace_id=$1 AND project_id=$2` + of(`id`) + `
 ORDER BY user_id,agent_id,id LIMIT $9) page ORDER BY user_id,agent_id,id`
}

func (p *Postgres) PrivacyRows(ctx context.Context, q privacyRowsQuery) (found []privacyRow, last privacyKey, seen int, err error) {
	if !validScope(q.Space) || q.Limit < 1 {
		return nil, q.After, 0, ErrInvalid
	}
	if q.Within <= 0 {
		return p.privacyLevels(ctx, q)
	}
	err = p.ReadTransaction(ctx, func(ctx context.Context, tx Tx) error {
		pp, ok := tx.(*Postgres)
		if !ok {
			return ErrUnavailable
		}
		if _, err := pp.q().Exec(ctx, `SELECT set_config('statement_timeout',$1,true)`, strconv.FormatInt(q.Within.Milliseconds(), 10)); err != nil {
			return pgErr(err)
		}
		found, last, seen, err = pp.privacyLevels(ctx, q)
		return err
	})
	return found, last, seen, err
}

// privacyLevels reads the levels of the users one after another: a walk over everybody's rows would read all of theirs
// to find the few it may name.
func (p *Postgres) privacyLevels(ctx context.Context, q privacyRowsQuery) (found []privacyRow, last privacyKey, seen int, err error) {
	if q.Users == nil {
		return p.privacyRows(ctx, q, nil)
	}
	found, last = []privacyRow{}, q.After
	users := slices.Compact(slices.Sorted(slices.Values(q.Users)))
	for _, user := range users {
		if user < q.After.UserID || seen == q.Limit {
			continue
		}
		one := q
		one.Limit = q.Limit - seen
		if user != q.After.UserID {
			one.After = privacyKey{UserID: user}
		}
		rows, at, n, err := p.privacyRows(ctx, one, &user)
		if err != nil {
			return nil, q.After, 0, err
		}
		if found = append(found, rows...); n > 0 {
			last, seen = at, seen+n
		}
	}
	return found, last, seen, nil
}

func (p *Postgres) privacyRows(ctx context.Context, q privacyRowsQuery, user *string) ([]privacyRow, privacyKey, int, error) {
	last, seen := q.After, 0
	args := []any{q.Space.WorkspaceID, q.Space.ProjectID, q.Phrase.stored, user, q.IDs, q.After.UserID, q.After.AgentID, q.After.ID, q.Limit}
	records := !slices.Contains([]string{storeEntities, storeRelations, storeRetrievalTraces}, q.Store)
	if records {
		args = append(args, q.Store, q.Store == colSessionArchives)
	}
	rows, err := p.q().Query(ctx, privacyRowsSQL(q.Store, user != nil, q.IDs != nil), args...)
	if err != nil {
		return nil, last, seen, privacyRowsErr(err)
	}
	defer rows.Close()
	found := []privacyRow{}
	for ; rows.Next(); seen++ {
		var row privacyRow
		if err := rows.Scan(&row.UserID, &row.AgentID, &row.ID, &row.doc); err != nil {
			return nil, last, seen, privacyRowsErr(err)
		}
		if last = row.privacyKey; row.doc != nil {
			found = append(found, row)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, last, seen, privacyRowsErr(err)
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

func privacyRowsErr(err error) error {
	var e *pgconn.PgError
	if errors.As(err, &e) && e.Code == "57014" { // query_canceled: the statement timeout
		return errPrivacySlow
	}
	return pgErr(err)
}

func (p *Postgres) PrivacyErasureOf(ctx context.Context, level Scope, ref Ref) (string, error) {
	part, err := json.Marshal(map[string]any{"privacy_deletion": map[string]any{"impact": map[string]any{"records": []map[string]string{{"collection": ref.Collection, "id": ref.ID}}}}})
	if checkScope(level) != nil || err != nil {
		return "", ErrInvalid
	}
	var held, going bool
	err = p.q().QueryRow(ctx, `SELECT COALESCE(bool_or(state='held' OR hold='held'),false),COALESCE(bool_or(status<>$7 AND state NOT IN ('failed','cancelled','completed')),false)
 FROM (SELECT status,COALESCE(doc->'privacy_deletion'->>'state','') AS state,COALESCE(doc->'privacy_deletion'->>'legal_hold_status','') AS hold FROM memory_records
 WHERE collection='jobs' AND workspace_id=$1 AND project_id=$2 AND user_id=$3 AND agent_id=$4 AND kind=$5 AND doc @> $6::jsonb) erasure`,
		level.WorkspaceID, level.ProjectID, level.UserID, level.AgentID, privacyDeletionKind, string(part), JobStatusFailed).Scan(&held, &going)
	switch {
	case err != nil:
		return "", pgErr(err)
	case held:
		return privacyHeld, nil
	case going:
		return privacyPurgingDerived, nil
	}
	return privacyFailed, nil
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
