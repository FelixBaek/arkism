package memory

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// OAuth storage (migration 0018). Every call goes through a SECURITY DEFINER
// function that checks its own caller; the application role has no grant on
// the OAuth tables themselves.

// OAuthClient is a registered client. Its id is public; it has no secret.
type OAuthClient struct {
	ID           string
	Name         string
	RedirectURIs []string
}

// OAuthCode is what the owner approved on the consent page.
type OAuthCode struct {
	CodeSHA256    [32]byte
	ClientID      string
	RedirectURI   string
	CodeChallenge string
	Resource      string
	Scope         Scope // workspace and project only
	Access        string
	TTL           time.Duration
}

// OAuthRedemption trades a code for the grant's first tokens.
type OAuthRedemption struct {
	CodeSHA256    [32]byte
	ClientID      string
	RedirectURI   string
	CodeChallenge string // S256 of the verifier the client sent
	Resource      string
	GrantID       string
	AccessSHA256  [32]byte
	AccessTTL     time.Duration
	RefreshSHA256 [32]byte
	RefreshTTL    time.Duration
}

// OAuthRefresh rotates a refresh token and the grant's access token.
type OAuthRefresh struct {
	OldSHA256     [32]byte
	ClientID      string
	Resource      string // empty when the client did not send one
	AccessSHA256  [32]byte
	AccessTTL     time.Duration
	RefreshSHA256 [32]byte
	RefreshTTL    time.Duration
}

// OAuthGrant is one approval: a dedicated principal in one space.
type OAuthGrant struct {
	ID              string     `json:"id"`
	ClientID        string     `json:"client_id"`
	ClientName      string     `json:"client_name"`
	WorkspaceID     string     `json:"workspace_id"`
	ProjectID       string     `json:"project_id"`
	Access          string     `json:"access"`
	Resource        string     `json:"resource"`
	GrantedBy       string     `json:"granted_by,omitempty"`
	CreatedAt       *time.Time `json:"created_at,omitempty"`
	RefreshedAt     *time.Time `json:"refreshed_at,omitempty"`
	AccessExpiresAt time.Time  `json:"access_expires_at"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
	RevokeReason    string     `json:"revoke_reason,omitempty"`
}

// errOAuthReused marks a refresh token presented twice; its grant is revoked.
var errOAuthReused = errors.New("oauth refresh token reused")

// errOAuthClientLimit is the registration cap.
var errOAuthClientLimit = errors.New("oauth client limit")

// OAuthStore is the repository extension the OAuth server needs.
type OAuthStore interface {
	RegisterOAuthClient(ctx context.Context, c OAuthClient, maxClients int) error
	OAuthClientByID(ctx context.Context, id string) (OAuthClient, error)
	IssueOAuthCode(ctx context.Context, c OAuthCode) (string, error)
	OAuthSharedApproval(ctx context.Context) (bool, error)
	RedeemOAuthCode(ctx context.Context, r OAuthRedemption) (OAuthGrant, error)
	RefreshOAuthToken(ctx context.Context, r OAuthRefresh) (OAuthGrant, error)
	RevokeOAuthToken(ctx context.Context, digest [32]byte, clientID string) (OAuthGrant, bool, error)
	OAuthTokenSession(ctx context.Context) (OAuthGrant, error)
	ListOAuthGrants(ctx context.Context, scope Scope) ([]OAuthGrant, error)
	RevokeOAuthGrant(ctx context.Context, scope Scope, id string) (bool, error)
}

// oauthPgErr maps the functions' own SQLSTATEs; anything else is pgErr.
func oauthPgErr(err error) error {
	var e *pgconn.PgError
	if errors.As(err, &e) {
		switch e.Code {
		case "AKO01", "AKO02":
			return ErrDenied
		case "AKO03":
			return errOAuthClientLimit
		case "AKO04":
			return ErrNotFound
		}
	}
	return pgErr(err)
}

func seconds(d time.Duration) int { return int(d / time.Second) }

func (p *Postgres) RegisterOAuthClient(ctx context.Context, c OAuthClient, maxClients int) error {
	_, err := p.q().Exec(ctx, `SELECT arkism.oauth_register_client($1,$2,$3,$4)`, c.ID, c.Name, c.RedirectURIs, maxClients)
	return oauthPgErr(err)
}

func (p *Postgres) OAuthClientByID(ctx context.Context, id string) (OAuthClient, error) {
	out := OAuthClient{ID: id}
	err := p.q().QueryRow(ctx, `SELECT client_name,redirect_uris FROM arkism.oauth_client($1)`, id).Scan(&out.Name, &out.RedirectURIs)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	return out, oauthPgErr(err)
}

// IssueOAuthCode runs under the owner's token (bound to ctx) and returns the owner principal.
func (p *Postgres) IssueOAuthCode(ctx context.Context, c OAuthCode) (string, error) {
	var owner string
	err := p.q().QueryRow(ctx, `SELECT arkism.oauth_issue_code($1,$2,$3,$4,$5,$6,$7,$8,$9)`, c.CodeSHA256[:], c.ClientID, c.RedirectURI,
		c.CodeChallenge, c.Resource, c.Scope.WorkspaceID, c.Scope.ProjectID, c.Access, seconds(c.TTL)).Scan(&owner)
	return owner, oauthPgErr(err)
}

// OAuthSharedApproval runs under a person's token: may anybody else on this server allow a connection?
func (p *Postgres) OAuthSharedApproval(ctx context.Context) (bool, error) {
	shared := true
	err := p.q().QueryRow(ctx, `SELECT arkism.oauth_shared_approval()`).Scan(&shared)
	return shared, oauthPgErr(err)
}

func scanOAuthGrant(row pgx.Row, extra ...any) (OAuthGrant, error) {
	var g OAuthGrant
	err := row.Scan(append([]any{&g.ID, &g.WorkspaceID, &g.ProjectID, &g.Access, &g.AccessExpiresAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, ErrDenied
	}
	return g, oauthPgErr(err)
}

func (p *Postgres) RedeemOAuthCode(ctx context.Context, r OAuthRedemption) (OAuthGrant, error) {
	return scanOAuthGrant(p.q().QueryRow(ctx, `SELECT grant_id,workspace_id,project_id,access,access_expires_at
FROM arkism.oauth_redeem_code($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, r.CodeSHA256[:], r.ClientID, r.RedirectURI, r.CodeChallenge, r.Resource,
		r.GrantID, r.AccessSHA256[:], seconds(r.AccessTTL), r.RefreshSHA256[:], seconds(r.RefreshTTL)))
}

func (p *Postgres) RefreshOAuthToken(ctx context.Context, r OAuthRefresh) (OAuthGrant, error) {
	var reused bool
	g, err := scanOAuthGrant(p.q().QueryRow(ctx, `SELECT grant_id,workspace_id,project_id,access,access_expires_at,reused
FROM arkism.oauth_refresh($1,$2,$3,$4,$5,$6,$7)`, r.OldSHA256[:], r.ClientID, r.Resource, r.AccessSHA256[:], seconds(r.AccessTTL),
		r.RefreshSHA256[:], seconds(r.RefreshTTL)), &reused)
	if err == nil && reused {
		return g, errOAuthReused
	}
	return g, err
}

// RevokeOAuthToken reports whether a live grant of this client held the token.
func (p *Postgres) RevokeOAuthToken(ctx context.Context, digest [32]byte, clientID string) (OAuthGrant, bool, error) {
	var g OAuthGrant
	err := p.q().QueryRow(ctx, `SELECT grant_id,workspace_id,project_id FROM arkism.oauth_revoke_token($1,$2)`, digest[:], clientID).Scan(&g.ID, &g.WorkspaceID, &g.ProjectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, false, nil
	}
	return g, err == nil, oauthPgErr(err)
}

// OAuthTokenSession reads the grant of the token bound to ctx.
func (p *Postgres) OAuthTokenSession(ctx context.Context) (OAuthGrant, error) {
	var g OAuthGrant
	err := p.q().QueryRow(ctx, `SELECT grant_id,client_id,client_name,workspace_id,project_id,access,resource,expires_at FROM arkism.oauth_token_session()`).
		Scan(&g.ID, &g.ClientID, &g.ClientName, &g.WorkspaceID, &g.ProjectID, &g.Access, &g.Resource, &g.AccessExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, ErrDenied
	}
	return g, oauthPgErr(err)
}

func (p *Postgres) ListOAuthGrants(ctx context.Context, scope Scope) ([]OAuthGrant, error) {
	rows, err := p.q().Query(ctx, `SELECT grant_id,client_id,client_name,access,resource,granted_by,created_at,refreshed_at,access_expires_at,revoked_at,revoke_reason
FROM arkism.oauth_list_grants($1,$2)`, scope.WorkspaceID, scope.ProjectID)
	if err != nil {
		return nil, oauthPgErr(err)
	}
	defer rows.Close()
	out := []OAuthGrant{}
	for rows.Next() {
		g := OAuthGrant{WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID}
		var reason *string
		if err := rows.Scan(&g.ID, &g.ClientID, &g.ClientName, &g.Access, &g.Resource, &g.GrantedBy, &g.CreatedAt, &g.RefreshedAt, &g.AccessExpiresAt, &g.RevokedAt, &reason); err != nil {
			return nil, oauthPgErr(err)
		}
		if reason != nil {
			g.RevokeReason = *reason
		}
		out = append(out, g)
	}
	return out, oauthPgErr(rows.Err())
}

func (p *Postgres) RevokeOAuthGrant(ctx context.Context, scope Scope, id string) (bool, error) {
	var changed bool
	err := p.q().QueryRow(ctx, `SELECT arkism.oauth_owner_revoke($1,$2,$3)`, scope.WorkspaceID, scope.ProjectID, id).Scan(&changed)
	return changed, oauthPgErr(err)
}

// revokeOAuthSpace ends the grants of a space being erased or renamed. It is
// a no-op for a caller without write access to the space.
func (p *Postgres) revokeOAuthSpace(ctx context.Context, space Scope) (int64, error) {
	var n int64
	err := p.q().QueryRow(ctx, `SELECT arkism.oauth_revoke_space($1,$2)`, space.WorkspaceID, space.ProjectID).Scan(&n)
	return n, oauthPgErr(err)
}

var _ OAuthStore = (*Postgres)(nil)
