package memory

import (
	"context"
	"errors"
)

// User scope isolation (migration 0020). A project grant opens the project-level scope (user_id
// empty), which every member shares. A scope with a user_id opens only to that user's own
// principal, to a principal acting for that user (grant action as_user:<user_id>), to the
// project's administrators (as_user:*) and to the service, pipeline and classifier roles. The
// Postgres authorizer decides it for every request scope and forced RLS checks it again per row.
//
// allUsers is the user id that stands for every user scope of a space at once. Operations that
// read or change the whole space across its users (erase, clear, rename, the space-wide trace
// list) authorize it, so only an administrator of the project can run them; a member would
// otherwise touch only the rows RLS lets it see and leave the rest behind.
const allUsers = "*"

func allUsersScope(scope Scope) Scope {
	return Scope{WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID, UserID: allUsers}
}

// authorizeAllUsers checks that the caller may act on every user scope of the space for action.
func (s *Service) authorizeAllUsers(ctx context.Context, token, action string, scope Scope) error {
	_, err := s.authorize(ctx, token, action, allUsersScope(scope), "", "")
	if errors.Is(err, ErrDenied) { // its callers hold the action itself, so this is what they lack
		return reasonError{ErrDenied, "this covers every user's records of the space and needs the grant " + AsUserAction + allUsers + " there (memory-principal --users '*')"}
	}
	return err
}

// subScopeGate decides which sub-scopes of a space a whole-space read includes: the project level
// and the caller's own user scope always, other user scopes only for an administrator of the
// space. It asks the authorizer about all users at most once, and only when another user's scope
// turns up. Agents acting for a person are not widened here (fail closed).
type subScopeGate struct {
	s             *Service
	token, action string
	d             Decision
	space         Scope
	probed, all   bool
}

func (g *subScopeGate) reaches(ctx context.Context, sub Scope) bool {
	return sub.UserID == "" || sub.UserID == g.d.PrincipalID || g.everyone(ctx)
}

// everyone reports whether the caller administers the space, so that every user scope is included.
func (g *subScopeGate) everyone(ctx context.Context) bool {
	if !g.probed {
		g.all, g.probed = g.s.authorizeAllUsers(ctx, g.token, g.action, g.space) == nil, true
	}
	return g.all
}
