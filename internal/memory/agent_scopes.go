package memory

import (
	"context"
	"errors"
	"slices"
)

// Agents of one user may each work under a name of their own (the scope's agent_id), and every name keeps
// its own records. What one agent leaves for another, a session message or a handoff packet, stays under its
// author's name, so the one it is for looks under the user's other names too. The name is a label, not a
// permission: a grant covers a project and a user.

// agentScopeReader is the optional repository extension behind agentScopes.
type agentScopeReader interface {
	// AgentScopes lists the scopes of the user's agents, named or not, with active rows of the collection.
	AgentScopes(ctx context.Context, scope Scope, collection string) ([]Scope, error)
}

// agentScopes is scope, then the other scopes of the user's agents where something waits and the caller may
// do action. ctx must not be bound to one scope yet (bindRequestActor).
func (s *Service) agentScopes(ctx context.Context, token, action, collection string, scope Scope) ([]Scope, error) {
	out := []Scope{scope}
	store, ok := s.Repo.(agentScopeReader)
	if !ok {
		return out, nil
	}
	found, err := store.AgentScopes(ctx, scope, collection)
	if err != nil {
		return nil, err
	}
	for _, other := range found {
		if slices.Contains(out, other) {
			continue
		}
		if _, err := s.authorize(ctx, token, action, other, "", ""); errors.Is(err, ErrDenied) {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, other)
	}
	return out, nil
}

var _ agentScopeReader = (*Postgres)(nil)

// agentScopeMax bounds one lookup; a user runs a handful of agent names.
const agentScopeMax = 64

func (p *Postgres) AgentScopes(ctx context.Context, scope Scope, collection string) ([]Scope, error) {
	if checkScope(scope) != nil || collection == "" {
		return nil, ErrInvalid
	}
	rows, err := p.q().Query(ctx, `SELECT DISTINCT agent_id FROM memory_records
WHERE collection=$1 AND workspace_id=$2 AND project_id=$3 AND user_id=$4 AND status='active' ORDER BY agent_id LIMIT $5`,
		collection, scope.WorkspaceID, scope.ProjectID, scope.UserID, agentScopeMax)
	if err != nil {
		return nil, pgErr(err)
	}
	defer rows.Close()
	out := []Scope{}
	for rows.Next() {
		other := scope
		if err := rows.Scan(&other.AgentID); err != nil {
			return nil, ErrUnavailable
		}
		out = append(out, other)
	}
	return out, pgErr(rows.Err())
}
