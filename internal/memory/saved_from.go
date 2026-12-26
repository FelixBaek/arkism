package memory

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
)

// Saved-from labels (contract): where a memory candidate, memory or source was saved from, so a person
// can ask for "what I worked on in Codex" and the app can show it. A label only; it never grants or
// narrows access, and recall never ranks by it.
//
//   - agent: the coding agent or assistant that said it (claude_code, codex, opencode, gemini, hermes,
//     muse, ...). Known spellings are folded to one name (savedFromAgentAliases); any other name a client
//     sends is kept as given, so a new agent works without a server change. The capture event's
//     origin_product carries it, so it is what the client claims, never checked.
//   - channel: how it arrived (savedFromChannels). The server sets api_key and connector itself from
//     the credential, so a request body cannot claim them or their app name.
//   - app: the API key's name (channel api_key) or the OAuth client's name (channel connector), read
//     server-side from the credential.
//   - host: pc or server, the machine the client ran on, when the client said so.
//
// A memory written from several others (a dream merge) keeps each distinct label, first one first.

// SavedFrom is one saved-from label: the agent, channel, app and host a record was saved from. A label only, never authority.
type SavedFrom struct {
	Agent   string `json:"agent,omitempty" bson:"agent,omitempty"`     // agent or assistant id (claude_code, codex, muse, ...); unknown names kept as sent
	Channel string `json:"channel,omitempty" bson:"channel,omitempty"` // mcp, hook, api_key, connector, app, import, cli or api
	App     string `json:"app,omitempty" bson:"app,omitempty"`         // API key or OAuth client name, read from the credential
	Host    string `json:"host,omitempty" bson:"host,omitempty"`       // pc or server, when the client said so
}

const (
	savedFromMCP       = "mcp"       // an agent's remember tool
	savedFromHook      = "hook"      // automatic capture from an agent's session hook
	savedFromAPIKey    = "api_key"   // an app holding an API key (assistant API or /v1)
	savedFromConnector = "connector" // a cloud assistant signed in over OAuth (remote MCP)
	savedFromApp       = "app"       // a person in the Arkism app
	savedFromImport    = "import"    // imported sessions, agent memory files or a space bundle
	savedFromCLI       = "cli"       // the ark remember command
	savedFromAPI       = "api"       // any other direct /v1 call

	// savedFromMax bounds the labels one record keeps.
	savedFromMax = 8
	// savedFromFilterMax bounds the values of one saved_from filter.
	savedFromFilterMax = 16
)

var savedFromHosts = []string{"pc", "server"}

// savedFromAgentAliases folds the spellings agents and installers use to one agent name.
var savedFromAgentAliases = map[string]string{
	"claude-code": "claude_code", "claudecode": "claude_code", "claude_memory": "claude_code",
	"antigravity": "gemini", "agy": "gemini", "gemini_cli": "gemini", "gemini-cli": "gemini",
	"meta_muse": "muse", "meta-muse": "muse", "metamuse": "muse",
	"open_code": "opencode", "open-code": "opencode",
}

// savedFromSystemProducts are origin_product values Arkism itself writes: they name no agent.
var savedFromSystemProducts = []string{"assistant_api", "arkism", "space_import", "work_checkpoint", "wiki", "brain", "langgraph", "mcp_client"}

// savedFromAgent is the agent name for an origin_product, "" when it names none.
func savedFromAgent(product string) string {
	product = strings.ToLower(strings.TrimSpace(product))
	if product == "" || slices.Contains(savedFromSystemProducts, product) || strings.HasPrefix(product, "synthetic-") {
		return ""
	}
	if alias, ok := savedFromAgentAliases[product]; ok {
		return alias
	}
	return product
}

// savedFromChannel is how a capture arrived, read from its pipeline and origin product.
func savedFromChannel(pipeline, product string) string {
	switch {
	case product == "assistant_api":
		return savedFromAPIKey
	case product == "space_import" || product == "claude_memory":
		return savedFromImport
	case product == "arkism":
		return savedFromApp
	case pipeline == "memory-mcp-v1":
		return savedFromMCP
	case pipeline == "ark-command-v1":
		return savedFromCLI
	case strings.HasSuffix(pipeline, "-hook-v1") || strings.HasSuffix(pipeline, "-hook-v2") || strings.HasSuffix(pipeline, "-reflect-v1") || pipeline == "session-processor-v1":
		return savedFromHook
	case strings.HasSuffix(pipeline, "-import-v1"):
		return savedFromImport
	}
	return savedFromAPI
}

// captureSavedFrom is the label a capture request claims; savedFromFor decides what is kept.
func captureSavedFrom(in CaptureInput) []SavedFrom {
	pipeline := ""
	if in.Generator != nil {
		pipeline = in.Generator.PipelineVersion
	}
	return []SavedFrom{{Agent: savedFromAgent(in.Event.OriginProduct), Channel: savedFromChannel(pipeline, in.Event.OriginProduct), Host: in.Event.Host}}
}

// savedFromFor is the label a new candidate, memory or source keeps. An API key or OAuth credential is
// labelled from the credential whatever the request claims; the PC capture service is always a hook on
// the PC; a person's own write without a capture is the app. Otherwise the claimed label stands, and a
// write that claims nothing keeps none rather than a guess.
func (s *Service) savedFromFor(ctx context.Context, token string, d Decision, claimed []SavedFrom) []SavedFrom {
	switch {
	case strings.HasPrefix(d.PrincipalID, apiKeyPrincipalPrefix):
		return []SavedFrom{{Channel: savedFromAPIKey, App: s.apiKeyLabel(ctx, token)}}
	case strings.HasPrefix(d.PrincipalID, oauthPrincipalPrefix):
		return []SavedFrom{{Channel: savedFromConnector, App: s.oauthClientLabel(ctx, token)}}
	case d.PrincipalID == "pc-capture":
		out := []SavedFrom{{Channel: savedFromHook, Host: "pc"}}
		for i, l := range claimed {
			if i == 0 {
				out = nil
			}
			out = append(out, SavedFrom{Agent: l.Agent, Channel: savedFromHook, Host: "pc"})
		}
		return mergeSavedFrom(out)
	case len(claimed) > 0:
		return mergeSavedFrom(claimed)
	case d.Role == roleHuman:
		return []SavedFrom{{Channel: savedFromApp}}
	}
	return nil
}

// oauthPrincipalPrefix names the principal behind an OAuth grant (migration 0018).
const oauthPrincipalPrefix = "oauth:"

// apiKeyLabel is the name the owner gave the API key behind token, "" when it cannot be read.
func (s *Service) apiKeyLabel(ctx context.Context, token string) string {
	store, ok := s.Repo.(APIKeyStore)
	if !ok {
		return ""
	}
	k, found, err := store.AppTokenSession(ctx, token)
	if err != nil || !found {
		return ""
	}
	return savedFromAppName(k.Name)
}

// oauthClientLabel is the registered name of the OAuth client behind token, "" when it cannot be read.
func (s *Service) oauthClientLabel(ctx context.Context, token string) string {
	store, ok := s.oauthStore()
	if !ok {
		return ""
	}
	g, err := store.OAuthTokenSession(ContextWithPostgresToken(ctx, token))
	if err != nil {
		return ""
	}
	return savedFromAppName(g.ClientName)
}

// savedFromAppName keeps a display name a label may show: trimmed, at most 80 bytes, no control
// characters and nothing that reads as a secret.
func savedFromAppName(name string) string {
	name = strings.TrimSpace(name)
	if !validRunLabel(name, 80) || containsSecret(name) {
		return ""
	}
	return name
}

// mergeSavedFrom joins label lists, each distinct non-empty label once, in order, at most savedFromMax.
func mergeSavedFrom(lists ...[]SavedFrom) []SavedFrom {
	var out []SavedFrom
	for _, list := range lists {
		for _, l := range list {
			if l == (SavedFrom{}) || slices.Contains(out, l) || len(out) == savedFromMax {
				continue
			}
			out = append(out, l)
		}
	}
	return out
}

// normalizeSavedFromFilter folds saved_from filter values: lower case, agent aliases applied. A value
// matches a label's agent or its app name (savedFromMatches).
func normalizeSavedFromFilter(values []string) ([]string, bool) {
	if len(values) > savedFromFilterMax {
		return nil, false
	}
	out := make([]string, 0, len(values))
	for _, v := range values {
		if !validRunLabel(v, 80) || containsSecret(v) {
			return nil, false
		}
		v = strings.ToLower(v)
		if alias, ok := savedFromAgentAliases[v]; ok {
			v = alias
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, true
}

// savedFromMatches: some label's agent, or its app name in any case, is one of want (normalized).
// Without want everything matches; a record without labels matches no filter.
func savedFromMatches(labels []SavedFrom, want []string) bool {
	if len(want) == 0 {
		return true
	}
	return slices.ContainsFunc(labels, func(l SavedFrom) bool {
		return l.Agent != "" && slices.Contains(want, l.Agent) || l.App != "" && slices.Contains(want, strings.ToLower(l.App))
	})
}

// pgSavedFromMatch is savedFromMatches in SQL over doc->'saved_from'; %[1]d is the text[] of values.
const pgSavedFromMatch = `EXISTS (SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(doc->'saved_from')='array' THEN doc->'saved_from' ELSE '[]'::jsonb END) o WHERE o->>'agent' = ANY($%[1]d::text[]) OR lower(o->>'app') = ANY($%[1]d::text[]))`

// savedFromHostHeader is the X-Arkism-Host a client sent, pc or server; anything else is "".
func savedFromHostHeader(r *http.Request) string {
	if h := r.Header.Get("X-Arkism-Host"); slices.Contains(savedFromHosts, h) {
		return h
	}
	return ""
}

// savedFromKeys are the names a record's labels show and filter by: each agent, else each app name.
func savedFromKeys(labels []SavedFrom) []string {
	var out []string
	for _, l := range labels {
		if key := cmp.Or(l.Agent, l.App); key != "" && !slices.Contains(out, key) {
			out = append(out, key)
		}
	}
	return out
}
