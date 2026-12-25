package memory

// The OAuth 2.0 authorization-code flow (with PKCE) that connects a connector.
// The owner asks for an authorization URL; the provider sends the browser back
// to the callback with a one-time code and the state; the server trades the
// code for tokens and seals them. The state, the PKCE verifier and the owner's
// request are held only in this process for ten minutes and used once.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FelixBaek/arkism/internal/httpguard"
)

const (
	connectorStateTTL   = 10 * time.Minute
	connectorStatesMax  = 64
	connectorTokenBytes = 64 << 10
	// connectorRefreshSkew refreshes an access token this long before it expires.
	connectorRefreshSkew = 2 * time.Minute
)

// ConnectorApp is the operator's OAuth client for one provider app (env only, never shown).
type ConnectorApp struct {
	ClientID     string
	ClientSecret string
}

// connectorOAuth describes a provider's OAuth endpoints.
type connectorOAuth struct {
	App       string // the ConnectorApp key: google, notion
	AuthURL   string
	TokenURL  string
	RevokeURL string
	Scopes    []string
	// BasicJSON sends the client credentials in an HTTP Basic header and the body as JSON (Notion).
	BasicJSON  bool
	AuthParams map[string]string
}

// connectorProvider is one provider: its OAuth app, its API and how it lists changes.
type connectorProvider struct {
	name        string
	description string
	oauth       connectorOAuth
	api         string
	headers     map[string]string
	// gap is the least time between two calls (the provider's rate limit).
	gap time.Duration
	// account names the grant (an email, a workspace) from the token answer and API; optional.
	account func(ctx context.Context, c *connectorCall, grant connectorGrant) string
	// list names one page of changed items; read returns the text of one of them, and fills in
	// what the listing did not say of it.
	list        func(ctx context.Context, c *connectorCall, cfg ConnectorConfig, cursor string) (connectorPage, error)
	read        func(ctx context.Context, c *connectorCall, ref *ConnectorRef) (string, error)
	validConfig func(ConnectorConfig) bool
}

var connectorProviders = map[string]*connectorProvider{}

func registerConnector(p *connectorProvider) { connectorProviders[p.name] = p }

func connectorProviderNames() []string {
	names := make([]string, 0, len(connectorProviders))
	for name := range connectorProviders {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// connectorGrant is the sealed token set.
type connectorGrant struct {
	Access  string            `json:"access"`
	Refresh string            `json:"refresh,omitempty"`
	Expiry  time.Time         `json:"expiry,omitempty"`
	Extra   map[string]string `json:"extra,omitempty"`
}

func connectorGrantAAD(scope Scope, provider string) []byte {
	return []byte("arkism/connector-grant/v1\x00" + structuredText(scope) + "\x00" + provider)
}

var errConnectorGrant = errors.New("connector_grant_unreadable")

// DeriveConnectorKey makes the key that seals connector grants from the session-archive key.
func DeriveConnectorKey(archiveKey []byte) ([]byte, error) {
	return deriveSealingKey(archiveKey, "arkism/connector-key/v1")
}

func (s *Service) sealGrant(scope Scope, provider string, g connectorGrant) (string, error) {
	raw, err := json.Marshal(g)
	if err != nil {
		return "", ErrUnavailable
	}
	return sealAEAD(s.ConnectorKey, raw, connectorGrantAAD(scope, provider))
}

// openGrant opens a grant sealed under the current key or the one before it.
func (s *Service) openGrant(scope Scope, provider, sealed string) (connectorGrant, error) {
	raw, err := openAEADEither(s.ConnectorKey, s.ConnectorKeyBefore, sealed, connectorGrantAAD(scope, provider), errConnectorGrant)
	if err != nil {
		return connectorGrant{}, err
	}
	var g connectorGrant
	if json.Unmarshal(raw, &g) != nil || g.Access == "" {
		return connectorGrant{}, errConnectorGrant
	}
	return g, nil
}

// connectorReady: the operator configured this provider's app, the redirect URL and the key.
func (s *Service) connectorReady(p *connectorProvider) bool {
	app := s.ConnectorApps[p.oauth.App]
	return len(s.ConnectorKey) == 32 && s.ConnectorRedirectURL != "" && app.ClientID != "" && app.ClientSecret != ""
}

// connectorURL is a provider URL, replaced in tests by a fake provider server.
func (s *Service) connectorURL(key, def string) string {
	if v := s.connectorURLs[key]; v != "" {
		return v
	}
	return def
}

func (s *Service) connectorClient() *http.Client {
	return httpguard.OutboundClient(s.connectorURLs != nil, 60*time.Second, nil)
}

// connectorState is one authorization in progress.
type connectorState struct {
	scope    Scope
	provider string
	token    string
	owner    string
	verifier string
	until    time.Time
}

type connectorStateHold struct {
	mu     sync.Mutex
	states map[string]connectorState
}

func (h *connectorStateHold) put(key string, st connectorState, now time.Time) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.states == nil {
		h.states = map[string]connectorState{}
	}
	for k, v := range h.states {
		if now.After(v.until) {
			delete(h.states, k)
		}
	}
	if len(h.states) >= connectorStatesMax {
		return ErrUnavailable
	}
	h.states[key] = st
	return nil
}

func (h *connectorStateHold) take(key string, now time.Time) (connectorState, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.states[key]
	delete(h.states, key)
	return st, ok && now.Before(st.until)
}

func randomURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", ErrUnavailable
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ConnectorAuthorization is where the owner's browser goes to grant access.
type ConnectorAuthorization struct {
	AuthorizationURL string    `json:"authorization_url"`
	ExpiresAt        time.Time `json:"expires_at"`
}

// AuthorizeConnector starts connecting a provider: it returns the provider's
// authorization URL with a fresh state and PKCE challenge.
func (s *Service) AuthorizeConnector(ctx context.Context, token, provider string, in WikiScopeInput) (ConnectorAuthorization, error) {
	d, p, err := s.connectorOwner(ctx, token, in.Scope, provider)
	if err != nil {
		return ConnectorAuthorization{}, err
	}
	if !s.connectorReady(p) {
		return ConnectorAuthorization{}, errConnectorNotConfigured
	}
	state, err := randomURLSafe(32)
	if err != nil {
		return ConnectorAuthorization{}, err
	}
	verifier, err := randomURLSafe(48)
	if err != nil {
		return ConnectorAuthorization{}, err
	}
	now := time.Now().UTC()
	st := connectorState{scope: in.Scope, provider: provider, token: token, owner: d.PrincipalID, verifier: verifier, until: now.Add(connectorStateTTL)}
	if err = s.connectorStates.put(connectorStateKey(state), st, now); err != nil {
		return ConnectorAuthorization{}, err
	}
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"client_id": {s.ConnectorApps[p.oauth.App].ClientID}, "redirect_uri": {s.ConnectorRedirectURL}, "response_type": {"code"},
		"state": {state}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	if len(p.oauth.Scopes) > 0 {
		q.Set("scope", strings.Join(p.oauth.Scopes, " "))
	}
	for k, v := range p.oauth.AuthParams {
		q.Set(k, v)
	}
	auth := s.connectorURL(p.name+":authorize", p.oauth.AuthURL)
	return ConnectorAuthorization{AuthorizationURL: auth + "?" + q.Encode(), ExpiresAt: st.until}, nil
}

func connectorStateKey(state string) string {
	sum := sha256.Sum256([]byte("arkism/connector-state/v1\x00" + state))
	return hex.EncodeToString(sum[:])
}

// CompleteConnector finishes an authorization from the provider's redirect. It
// answers only ErrInvalid or ErrUnavailable so the public callback leaks nothing.
func (s *Service) CompleteConnector(ctx context.Context, state, code, providerErr string) (string, error) {
	if state == "" || len(state) > 256 {
		return "", ErrInvalid
	}
	st, ok := s.connectorStates.take(connectorStateKey(state), time.Now())
	if !ok {
		return "", ErrInvalid
	}
	if providerErr != "" || code == "" || len(code) > 4096 {
		return st.provider, ErrDenied
	}
	p := connectorProviders[st.provider]
	grant, err := s.exchangeConnectorToken(ctx, p, url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {s.ConnectorRedirectURL}, "code_verifier": {st.verifier}})
	if err != nil {
		return st.provider, err
	}
	account := ""
	if p.account != nil {
		account = p.account(ctx, s.newConnectorCall(p, grant.Access), grant)
	}
	return st.provider, s.storeConnectorGrant(ctx, st, grant, account)
}

// storeConnectorGrant seals the new grant into the connector, under the owner's own request:
// the provider's redirect carries no token, so the database gets the one that started the sign-in.
func (s *Service) storeConnectorGrant(ctx context.Context, st connectorState, grant connectorGrant, account string) error {
	ctx = ContextWithPostgresToken(ctx, st.token)
	d, _, err := s.connectorOwner(ctx, st.token, st.scope, st.provider)
	if err != nil {
		return err
	}
	if d.PrincipalID != st.owner {
		return ErrDenied
	}
	sealed, err := s.sealGrant(st.scope, st.provider, grant)
	if err != nil {
		return err
	}
	if account != "" && !validConnectorText(account, 200) {
		account = ""
	}
	return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		r, err := s.connectorRecord(ctx, tx, st.scope, st.provider)
		if err != nil {
			return err
		}
		c := *r.Connector
		c.SealedToken, c.State, c.Account, c.Owner, c.LastError = sealed, connectorConnected, account, st.owner, ""
		c.readFrom(Connector{}) // another account or more shared pages: read all of it; what is unchanged costs nothing
		r.Connector = &c
		_, err = saveConnector(ctx, tx, r, d.PrincipalID, "connect")
		return err
	})
}

// tokenAnswer is the token endpoint's answer (RFC 6749 section 5.1, plus Notion's fields).
type tokenAnswer struct {
	AccessToken   string `json:"access_token"`
	RefreshToken  string `json:"refresh_token"`
	ExpiresIn     int64  `json:"expires_in"`
	WorkspaceName string `json:"workspace_name"`
}

// exchangeConnectorToken posts one grant to the provider's token endpoint.
func (s *Service) exchangeConnectorToken(ctx context.Context, p *connectorProvider, form url.Values) (connectorGrant, error) {
	app := s.ConnectorApps[p.oauth.App]
	endpoint := s.connectorURL(p.name+":token", p.oauth.TokenURL)
	var req *http.Request
	var err error
	if p.oauth.BasicJSON {
		body := map[string]string{}
		for k := range form {
			if k != "code_verifier" && k != "client_id" && k != "client_secret" {
				body[k] = form.Get(k)
			}
		}
		raw, _ := json.Marshal(body)
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(raw)))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			req.SetBasicAuth(app.ClientID, app.ClientSecret)
		}
	} else {
		form.Set("client_id", app.ClientID)
		form.Set("client_secret", app.ClientSecret)
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	if err != nil {
		return connectorGrant{}, ErrInvalid
	}
	return s.readTokenAnswer(req)
}

func (s *Service) readTokenAnswer(req *http.Request) (connectorGrant, error) {
	req.Header.Set("Accept", "application/json")
	res, err := s.connectorClient().Do(req)
	if err != nil {
		return connectorGrant{}, ErrUnavailable
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, connectorTokenBytes))
	switch {
	case err != nil || res.StatusCode >= 500:
		return connectorGrant{}, ErrUnavailable
	case res.StatusCode != http.StatusOK:
		return connectorGrant{}, errConnectorAuth
	}
	var a tokenAnswer
	if json.Unmarshal(raw, &a) != nil || a.AccessToken == "" {
		return connectorGrant{}, ErrUnavailable
	}
	g := connectorGrant{Access: a.AccessToken, Refresh: a.RefreshToken}
	if a.ExpiresIn > 0 {
		g.Expiry = time.Now().UTC().Add(time.Duration(a.ExpiresIn) * time.Second)
	}
	if a.WorkspaceName != "" {
		g.Extra = map[string]string{"workspace_name": a.WorkspaceName}
	}
	return g, nil
}

// freshGrant refreshes a grant that expired (or is about to); a provider that
// rotates refresh tokens hands back a new one, which replaces the old.
func (s *Service) freshGrant(ctx context.Context, p *connectorProvider, g connectorGrant, force bool) (connectorGrant, bool, error) {
	if !force && (g.Expiry.IsZero() || time.Now().Add(connectorRefreshSkew).Before(g.Expiry)) {
		return g, false, nil
	}
	if g.Refresh == "" {
		if force {
			return g, false, errConnectorAuth
		}
		return g, false, nil
	}
	next, err := s.exchangeConnectorToken(ctx, p, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {g.Refresh}})
	if err != nil {
		return g, false, err
	}
	next.Refresh = cmpOr(next.Refresh, g.Refresh)
	if next.Extra == nil {
		next.Extra = g.Extra
	}
	return next, true, nil
}

// revokeConnectorGrant asks the provider to forget a grant; best effort, it may have no endpoint.
func (s *Service) revokeConnectorGrant(ctx context.Context, p *connectorProvider, g connectorGrant) {
	endpoint := s.connectorURL(p.name+":revoke", p.oauth.RevokeURL)
	if endpoint == "" {
		return
	}
	tok := cmpOr(g.Refresh, g.Access)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(url.Values{"token": {tok}}.Encode()))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if res, err := s.connectorClient().Do(req); err == nil {
		_ = res.Body.Close()
	}
}

// connectorRetryAfter reads a Retry-After header in seconds, bounded to an hour.
func connectorRetryAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || n < 1 {
		return 30 * time.Second
	}
	return time.Duration(min(n, 3600)) * time.Second
}
