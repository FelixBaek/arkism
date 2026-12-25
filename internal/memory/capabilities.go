package memory

import (
	"context"
	"errors"
)

// The UI capability contract: one advisory probe per action the product
// screens show, answered by the same policy path every other request uses.
// A hidden menu stays hidden only until the next check — every real action
// is still authorized (and can still be refused) at request time.
type Capability struct {
	Key    string `json:"key"`
	Action string `json:"action"`
}

var capabilityCatalog = []Capability{
	{"read_sources", "read:sources"},
	{"read_memories", "read:memories"},
	{"read_artifacts", "read:artifacts"},
	{"review_list", "review:memory_candidates"},
	{"review_decide", "transition:memory_candidates"},
	{"propose", "write:memory_candidates"},
	{"supersede", "transition:memories"},
	{"delete_memories", "delete:memories"},
	{"delete_sources", "delete:sources"},
	{"delete_spaces", "delete:spaces"},
	{"search", "search:memories"},
	{"context", "context:read"},
}

// Actions the service refuses for non-human principals regardless of what the
// policy answers; the advertised contract must match that enforcement.
var humanOnlyActions = map[string]bool{
	"review_list":     true,
	"review_decide":   true,
	"supersede":       true,
	"delete_memories": true,
	"delete_sources":  true,
	"delete_spaces":   true,
}

type Capabilities struct {
	AssistRequestLookup bool            `json:"assist_request_lookup"`
	Scope               Scope           `json:"scope"`
	Principal           string          `json:"principal_id,omitempty"`
	Role                string          `json:"role,omitempty"`
	Actions             map[string]bool `json:"actions"`
	Advisory            bool            `json:"advisory"`
}

// Capabilities probes actions sequentially: denial audits use serializable
// transactions and concurrent probes can exhaust their own retries. A denied
// action is a false in the answer; a caller denied everything gets ErrDenied.
// Any provider failure fails the whole answer (fail-closed), never a partial list.
func (s *Service) Capabilities(ctx context.Context, token string, scope Scope) (Capabilities, error) {
	if s.Auth == nil || token == "" || !validScope(scope) || containsSecret(structuredText(scope)) {
		return Capabilities{}, ErrDenied
	}
	out := Capabilities{Scope: scope, Actions: make(map[string]bool, len(capabilityCatalog)), Advisory: true, AssistRequestLookup: true}
	granted := false
	for _, capability := range capabilityCatalog {
		d, err := s.authorize(ctx, token, capability.Action, scope, "", "")
		if errors.Is(err, ErrDenied) {
			out.Actions[capability.Key] = false
			continue
		}
		if err != nil {
			return Capabilities{}, err
		}
		allowed := d.Allowed
		if humanOnlyActions[capability.Key] {
			allowed = allowed && d.Role == roleHuman
		}
		out.Actions[capability.Key] = allowed
		granted = true
		// Identity comes only from decisions that passed verification; an
		// unverified answer never names a principal to the UI.
		if out.Principal == "" && d.Allowed && d.PrincipalID != "" && !containsSecret(d.PrincipalID) && decisionRoles[d.Role] {
			out.Principal, out.Role = d.PrincipalID, d.Role
		}
	}
	if !granted {
		return Capabilities{}, ErrDenied
	}
	return out, nil
}
