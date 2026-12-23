package skills

// OAuth on the remote MCP endpoint (MCP Authorization). Off unless ARKISM_MCP_OAUTH=on with
// ARKISM_PUBLIC_URL, the https origin cloud assistants reach this router at. Then:
//
//   - /.well-known/oauth-protected-resource (and its /mcp suffixed form) names this endpoint and
//     the authorization server (RFC 9728); a 401 points there in WWW-Authenticate.
//   - /.well-known/oauth-authorization-server and /oauth/* are forwarded to the Arkism server,
//     which owns the grants, the consent page and the tokens. Nothing is added to them.
//   - A bearer that is not the static token is asked about at the server (GET /v1/oauth/session).
//     A live grant for this endpoint runs the request with that token as the credential, in the
//     grant's space, with only the tools its access allows. The static token works as before.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
	"github.com/FelixBaek/arkism/internal/httpguard"
)

const (
	oauthScopeRead  = "arkism:read"
	oauthScopeWrite = "arkism:write"
	oauthPRMPath    = "/.well-known/oauth-protected-resource"
)

// oauthReadTools are what a read-only grant may call; oauthWriteTools are added for read-write.
// Tools that act on this machine, run workflows or extensions, or describe the router itself are
// never offered to a cloud assistant.
var (
	oauthReadTools = map[string]bool{"recall": true, "recall_at": true, "recall_digest": true, "search_knowledge": true,
		"read_wiki": true, "browse_memory": true, "trace_memory_sources": true, "route_skills": true, "list_skill_categories": true,
		"load_skill": true, "read_skill_file": true, "read_document": true, "read_space_config": true, "list_work": true, "resume_work": true}
	oauthWriteTools = map[string]bool{"remember": true, "propose_memory_update": true, "propose_directive": true,
		"propose_mental_model": true, "propose_invalidation": true, "propose_change": true, "save_work": true,
		"add_document": true, "record_skill_usage": true}
)

type mcpOAuth struct {
	issuer   string // ARKISM_PUBLIC_URL, normalized
	resource string // issuer + /mcp
	server   string // the Arkism server the grants live in
	proxy    *httputil.ReverseProxy
	client   *http.Client
}

// newMCPOAuth reads ARKISM_MCP_OAUTH and ARKISM_PUBLIC_URL; off is (nil, nil).
func newMCPOAuth(mode, publicURL, server string) (*mcpOAuth, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "off", "0", "false":
		return nil, nil
	case "on", "1", "true":
	default:
		return nil, errors.New("ARKISM_MCP_OAUTH must be on or off")
	}
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(publicURL), "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" ||
		u.Scheme != "https" && (u.Scheme != "http" || !httpguard.LoopbackHost(u.Host)) {
		return nil, errors.New("ARKISM_PUBLIC_URL must be the https origin assistants reach (plain http only on loopback)")
	}
	target, err := url.Parse(strings.TrimRight(server, "/"))
	if err != nil || target.Host == "" {
		return nil, errors.New("ARKISM_URL is not a valid server address")
	}
	issuer := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	proxy := &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
		pr.SetURL(target) // Host becomes the server's own, as its loopback guard requires
		pr.Out.Header.Del("Authorization")
		forwardClient(pr)
	}}
	return &mcpOAuth{issuer: issuer, resource: issuer + "/mcp", server: target.String(), proxy: proxy,
		client: &http.Client{Timeout: 10 * time.Second}}, nil
}

// clientHeaders name the client on the word of a reverse proxy.
var clientHeaders = []string{"X-Real-IP", "CF-Connecting-IP", "True-Client-IP"}

// forwardClient tells the server who asked: this router's own peer goes to the right of the addresses
// it was given, and only that end counts there, so a client cannot choose its address. The scheme, the
// host and the single-address headers are kept from a proxy on this machine or its private network;
// a client straight from the internet could write them itself.
func forwardClient(pr *httputil.ProxyRequest) {
	pr.Out.Header["X-Forwarded-For"] = pr.In.Header["X-Forwarded-For"]
	pr.SetXForwarded()
	peer, _ := netip.ParseAddrPort(pr.In.RemoteAddr)
	if a := peer.Addr().Unmap(); a.IsLoopback() || a.IsPrivate() {
		for _, name := range []string{"X-Forwarded-Proto", "X-Forwarded-Host"} {
			if v := pr.In.Header.Get(name); v != "" {
				pr.Out.Header.Set(name, v)
			}
		}
		return
	}
	for _, name := range clientHeaders {
		pr.Out.Header.Del(name)
	}
}

// metadataURL is where a 401 sends a client to discover the authorization server.
func (o *mcpOAuth) metadataURL() string { return o.issuer + oauthPRMPath + "/mcp" }

// challenge names both scopes: a client asks for what the challenge says, and the consent page offers
// write only when it was asked for. The person still chooses there, with read only preselected.
func (o *mcpOAuth) challenge() string {
	return fmt.Sprintf(`Bearer resource_metadata=%q, scope=%q`, o.metadataURL(), oauthScopeRead+" "+oauthScopeWrite)
}

// serve answers the discovery and authorization routes; false leaves the request to /mcp.
func (o *mcpOAuth) serve(w http.ResponseWriter, r *http.Request) bool {
	switch p := r.URL.Path; {
	case p == oauthPRMPath || p == oauthPRMPath+"/mcp":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return true
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "max-age=300")
		_, _ = w.Write([]byte(host.MustDumps(host.Obj{{Key: "resource", Value: o.resource}, {Key: "authorization_servers", Value: []any{o.issuer}},
			{Key: "scopes_supported", Value: []any{oauthScopeRead, oauthScopeWrite}}, {Key: "bearer_methods_supported", Value: []any{"header"}},
			{Key: "resource_name", Value: "Arkism"}}, host.DumpOpts{Compact: true, NoASCII: true})))
		return true
	case p == "/.well-known/oauth-authorization-server" || strings.HasPrefix(p, "/oauth/"):
		o.proxy.ServeHTTP(w, r)
		return true
	}
	return false
}

// oauthGrant is the live grant behind one request's access token.
type oauthGrant struct {
	token       string
	ID          string `json:"grant_id"`
	WorkspaceID string `json:"workspace_id"`
	ProjectID   string `json:"project_id"`
	Access      string `json:"access"`
	Resource    string `json:"resource"`
	AudienceOK  bool   `json:"audience_ok"`
}

var errOAuthToken = errors.New("invalid_token")

// grant asks the server about an access token. Only a live grant issued for this endpoint passes.
func (o *mcpOAuth) grant(ctx context.Context, token string) (*oauthGrant, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.server+"/v1/oauth/session", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := host.DoJSON(o.client, req)
	if failed := (*host.HTTPError)(nil); errors.As(err, &failed) && failed.Code == http.StatusUnauthorized {
		return nil, errOAuthToken
	}
	if err != nil {
		return nil, errors.New("the Arkism server could not check the token")
	}
	g := &oauthGrant{token: token, ID: str(res["grant_id"]), WorkspaceID: str(res["workspace_id"]), ProjectID: str(res["project_id"]),
		Access: str(res["access"]), Resource: str(res["resource"]), AudienceOK: res["audience_ok"] == true}
	if !g.AudienceOK || g.Resource != o.resource || g.Access != "read" && g.Access != "write" ||
		!mcpNamespace.MatchString(g.WorkspaceID) || !mcpNamespace.MatchString(g.ProjectID) {
		return nil, errOAuthToken
	}
	return g, nil
}

// oauthCall is the grant of the request being served; requests are served one at a time.
type oauthCallState struct {
	grant *oauthGrant
	lists spaceToolLists
	err   error // the space's tool lists could not be read
}

var oauthCall *oauthCallState

// oauthCredential stands in for the router's token files while a grant's request runs.
func oauthCredential(path string) (string, bool) {
	if c := oauthCall; c != nil && (path == routerTokenFile || path == agentTokenFile) {
		return c.grant.token, true
	}
	return "", false
}

func (c *oauthCallState) toolAllowed(name string) bool {
	if !oauthReadTools[name] && !(c.grant.Access == "write" && oauthWriteTools[name]) || c.err != nil {
		return false
	}
	space, srv := nameSet(c.lists.Space), nameSet(c.lists.Server)
	return (space == nil || space[name]) && (srv == nil || srv[name])
}

// withGrant runs fn as the grant: its token, its space and its tools. Like the static token, the
// request names no agent unless X-Arkism-Agent does, so what it remembers belongs to the user.
func withGrant(g *oauthGrant, r *http.Request, fn func()) error {
	if p := r.Header.Get("X-Arkism-Project"); p != "" && p != g.ProjectID {
		return errors.New("X-Arkism-Project must name the space this connection was approved for")
	}
	agent := r.Header.Get("X-Arkism-Agent")
	if agent != "" && !mcpNamespace.MatchString(agent) {
		return errors.New("X-Arkism-Agent must be 1-128 letters, digits or . _ : -")
	}
	restore := setEnv(map[string]string{"ARKISM_WORKSPACE": g.WorkspaceID, "ARKISM_PROJECT": g.ProjectID, "ARKISM_AGENT": agent})
	defer restore()
	oauthCall = &oauthCallState{grant: g}
	defer func() { oauthCall = nil }()
	oauthCall.lists, oauthCall.err = spaceToolsFetch()
	fn()
	return nil
}

// setEnv sets the variables and returns what puts them back.
func setEnv(vars map[string]string) func() {
	var restore []func()
	for k, v := range vars {
		prev, had := os.LookupEnv(k)
		_ = os.Setenv(k, v)
		restore = append(restore, func() {
			if had {
				_ = os.Setenv(k, prev)
			} else {
				_ = os.Unsetenv(k)
			}
		})
	}
	return func() {
		for _, f := range restore {
			f()
		}
	}
}
