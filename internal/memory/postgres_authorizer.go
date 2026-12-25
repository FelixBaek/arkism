package memory

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

type PostgresAuthorizer struct{ store *Postgres }

func NewPostgresAuthorizer(store *Postgres) (*PostgresAuthorizer, error) {
	if store == nil || store.pool == nil {
		return nil, ErrInvalid
	}
	return &PostgresAuthorizer{store: store}, nil
}

// errTokenUnknown is the answer to a token no active principal has now. The database does not tell the
// runtime role which of the reasons applies.
var errTokenUnknown = reasonError{ErrDenied, "the server does not accept this access token: it expired (a token lasts at most 90 days), was replaced or revoked, or was not copied whole; use the current one, or have the server's administrator make a new one (guide/principal-tokens.md)"}

// ScopeOnly: the decision reads only the token, scope and action, never the resource id.
func (a *PostgresAuthorizer) ScopeOnly() bool { return true }

// CheckToken refuses a token no active principal holds. It grants nothing: the action is checked per scope.
func (a *PostgresAuthorizer) CheckToken(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return ErrDenied
	}
	var known bool
	if err := a.store.q().QueryRow(ContextWithPostgresToken(ctx, token), `SELECT EXISTS(SELECT 1 FROM authorize_principal('','',''))`).Scan(&known); err != nil {
		return ErrUnavailable
	}
	if !known {
		return ErrDenied
	}
	return nil
}

func (a *PostgresAuthorizer) Authorize(ctx context.Context, token string, request Authorization) (Decision, error) {
	if a == nil || a.store == nil || strings.TrimSpace(token) == "" || strings.TrimSpace(request.Action) == "" || !validScope(request.Scope) {
		return Decision{}, ErrDenied
	}
	ctx = ContextWithPostgresToken(ctx, token)
	var principal, role string
	var allowed, transferAllowed bool
	// A project grant opens the project-level scope; a user scope also needs the principal to be
	// that user, act for it (as_user:<id>) or administer the project (as_user:*). Migration 0020.
	if err := a.store.q().QueryRow(ctx, `SELECT principal_id,principal_role,allowed AND user_scope_permitted($1,$2,$5),
CASE WHEN $4 LIKE 'external:%' THEN has_permission($1,$2,'external:transfer') ELSE true END
FROM authorize_principal($1,$2,$3)`, request.Scope.WorkspaceID, request.Scope.ProjectID, request.Action, request.Context.Destination, request.Scope.UserID).Scan(&principal, &role, &allowed, &transferAllowed); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Decision{}, errTokenUnknown
		}
		return Decision{}, ErrUnavailable
	}
	if !allowed && role == "service" && fileMaintenance(request) {
		if err := a.store.q().QueryRow(ctx, `SELECT has_any_permission('storage:internal')`).Scan(&allowed); err != nil {
			return Decision{}, ErrUnavailable
		}
	}
	decisionID := ContentHash(strings.Join([]string{principal, request.Action, request.Scope.WorkspaceID, request.Scope.ProjectID}, "\x00"))
	return Decision{
		Context: request.Context, DecisionID: decisionID, Allowed: allowed,
		PrincipalID: principal, Role: role, Scope: request.Scope,
		ExternalTransfer: allowed && transferAllowed, ContentSafe: allowed && !containsSecret(request.Content),
	}, nil
}

// fileMaintenance names the two commands that work on the server's own file store. No space covers
// that store, so whoever may already use it by the row policies (storage:internal in any space, which
// '*' includes) may run them: a shipped worker needs no grant of its own for it.
func fileMaintenance(request Authorization) bool {
	return request.Scope == blobScope() && (request.Action == "maintain:blobs" || request.Action == "restore:blobs")
}

var _ Authorizer = (*PostgresAuthorizer)(nil)
