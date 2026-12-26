package memory

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// SpaceCounts counts the records of every level the caller reaches, per collection, for up to
// limit projects of one workspace after the given project id. RLS keeps it to the caller's
// permitted projects and user scopes; the service authorizes each space again.
func (p *Postgres) SpaceCounts(ctx context.Context, workspace, after string, collections []string, limit int) ([]SpaceCount, error) {
	if !scopeName(workspace) || limit < 1 || limit > spaceListMax+1 {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, `WITH p AS (SELECT DISTINCT project_id FROM memory_records WHERE workspace_id=$1 AND project_id>$2 AND collection=ANY($3) ORDER BY project_id LIMIT $4)
SELECT m.project_id, m.collection, count(*), min((m.doc->'created_at'->>'$date')::timestamptz), max(m.updated_at) FROM memory_records m JOIN p USING (project_id) WHERE m.workspace_id=$1 AND m.collection=ANY($3) GROUP BY 1,2 ORDER BY 1,2`, workspace, after, collections, limit)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []SpaceCount{}
	for rows.Next() {
		var c SpaceCount
		var first, last *time.Time
		if err := rows.Scan(&c.ProjectID, &c.Collection, &c.Count, &first, &last); err != nil {
			return nil, ErrUnavailable
		}
		if first != nil {
			c.First = *first
		}
		if last != nil {
			c.Last = *last
		}
		out = append(out, c)
	}
	return out, pgErr(rows.Err())
}

// SpaceAliasOwners returns the space configs of one workspace that carry the alias (at most two).
func (p *Postgres) SpaceAliasOwners(ctx context.Context, workspace, alias string) ([]Record, error) {
	if !scopeName(workspace) || !spaceAliasPattern.MatchString(alias) {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, `SELECT payload FROM memory_records WHERE collection=$1 AND workspace_id=$2 AND user_id='' AND agent_id='' AND (id=$3 OR id LIKE ($3 || '-%')) AND doc->'space_config'->'aliases' ? $4 ORDER BY project_id LIMIT 2`, colSpaceConfigs, workspace, spaceConfigID, alias)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, ErrUnavailable
		}
		rec, err := pgDecode(payload)
		if err != nil || rec.Scope.WorkspaceID != workspace {
			return nil, ErrUnavailable
		}
		out = append(out, rec)
	}
	return out, pgErr(rows.Err())
}

// SpaceStrangers returns those of the user names that have no access to the space, for an administrator of it.
func (p *Postgres) SpaceStrangers(ctx context.Context, space Scope, names []string) ([]string, error) {
	rows, err := p.q().Query(ctx, `SELECT x FROM arkism.space_strangers($1,$2,$3) x ORDER BY 1`, space.WorkspaceID, space.ProjectID, names)
	if err != nil {
		return nil, spaceGrantErr(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, ErrUnavailable
		}
		out = append(out, name)
	}
	return out, spaceGrantErr(rows.Err())
}

// PersonLevels lists the shared level of a project and the levels of the scope's user, as far as they hold a row of the
// collection in one of the statuses (nil: any), ordered, at most limit.
func (p *Postgres) PersonLevels(ctx context.Context, scope Scope, collection string, statuses []string, limit int) ([]Scope, error) {
	if !validScope(scope) || collection == "" || limit < 1 {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, `SELECT DISTINCT user_id, agent_id FROM memory_records WHERE collection=$1 AND workspace_id=$2 AND project_id=$3 AND user_id IN ('',$4) AND ($5::text[] IS NULL OR status=ANY($5)) ORDER BY 1,2 LIMIT $6`,
		collection, scope.WorkspaceID, scope.ProjectID, scope.UserID, statuses, limit)
	if err != nil {
		return nil, pgErr(err)
	}
	return scanLevels(rows, scope)
}

func scanLevels(rows pgx.Rows, space Scope) ([]Scope, error) {
	defer rows.Close()
	out := []Scope{}
	for rows.Next() {
		level := Scope{WorkspaceID: space.WorkspaceID, ProjectID: space.ProjectID}
		if err := rows.Scan(&level.UserID, &level.AgentID); err != nil {
			return nil, ErrUnavailable
		}
		out = append(out, level)
	}
	return out, pgErr(rows.Err())
}

// SpaceSubScopes lists the scopes of one space holding rows of the collections (nil: any), ordered, at most limit.
// Named entities have a table of their own; the name "entities" asks for the scopes that hold one.
func (p *Postgres) SpaceSubScopes(ctx context.Context, space Scope, collections []string, limit int) ([]Scope, error) {
	if !scopeName(space.WorkspaceID) || !scopeName(space.ProjectID) || limit < 1 || limit > spaceSubScopeMax+1 {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, `SELECT user_id, agent_id FROM memory_records WHERE workspace_id=$1 AND project_id=$2 AND ($3::text[] IS NULL OR collection=ANY($3))
UNION SELECT user_id, agent_id FROM entities WHERE organization_id=$1 AND project_id=$2 AND kind='named_entity' AND 'entities'=ANY($3)
ORDER BY 1,2 LIMIT $4`, space.WorkspaceID, space.ProjectID, collections, limit)
	if err != nil {
		return nil, pgErr(err)
	}
	return scanLevels(rows, space)
}
