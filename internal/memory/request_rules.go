package memory

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
)

// fieldRule is one thing a request must meet: whether it does, the field, and the rule in words.
type fieldRule struct {
	ok          bool
	field, rule string
}

// checkFields is nil, or ErrInvalid naming the first field that breaks its rule. The answer states the
// rule and never the value that was sent: that value may hold a secret.
func checkFields(rules ...fieldRule) error {
	for _, r := range rules {
		if !r.ok {
			return invalidf("%s: %s", r.field, r.rule)
		}
	}
	return nil
}

func scopeRule(s Scope) fieldRule {
	return fieldRule{validScope(s), "scope", "workspace_id and project_id are required plain names, and each of the four ids is shorter than 256 bytes"}
}

func idRule(id string) fieldRule {
	return fieldRule{validRunLabel(id, 256), "id", "1 to 256 bytes with no space around it"}
}

func revisionRule(revision int64) fieldRule {
	return fieldRule{revision >= 1, "expected_revision", "required, the revision you read (1 or more)"}
}

func rangeRule(field string, n, low, high int) fieldRule {
	return fieldRule{n >= low && n <= high, field, fmt.Sprintf("must be %d to %d", low, high)}
}

func textRule(field, text string, maxRunes int) fieldRule {
	return fieldRule{utf8.ValidString(text) && utf8.RuneCountInString(text) <= maxRunes, field, fmt.Sprintf("at most %d characters", maxRunes)}
}

func noSecretRule(field, text string) fieldRule {
	return fieldRule{!containsSecret(text), field, "holds something that looks like a password or key"}
}

func oneOfRule(field, value string, allowed ...string) fieldRule {
	return fieldRule{slices.Contains(allowed, value), field, "must be " + orList(slices.DeleteFunc(slices.Clone(allowed), func(v string) bool { return v == "" }))}
}

func orList(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " or " + words[len(words)-1]
}

// errPageCursor refuses a cursor or after value that another request, or nobody, was given.
var errPageCursor = invalidf("cursor: not one this server gave for the same request; start again without it")

// queryParams reads a query string that may hold each allowed parameter once and nothing else.
func queryParams(raw string, allowed ...string) (url.Values, error) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return nil, invalidf("query: not a valid query string")
	}
	for _, key := range slices.Sorted(maps.Keys(q)) {
		if !slices.Contains(allowed, key) {
			return nil, invalidf("query: unknown parameter %q; use %s", recallLabel(key, 64), orList(allowed))
		}
		if len(q[key]) != 1 {
			return nil, invalidf("%s: given more than once", key)
		}
	}
	return q, nil
}
