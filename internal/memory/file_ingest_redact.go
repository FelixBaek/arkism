package memory

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// redactFileSecrets masks the secrets of a UTF-8 file body when the source asks for on_secret=redact,
// with the same gate and space mask as the JSON text field. A JSON body is masked string by string
// (keys included) and written back compactly, so the masks never break its syntax. The stored digest
// and size become those of the masked body; a supplied digest was already checked against the upload.
// Any other policy, a body that is not UTF-8, or a body the gate still refuses is left as it was, and
// the write gate refuses it as before.
func (s *Service) redactFileSecrets(in CreateInput, file *textArtifact) {
	if in.OnSecret != "redact" || !utf8.Valid(file.content) {
		return
	}
	scrub := func(x string) (string, bool) {
		clean, _, err := s.scrubBeforeWrite(in.Scope, x, "redact")
		return clean, err == nil
	}
	body := string(file.content)
	clean, ok := scrub(body)
	if file.metadata.Data.MIME == "application/json" {
		clean, ok = redactJSONStrings(body, scrub)
	}
	if !ok || clean == body || len(clean) > maxTextArtifactBytes {
		return
	}
	file.content, file.redacted = []byte(clean), true
	file.metadata.Data.Digest, file.metadata.Data.Bytes = ContentHash(clean), int64(len(clean))
}

// redactJSONStrings applies scrub to every string and key of one JSON document. It returns the body
// unchanged when nothing needed masking, and false when the body does not parse or scrub refuses.
func redactJSONStrings(raw string, scrub func(string) (string, bool)) (string, bool) {
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return "", false
	}
	changed := false
	v, ok := walkJSONStrings(v, scrub, &changed)
	if !ok || !changed {
		return raw, ok
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if e.Encode(v) != nil {
		return "", false
	}
	return strings.TrimSuffix(b.String(), "\n"), true
}

func walkJSONStrings(v any, scrub func(string) (string, bool), changed *bool) (any, bool) {
	switch x := v.(type) {
	case string:
		clean, ok := scrub(x)
		*changed = *changed || clean != x
		return clean, ok
	case []any:
		for i := range x {
			clean, ok := walkJSONStrings(x[i], scrub, changed)
			if !ok {
				return nil, false
			}
			x[i] = clean
		}
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, value := range x {
			key, ok := walkJSONStrings(k, scrub, changed)
			clean, okValue := walkJSONStrings(value, scrub, changed)
			if !ok || !okValue {
				return nil, false
			}
			out[key.(string)] = clean
		}
		return out, true
	}
	return v, true
}
