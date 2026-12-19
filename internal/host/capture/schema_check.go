package capture

import (
	"encoding/json"
	"strconv"
	"unicode/utf8"
)

// schemaAnswer checks a model's answer against the JSON schema the capture calls send, for a model whose endpoint
// has no schema switch (the openai-compatible provider): the CLIs check their answers themselves. It knows the
// keywords those schemas use (type, enum, properties, required, additionalProperties, items, anyOf, minItems,
// maxItems, minLength, maxLength, minimum, maximum) and ignores annotations (format, uniqueItems: the capture code
// checks those values itself). A schema it cannot read fails closed.
func schemaAnswer(out map[string]any, schema string) bool {
	var s any
	if json.Unmarshal([]byte(schema), &s) != nil {
		return false
	}
	return schemaValue(out, s)
}

func schemaValue(v any, schema any) bool {
	s, ok := schema.(map[string]any)
	if !ok {
		return schema == true // true accepts anything, false or a non-schema nothing
	}
	if t, has := s["type"]; has && !schemaType(v, t) {
		return false
	}
	if enum, has := s["enum"].([]any); has && !schemaEnum(v, enum) {
		return false
	}
	if anyOf, has := s["anyOf"].([]any); has && !schemaAnyOf(v, anyOf) {
		return false
	}
	switch x := v.(type) {
	case map[string]any:
		return schemaObject(x, s)
	case []any:
		return schemaArray(x, s)
	case string:
		return schemaBounds(float64(utf8.RuneCountInString(x)), s, "minLength", "maxLength")
	case json.Number:
		f, err := x.Float64()
		return err == nil && schemaBounds(f, s, "minimum", "maximum")
	}
	return true
}

func schemaAnyOf(v any, alts []any) bool {
	for _, alt := range alts {
		if schemaValue(v, alt) {
			return true
		}
	}
	return false
}

func schemaArray(x []any, s map[string]any) bool {
	if !schemaBounds(float64(len(x)), s, "minItems", "maxItems") {
		return false
	}
	if items, has := s["items"]; has {
		for _, item := range x {
			if !schemaValue(item, items) {
				return false
			}
		}
	}
	return true
}

// schemaBounds checks n against the schema's lower and upper bound keywords, where present.
func schemaBounds(n float64, s map[string]any, lower, upper string) bool {
	if min, has := schemaNumber(s[lower]); has && n < min {
		return false
	}
	if max, has := schemaNumber(s[upper]); has && n > max {
		return false
	}
	return true
}

func schemaObject(x map[string]any, s map[string]any) bool {
	props, _ := s["properties"].(map[string]any)
	if required, has := s["required"].([]any); has {
		for _, r := range required {
			name, _ := r.(string)
			if _, ok := x[name]; !ok {
				return false
			}
		}
	}
	extra, hasExtra := s["additionalProperties"]
	for k, value := range x {
		if p, ok := props[k]; ok {
			if !schemaValue(value, p) {
				return false
			}
			continue
		}
		if hasExtra && !schemaValue(value, extra) {
			return false
		}
	}
	return true
}

func schemaType(v any, t any) bool {
	switch x := t.(type) {
	case string:
		return schemaIs(v, x)
	case []any:
		for _, name := range x {
			if s, ok := name.(string); ok && schemaIs(v, s) {
				return true
			}
		}
	}
	return false
}

func schemaIs(v any, name string) bool {
	switch name {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	case "number":
		_, ok := v.(json.Number)
		return ok
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		if _, err := strconv.ParseInt(string(n), 10, 64); err == nil {
			return true
		}
		f, err := n.Float64()
		return err == nil && f == float64(int64(f))
	}
	return false
}

func schemaEnum(v any, enum []any) bool {
	for _, e := range enum {
		switch x := e.(type) {
		case float64:
			if n, ok := v.(json.Number); ok {
				if f, err := n.Float64(); err == nil && f == x {
					return true
				}
			}
		case string, bool, nil:
			if v == e {
				return true
			}
		}
	}
	return false
}

func schemaNumber(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}
