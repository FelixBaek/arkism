package memory

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Keys of a new MCP server (mcp_add). The owner types them in the app; they go to the host that writes the
// agent's config and nowhere else: held in memory for providerKeyTTL, handed out once
// (GET /v1/agent_tools/handoff), never stored, logged or shown. The request keeps the names only.

const actionAgentToolHandoff = "handoff:" + colAgentTools

// AgentToolSecret is one header (mcp_add over http) or environment variable (over stdio).
type AgentToolSecret struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// AgentToolHandoff is the values of one waiting mcp_add request.
type AgentToolHandoff struct {
	ID      string            `json:"id"`
	Secrets map[string]string `json:"secrets"`
}

type AgentToolHandoffPage struct {
	Items []AgentToolHandoff `json:"items"`
}

const agentToolSecretsMax = 8

var (
	agentToolHeaderRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	agentToolEnvRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	// Headers the connection itself sets.
	agentToolReservedHeaders = []string{"host", "connection", "content-type", "content-length", "transfer-encoding", "accept"}
)

// validAgentToolSecrets checks the names and values; http says whether they are headers or variables.
func validAgentToolSecrets(list []AgentToolSecret, http bool) bool {
	if len(list) > agentToolSecretsMax {
		return false
	}
	seen := map[string]bool{}
	for _, s := range list {
		name, re := s.Name, agentToolEnvRe
		if http {
			name, re = strings.ToLower(s.Name), agentToolHeaderRe
		}
		if !re.MatchString(s.Name) || seen[name] || http && slices.Contains(agentToolReservedHeaders, name) ||
			s.Value == "" || len(s.Value) > 4096 || strings.TrimSpace(s.Value) != s.Value || strings.IndexFunc(s.Value, unicode.IsControl) >= 0 {
			return false
		}
		seen[name] = true
	}
	return true
}

func agentToolSecretNames(list []AgentToolSecret) []string {
	var out []string
	for _, s := range list {
		out = append(out, s.Name)
	}
	return out
}

// holdAgentToolSecrets keeps a request's values in memory until the host collects them.
func (s *Service) holdAgentToolSecrets(id string, in AgentToolSwitch) {
	if len(in.Secrets) == 0 {
		return
	}
	values := map[string]string{}
	for _, v := range in.Secrets {
		values[v.Name] = v.Value
	}
	s.agentToolSecrets.putHeld(id, in.Scope, "", values, time.Now())
}

// dropAgentToolSecrets forgets the values of requests that are no longer in the record: nobody will collect them.
func (s *Service) dropAgentToolSecrets(scope Scope, before, after []AgentToolRequest) {
	for _, q := range before {
		if len(q.SecretNames) > 0 && !slices.ContainsFunc(after, func(k AgentToolRequest) bool { return k.ID == q.ID }) {
			s.agentToolSecrets.takeHeld(q.ID, scope, time.Now())
		}
	}
}

// AgentToolHandoff gives the host the values of the waiting mcp_add requests, each once.
func (s *Service) AgentToolHandoff(ctx context.Context, token string, scope Scope) (AgentToolHandoffPage, error) {
	if !validScope(scope) {
		return AgentToolHandoffPage{}, ErrInvalid
	}
	d, err := s.authorize(ctx, token, actionAgentToolHandoff, scope, agentToolsID, "")
	if err != nil {
		return AgentToolHandoffPage{}, err
	}
	if d.Role != roleHuman && d.Role != "service" {
		return AgentToolHandoffPage{}, ErrDenied // the host tool runs as the owner or a service; an agent never collects a key
	}
	page := AgentToolHandoffPage{Items: []AgentToolHandoff{}}
	r, err := agentToolsDoc(ctx, s.Repo, scope)
	if errors.Is(err, ErrNotFound) || err == nil && r.AgentTools == nil {
		return page, nil
	}
	if err != nil {
		return AgentToolHandoffPage{}, err
	}
	now := time.Now()
	for _, q := range r.AgentTools.Requests {
		if q.Status != "pending" || len(q.SecretNames) == 0 {
			continue
		}
		if held, ok := s.agentToolSecrets.takeHeld(q.ID, scope, now); ok {
			page.Items = append(page.Items, AgentToolHandoff{ID: q.ID, Secrets: held.headers})
		}
	}
	return page, nil
}

func agentToolSecretRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /v1/agent_tools/handoff", func(w http.ResponseWriter, r *http.Request) {
		out, e := s.AgentToolHandoff(r.Context(), bearer(r), scopeQuery(r))
		respond(w, out, e)
	})
}
