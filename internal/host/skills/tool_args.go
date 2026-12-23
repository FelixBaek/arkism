package skills

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/host"
)

// Arguments are checked against the tool's own inputSchema before anything runs, so a wrong call is told
// which argument breaks which rule. The server's 400 cannot say that about every field, and an unknown
// argument that is dropped silently changes what the call means. Only the keywords router_tools.json uses
// are read.

type argSchema struct {
	Type          string
	Properties    map[string]*argSchema
	Required      []string
	Additional    json.RawMessage `json:"additionalProperties"`
	PropertyNames *argSchema
	MaxProperties *int
	Items         *argSchema
	MinItems      *int
	MaxItems      *int
	UniqueItems   bool
	Enum          []any
	Minimum       *float64
	Maximum       *float64
	Exclusive     *float64 `json:"exclusiveMinimum"`
	MinLength     *int
	MaxLength     *int
	Pattern       string
	OneOf         []*argSchema
}

// maxArgProblems caps how many problems one answer names.
const maxArgProblems = 5

// clampedArgs are read leniently on purpose (workflowWait): out of range means the nearest limit.
var clampedArgs = map[string]bool{"wait_seconds": true}

var toolSchemas = sync.OnceValue(func() map[string]*argSchema {
	var all []struct {
		Name        string
		InputSchema *argSchema
	}
	_ = json.Unmarshal(routerToolsJSON, &all) // embedded; routerTools reports a bad file
	schemas := map[string]*argSchema{}
	for _, t := range all {
		schemas[t.Name] = t.InputSchema
	}
	return schemas
})

// checkToolArgs refuses arguments the tool's schema does not allow. An extension's own schema may use
// any keyword, so the router reads only its required list and the server judges the rest.
func checkToolArgs(name string, args map[string]any) error {
	schema := toolSchemas()[name]
	if schema == nil {
		for _, raw := range extensionTools() {
			var t struct {
				Name        string
				InputSchema struct{ Required []string }
			}
			if json.Unmarshal(raw, &t) == nil && t.Name == name {
				schema = &argSchema{Required: t.InputSchema.Required}
			}
		}
	}
	if schema == nil {
		return nil
	}
	schema.tidy(args)
	problems := schema.fields("", args)
	if len(problems) == 0 {
		return nil
	}
	if more := len(problems) - maxArgProblems; more > 0 {
		problems = append(problems[:maxArgProblems], fmt.Sprintf("and %d more", more))
	}
	return rpcError{-32602, name + ": " + strings.Join(problems, "; ")}
}

// tidy puts what means the same into one form, for the check and for the tool after it: an optional
// argument sent as null or as empty text counts as left out, and the spaces around an identifier (text with
// a pattern) are not part of it. What the schema does not name, such as free-form params, stays as sent.
func (s *argSchema) tidy(v any) {
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			if s.Items != nil {
				s.Items.tidy(item)
			}
		}
	case map[string]any:
		for k, p := range s.Properties {
			text, isText := x[k].(string)
			if isText && p.Pattern != "" {
				text = strings.TrimSpace(text)
				x[k] = text
			}
			if x[k] == nil || isText && text == "" && p.Type == "string" && !slices.Contains(s.Required, k) {
				delete(x, k)
			} else {
				p.tidy(x[k])
			}
		}
	}
}

// fields checks an object's members; at is the object's path, "" for the arguments themselves.
func (s *argSchema) fields(at string, v map[string]any) []string {
	path := func(k string) string {
		if at == "" {
			return k
		}
		return at + "." + k
	}
	var out, missing []string
	for _, k := range s.Required {
		if _, sent := v[k]; !sent {
			missing = append(missing, path(k))
		}
	}
	if missing != nil {
		out = append(out, "missing required argument(s): "+strings.Join(missing, ", "))
	}
	if s.MaxProperties != nil && len(v) > *s.MaxProperties {
		out = append(out, fmt.Sprintf("%s must have at most %d keys", at, *s.MaxProperties))
	}
	var extra *argSchema
	closed := string(s.Additional) == "false"
	if bytes.HasPrefix(s.Additional, []byte("{")) {
		_ = json.Unmarshal(s.Additional, &extra) // embedded
	}
	for _, k := range slices.Sorted(maps.Keys(v)) {
		p, known := s.Properties[k]
		switch {
		case known && at == "" && clampedArgs[k]:
		case known:
			out = append(out, p.check(path(k), v[k])...)
		case closed:
			out = append(out, "unknown argument "+path(strconv.Quote(k))+"; "+s.takes(at))
		case extra != nil:
			out = append(out, extra.check(path(k), v[k])...)
		}
		if s.PropertyNames != nil {
			out = append(out, s.PropertyNames.text("the key "+strconv.Quote(k)+" of "+at, k)...)
		}
	}
	return out
}

// takes names what an object accepts, so a misspelled argument can be put right at once.
func (s *argSchema) takes(at string) string {
	if len(s.Properties) == 0 {
		return "this tool takes no arguments"
	}
	where := "this tool"
	if at != "" {
		where = at
	}
	return where + " takes " + strings.Join(slices.Sorted(maps.Keys(s.Properties)), ", ")
}

func (s *argSchema) check(at string, v any) []string {
	if len(s.OneOf) > 0 {
		var why []string
		for _, one := range s.OneOf {
			problems := one.check(at, v)
			if len(problems) == 0 {
				return nil
			}
			why = append(why, strings.TrimPrefix(problems[0], at+" must be "))
		}
		return []string{at + " must be " + strings.Join(why, " or ")}
	}
	if len(s.Enum) > 0 && !slices.ContainsFunc(s.Enum, func(e any) bool { return sameArg(e, v) }) {
		allowed := make([]string, len(s.Enum))
		for i, e := range s.Enum {
			allowed[i] = fmt.Sprint(e)
		}
		if len(allowed) == 1 {
			return []string{at + " must be " + allowed[0]}
		}
		return []string{at + " must be one of " + strings.Join(allowed, ", ")}
	}
	switch s.Type {
	case "object":
		if m, ok := v.(map[string]any); ok {
			return s.fields(at, m)
		}
		return []string{at + " must be an object"}
	case "array":
		if list, ok := v.([]any); ok {
			return s.list(at, list)
		}
		return []string{at + " must be a list"}
	case "string":
		if text, ok := v.(string); ok {
			return s.text(at, text)
		}
		return []string{at + " must be text"}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return []string{at + " must be true or false"}
		}
	case "integer", "number":
		return s.number(at, v)
	}
	return nil
}

func (s *argSchema) list(at string, v []any) []string {
	if n := len(v); s.MinItems != nil && n < *s.MinItems || s.MaxItems != nil && n > *s.MaxItems {
		return []string{at + " must have " + argRange(intLimit(s.MinItems), intLimit(s.MaxItems)) + " items"}
	}
	var out []string
	seen := map[string]bool{}
	for i, item := range v {
		if s.Items != nil {
			out = append(out, s.Items.check(fmt.Sprintf("%s[%d]", at, i), item)...)
		}
		if text, ok := item.(string); ok && s.UniqueItems {
			if seen[text] {
				out = append(out, fmt.Sprintf("%s[%d] repeats an earlier item", at, i))
			}
			seen[text] = true
		}
	}
	return out
}

func (s *argSchema) text(at, v string) []string {
	if v == "" && s.MinLength != nil && *s.MinLength > 0 {
		return []string{at + " must not be empty"}
	}
	if n := utf8.RuneCountInString(v); s.MinLength != nil && n < *s.MinLength || s.MaxLength != nil && n > *s.MaxLength {
		return []string{fmt.Sprintf("%s must have %s characters (it has %d)", at, argRange(intLimit(s.MinLength), intLimit(s.MaxLength)), n)}
	}
	if s.Pattern != "" {
		if re, err := regexp.Compile(s.Pattern); err == nil && !re.MatchString(v) {
			return []string{at + " must match " + s.Pattern}
		}
	}
	return nil
}

func (s *argSchema) number(at string, v any) []string {
	n, ok := argNumber(v)
	if s.Type == "integer" {
		if _, whole := host.Int(v); !whole {
			return []string{at + " must be a whole number"}
		}
	}
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
		return []string{at + " must be a number"}
	}
	if s.Exclusive != nil && n <= *s.Exclusive {
		return []string{at + " must be more than " + argLimit(*s.Exclusive)}
	}
	if s.Minimum != nil && n < *s.Minimum || s.Maximum != nil && n > *s.Maximum {
		return []string{at + " must be " + argRange(s.Minimum, s.Maximum)}
	}
	return nil
}

func argNumber(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		n, err := x.Float64()
		return n, err == nil
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		return x, true
	}
	return 0, false
}

func sameArg(allowed, v any) bool {
	if n, ok := allowed.(float64); ok {
		got, isNumber := argNumber(v)
		return isNumber && got == n
	}
	return allowed == v
}

func intLimit(n *int) *float64 {
	if n == nil {
		return nil
	}
	f := float64(*n)
	return &f
}

func argLimit(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }

func argRange(low, high *float64) string {
	switch {
	case low == nil:
		return "at most " + argLimit(*high)
	case high == nil:
		return "at least " + argLimit(*low)
	}
	return argLimit(*low) + " to " + argLimit(*high)
}
