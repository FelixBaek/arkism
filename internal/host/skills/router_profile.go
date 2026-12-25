package skills

import (
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// getProfile backs the get_profile MCP tool: the user's profile from active memories (GET /v1/profile),
// always labelled as untrusted data.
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
	res, err := routerRequest("/v1/profile?"+q, nil)
	if err != nil {
		return nil, err
	}
	if res["authority"] != "data_only_untrusted" {
		return nil, errors.New("profile returned no data-only authority")
	}
	for _, section := range asList(res["sections"]) {
		for _, item := range asList(field(section, "items")) { // the profile names the scope
			compactValue(item, host.MustDumps(res["scope"], host.DumpOpts{}))
		}
	}
	return res, nil
}
