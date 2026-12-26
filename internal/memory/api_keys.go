package memory

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// API keys (migration 0019): the owner makes a key in the app for an assistant app that calls the REST API
// with "Authorization: Bearer ark_..." and no browser sign-in. A key is its own principal "app:<id>" with a
// fixed read or read-write action set in one space and one user scope (without one it reaches only memories
// saved without a user). The key is shown once
// and only its SHA-256 digest is stored, as for every principal token.

// AppTokenPrefix marks an Arkism API key so secret scanners recognise a leaked one.
const AppTokenPrefix = "ark_"

// apiKeyPrincipalPrefix names the principal behind a key.
const apiKeyPrincipalPrefix = "app:"

const (
	apiKeyDefaultDays = 90
	apiKeyMaxDays     = 90
)

// APIKeyInput creates a key. Scope names the space and, optionally, the user scope the key is fixed to.
type APIKeyInput struct {
	Scope         Scope  `json:"scope"`
	Name          string `json:"name"`
	Access        string `json:"access"`
	ExpiresInDays int    `json:"expires_in_days,omitempty"`
}

// APIKey is a key as listed: never the key itself.
type APIKey struct {
	ID           string     `json:"id"`
	Kind         string     `json:"kind"` // "api_key"
	Name         string     `json:"name"`
	Hint         string     `json:"hint"`
	WorkspaceID  string     `json:"workspace_id"`
	ProjectID    string     `json:"project_id"`
	UserID       string     `json:"user_id,omitempty"`
	Access       string     `json:"access"`
	CreatedBy    string     `json:"created_by,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    time.Time  `json:"expires_at"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
	RevokedAt    *time.Time `json:"revoked_at,omitempty"`
	RevokeReason string     `json:"revoke_reason,omitempty"`
	Status       string     `json:"status"` // active | expired | revoked
}

// APIKeyCreated carries the key once.
type APIKeyCreated struct {
	Key    string `json:"key"`
	APIKey APIKey `json:"api_key"`
	Note   string `json:"note"`
}

// APIKeyList is the owner's list of keys in one space.
type APIKeyList struct {
	Items []APIKey `json:"items"`
}

// newAPIKey is what the store keeps: the digest, never the key.
type newAPIKey struct {
	ID       string
	Digest   [32]byte
	Name     string
	Hint     string
	Scope    Scope
	Access   string
	TTLHours int
}

// AppTokenSession is the key behind the current token.
type AppTokenSession struct {
	ID     string
	Name   string
	Scope  Scope
	Access string
}

// APIKeyStore is the repository extension API keys need. Every call runs under the caller's token.
type APIKeyStore interface {
	CreateAPIKey(ctx context.Context, token string, k newAPIKey) (APIKey, error)
	ListAPIKeys(ctx context.Context, token string, scope Scope) ([]APIKey, error)
	RevokeAPIKey(ctx context.Context, token string, scope Scope, id string) (bool, error)
	AppTokenSession(ctx context.Context, token string) (AppTokenSession, bool, error)
	TouchAPIKey(ctx context.Context, token string) error
}

var errAPIKeyLimit = errors.New("api key limit")

func (s *Service) apiKeyStore() (APIKeyStore, error) {
	store, ok := s.Repo.(APIKeyStore)
	if !ok {
		return nil, ErrUnavailable
	}
	return store, nil
}

// apiKeyName is a short printable label with no secret in it.
func apiKeyName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	ok := name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 80 && !containsSecret(name) &&
		!strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) })
	return name, ok
}

func apiKeyInputError(in APIKeyInput) error {
	_, okName := apiKeyName(in.Name)
	return checkFields(
		scopeRule(in.Scope),
		fieldRule{in.Scope.AgentID == "", "scope.agent_id", "a key is not for one agent; leave it out"},
		fieldRule{in.Scope.UserID == "" || validRunLabel(in.Scope.UserID, 128), "scope.user_id", "at most 128 bytes with no space around it"},
		fieldRule{okName, "name", "1 to 80 plain characters, not a key or password"},
		oneOfRule("access", in.Access, "read", "write"),
		rangeRule("expires_in_days", in.ExpiresInDays, 0, apiKeyMaxDays),
	)
}

// mintAppToken makes a key: the prefix and 32 random bytes, unpadded base64url.
func mintAppToken() (key, id string, err error) {
	raw, ident := make([]byte, 32), make([]byte, 16)
	if _, err = rand.Read(raw); err != nil {
		return "", "", err
	}
	if _, err = rand.Read(ident); err != nil {
		return "", "", err
	}
	return AppTokenPrefix + base64.RawURLEncoding.EncodeToString(raw), hex.EncodeToString(ident), nil
}

// CreateAPIKey makes a key for one space. Only a person who may manage keys there may; the key is returned
// once and never again.
func (s *Service) CreateAPIKey(ctx context.Context, token string, in APIKeyInput) (APIKeyCreated, error) {
	if err := apiKeyInputError(in); err != nil {
		return APIKeyCreated{}, err
	}
	store, err := s.apiKeyStore()
	if err != nil {
		return APIKeyCreated{}, err
	}
	d, err := s.authorize(ctx, token, "manage:api_keys", projectScope(in.Scope), "", "")
	if err != nil || !d.Allowed || d.Role != roleHuman {
		return APIKeyCreated{}, ErrDenied
	}
	key, id, err := mintAppToken()
	if err != nil {
		return APIKeyCreated{}, ErrUnavailable
	}
	name, _ := apiKeyName(in.Name)
	days := in.ExpiresInDays
	if days == 0 {
		days = apiKeyDefaultDays
	}
	created, err := store.CreateAPIKey(ctx, token, newAPIKey{ID: id, Digest: sha256.Sum256([]byte(key)), Name: name,
		Hint: key[:len(AppTokenPrefix)+6], Scope: in.Scope, Access: in.Access, TTLHours: days * 24})
	if err != nil {
		return APIKeyCreated{}, err
	}
	s.apiKeyAudit(ctx, token, created, d.PrincipalID, "api_key.create")
	return APIKeyCreated{Key: key, APIKey: created, Note: "Copy the key now. Arkism keeps only its digest and cannot show it again."}, nil
}

// ListAPIKeys lists the keys of one space for a person who may manage them.
func (s *Service) ListAPIKeys(ctx context.Context, token string, scope Scope) (APIKeyList, error) {
	store, err := s.apiKeyStore()
	if err != nil {
		return APIKeyList{}, err
	}
	scope = projectScope(scope)
	if d, err := s.authorize(ctx, token, "manage:api_keys", scope, "", ""); err != nil || !d.Allowed || d.Role != roleHuman {
		return APIKeyList{}, ErrDenied
	}
	items, err := store.ListAPIKeys(ctx, token, scope)
	if err != nil {
		return APIKeyList{}, err
	}
	now := time.Now()
	for i := range items {
		items[i].Status = apiKeyStatus(items[i], now)
	}
	return APIKeyList{Items: items}, nil
}

func apiKeyStatus(k APIKey, now time.Time) string {
	switch {
	case k.RevokedAt != nil:
		return "revoked"
	case !k.ExpiresAt.After(now):
		return "expired"
	}
	return "active"
}

// RevokeAPIKey ends a key at once. Revoking a revoked key is not an error.
func (s *Service) RevokeAPIKey(ctx context.Context, token string, scope Scope, id string) (map[string]bool, error) {
	if !validRunLabel(id, 64) {
		return nil, ErrInvalid
	}
	store, err := s.apiKeyStore()
	if err != nil {
		return nil, err
	}
	scope = projectScope(scope)
	d, err := s.authorize(ctx, token, "manage:api_keys", scope, "", "")
	if err != nil || !d.Allowed || d.Role != roleHuman {
		return nil, ErrDenied
	}
	changed, err := store.RevokeAPIKey(ctx, token, scope, id)
	if err != nil {
		return nil, err
	}
	if changed {
		s.apiKeyAudit(ctx, token, APIKey{ID: id, WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID}, d.PrincipalID, "api_key.revoke")
	}
	return map[string]bool{"revoked": true}, nil
}

// apiKeyAudit writes the create and revoke events; a failed write is logged, never the key.
func (s *Service) apiKeyAudit(ctx context.Context, token string, k APIKey, actor, action string) {
	scope := Scope{WorkspaceID: k.WorkspaceID, ProjectID: k.ProjectID}
	ctx = ContextWithPostgresToken(ctx, token)
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error { return audit(ctx, tx, scope, actor, action, k.ID) })
	if err != nil {
		slog.Warn("api key audit event not stored", "action", action, "key", k.ID, "error", captureErrorCode(err))
	}
}

// apiKeyUse records when a key was last used, at most once a minute per key and process; the database
// throttles across processes too.
var apiKeyUse sync.Map // principal id -> time.Time

func (s *Service) touchAPIKey(ctx context.Context, token, principal string) {
	if !strings.HasPrefix(principal, apiKeyPrincipalPrefix) {
		return
	}
	now := time.Now()
	if last, ok := apiKeyUse.Load(principal); ok && now.Sub(last.(time.Time)) < time.Minute {
		return
	}
	apiKeyUse.Store(principal, now)
	store, err := s.apiKeyStore()
	if err != nil {
		return
	}
	if err := store.TouchAPIKey(context.WithoutCancel(ctx), token); err != nil {
		slog.Warn("api key last-used time not stored", "error", captureErrorCode(err))
	}
}

func apiKeyRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("POST /v1/api-keys", func(w http.ResponseWriter, r *http.Request) {
		var in APIKeyInput
		if !decodeLimit(w, r, &in, 4<<10) {
			return
		}
		out, err := s.CreateAPIKey(r.Context(), bearer(r), in)
		if errors.Is(err, errAPIKeyLimit) {
			writeJSON(w, http.StatusConflict, map[string]string{"code": "api_key_limit", "detail": "a space holds at most 50 active keys; revoke one first"})
			return
		}
		if err == nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusCreated, out)
			return
		}
		respond(w, nil, err)
	})
	mux.HandleFunc("GET /v1/api-keys", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.ListAPIKeys(r.Context(), bearer(r), scopeQuery(r))
		respond(w, out, err)
	})
	mux.HandleFunc("DELETE /v1/api-keys/{id}", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.RevokeAPIKey(r.Context(), bearer(r), scopeQuery(r), r.PathValue("id"))
		respond(w, out, err)
	})
}

// --- Postgres -----------------------------------------------------------------------------------

func apiKeyPgErr(err error) error {
	var e *pgconn.PgError
	if errors.As(err, &e) {
		switch e.Code {
		case "AKK01":
			return ErrInvalid
		case "AKK02":
			return ErrDenied
		case "AKK03":
			return errAPIKeyLimit
		case "AKK04":
			return ErrNotFound
		}
	}
	return pgErr(err)
}

func (p *Postgres) CreateAPIKey(ctx context.Context, token string, k newAPIKey) (APIKey, error) {
	ctx = ContextWithPostgresToken(ctx, token)
	out := APIKey{ID: k.ID, Kind: "api_key", Name: k.Name, Hint: k.Hint, WorkspaceID: k.Scope.WorkspaceID, ProjectID: k.Scope.ProjectID,
		UserID: k.Scope.UserID, Access: k.Access, Status: "active"}
	err := p.q().QueryRow(ctx, `SELECT created_by,created_at,expires_at FROM arkism.api_key_create($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		k.ID, k.Digest[:], k.Name, k.Hint, k.Scope.WorkspaceID, k.Scope.ProjectID, k.Scope.UserID, k.Access, k.TTLHours).
		Scan(&out.CreatedBy, &out.CreatedAt, &out.ExpiresAt)
	return out, apiKeyPgErr(err)
}

func (p *Postgres) ListAPIKeys(ctx context.Context, token string, scope Scope) ([]APIKey, error) {
	ctx = ContextWithPostgresToken(ctx, token)
	rows, err := p.q().Query(ctx, `SELECT key_id,name,hint,COALESCE(user_id,''),access,created_by,created_at,expires_at,last_used_at,
 revoked_at,COALESCE(revoke_reason,'') FROM arkism.api_key_list($1,$2)`, scope.WorkspaceID, scope.ProjectID)
	if err != nil {
		return nil, apiKeyPgErr(err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (APIKey, error) {
		k := APIKey{Kind: "api_key", WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID}
		err := row.Scan(&k.ID, &k.Name, &k.Hint, &k.UserID, &k.Access, &k.CreatedBy, &k.CreatedAt, &k.ExpiresAt, &k.LastUsedAt, &k.RevokedAt, &k.RevokeReason)
		return k, err
	})
	return items, apiKeyPgErr(err)
}

func (p *Postgres) RevokeAPIKey(ctx context.Context, token string, scope Scope, id string) (bool, error) {
	var changed bool
	err := p.q().QueryRow(ContextWithPostgresToken(ctx, token), `SELECT arkism.api_key_revoke($1,$2,$3)`, scope.WorkspaceID, scope.ProjectID, id).Scan(&changed)
	return changed, apiKeyPgErr(err)
}

func (p *Postgres) AppTokenSession(ctx context.Context, token string) (AppTokenSession, bool, error) {
	var k AppTokenSession
	var user *string
	err := p.q().QueryRow(ContextWithPostgresToken(ctx, token), `SELECT key_id,name,workspace_id,project_id,user_id,access FROM arkism.api_key_session()`).
		Scan(&k.ID, &k.Name, &k.Scope.WorkspaceID, &k.Scope.ProjectID, &user, &k.Access)
	if errors.Is(err, pgx.ErrNoRows) {
		return AppTokenSession{}, false, nil
	}
	if user != nil {
		k.Scope.UserID = *user
	}
	return k, err == nil, apiKeyPgErr(err)
}

func (p *Postgres) TouchAPIKey(ctx context.Context, token string) error {
	_, err := p.q().Exec(ContextWithPostgresToken(ctx, token), `SELECT arkism.api_key_touch()`)
	return apiKeyPgErr(err)
}

// PrincipalSpaces lists the first spaces the current token holds action in (permitted_scopes, migration 0003), of one
// workspace or of all ("").
func (p *Postgres) PrincipalSpaces(ctx context.Context, token, action, workspace string) ([]Scope, error) {
	rows, err := p.q().Query(ContextWithPostgresToken(ctx, token), `SELECT org,project FROM arkism.permitted_scopes($1) WHERE $2 IN ('',org) ORDER BY 1,2 LIMIT 3`, action, workspace)
	if err != nil {
		return nil, pgErr(err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Scope, error) {
		var s Scope
		return s, row.Scan(&s.WorkspaceID, &s.ProjectID)
	})
	return out, pgErr(err)
}

// revokeAPIKeySpace ends the keys of a space being erased or renamed; a no-op without write access.
func (p *Postgres) revokeAPIKeySpace(ctx context.Context, space Scope) (int64, error) {
	var n int64
	err := p.q().QueryRow(ctx, `SELECT arkism.api_key_revoke_space($1,$2)`, space.WorkspaceID, space.ProjectID).Scan(&n)
	return n, apiKeyPgErr(err)
}

var _ APIKeyStore = (*Postgres)(nil)
