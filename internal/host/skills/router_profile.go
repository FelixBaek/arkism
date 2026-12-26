package skills

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// getProfile backs the get_profile MCP tool: the user's profile from active memories (GET /v1/profile),
// always labelled as untrusted data. It answers with the text and its memory ids only, so the reply
// stays near the max_tokens the agent asked for.
func getProfile(args map[string]any) (any, error) {
	q := scopeQueryAll()
	if v, ok := args["max_tokens"]; ok && v != nil {
		n, isInt := pyInt(v)
		if _, isBool := v.(bool); isBool || !isInt || n < 50 || n > 8000 {
			return nil, errors.New("max_tokens must be an integer 50-8000")
		}
		q += "&max_tokens=" + strconv.FormatInt(int64(n), 10)
	}
	if v, ok := args["project_key"]; ok && v != nil {
		key, isStr := v.(string)
		if !isStr || len(key) > 256 {
			return nil, errors.New("project_key must be a string of at most 256 bytes")
		}
		if key = strings.TrimSpace(key); key != "" {
			q += "&project_key=" + url.QueryEscape(key)
		}
	}
	res, err := routerRequest("/v1/profile?"+q+"&include_sections=false", nil)
	if host.HTTPCode(err) == http.StatusBadRequest { // a 0.1.48 server does not know the word and refuses it
		res, err = routerRequest("/v1/profile?"+q, nil)
	}
	if err != nil {
		return nil, err
	}
	if res["authority"] != "data_only_untrusted" {
		return nil, errors.New("profile returned no data-only authority")
	}
	out := host.Obj{}
	for _, key := range []string{"text", "memory_ids", "tokens", "omitted", "truncated", "revision", "authority"} {
		if v, ok := res[key]; ok {
			out = append(out, host.KV{Key: key, Value: v})
		}
	}
	return out, nil
}
