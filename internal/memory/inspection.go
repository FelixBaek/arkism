package memory

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"sync"

	"github.com/FelixBaek/arkism/internal/secretscan"
)

const inspectionVersion = "101-ingest-v2"

type Inspection struct {
	RulesVersion string `json:"rules_version" bson:"rules_version"`
	Redacted     bool   `json:"redacted" bson:"redacted"`
	PersonalData bool   `json:"personal_data" bson:"personal_data"`
	// redactions counts the secrets masked per kind while inspecting (never a value). It is not stored
	// with the record: the write turns it into inspection:redacted audit events (secret_redactions.go).
	redactions *map[string]int
}

// noteRedactions adds counts (kind -> masked values) to the report's tally.
func (r *Inspection) noteRedactions(counts map[string]int) {
	if len(counts) == 0 {
		return
	}
	if r.redactions == nil {
		r.redactions = &map[string]int{}
	}
	for kind, n := range counts {
		(*r.redactions)[kind] += n
	}
}

// The detector lives in internal/secretscan so host tools judge text the same way.
var (
	secretRules     = secretscan.Rules
	personalPattern = secretscan.Personal
)

func containsSecret(s string) bool { return secretscan.Contains(s) }

func redactSecrets(s string) string { return secretscan.Redact(s, "[REDACTED]") }

func validSensitivity(s string) bool {
	return s == "" || s == "public" || s == "internal" || s == "private" || s == "restricted"
}

func inspectCreate(in CreateInput) (CreateInput, Inspection, error) {
	return inspectCreateInput(in, false)
}

// inspectCreateInput inspects a write that cannot redact (no space mask key):
// OnSecret "redact" is refused like "block" when a secret is found.
func inspectCreateInput(in CreateInput, file bool) (CreateInput, Inspection, error) {
	return inspectCreateMasked(in, file, nil)
}

// inspectCreateMasked inspects a write; mask is the space's secret mask
// (Service.secretMasker) used when in.OnSecret is "redact".
func inspectCreateMasked(in CreateInput, file bool, mask secretscan.Masker) (CreateInput, Inspection, error) {
	report := Inspection{RulesVersion: inspectionVersion}
	if in.OnSecret != "" && in.OnSecret != "block" && in.OnSecret != "redact" || !validSensitivity(in.Sensitivity) {
		return CreateInput{}, report, ErrInvalid
	}
	raw, e := json.Marshal(in)
	if e != nil {
		return CreateInput{}, report, ErrInvalid
	}
	var object map[string]any
	if json.Unmarshal(raw, &object) != nil {
		return CreateInput{}, report, ErrInvalid
	}
	walker := inspectWalker{onSecret: in.OnSecret, mask: mask, report: &report}
	for k, v := range object {
		redactable := k == "text" || k == "summary" || k == "keywords" || k == "sources" || k == "reflection"
		clean, e := walker.walk(v, redactable)
		if e != nil {
			return CreateInput{}, report, e
		}
		object[k] = clean
	}
	clean, e := json.Marshal(object)
	if e != nil {
		return CreateInput{}, report, ErrInvalid
	}
	var out CreateInput
	if json.Unmarshal(clean, &out) != nil {
		return CreateInput{}, report, ErrInvalid
	}
	if out.Sensitivity == "" {
		out.Sensitivity = "internal"
	}
	if report.PersonalData && out.Sensitivity != "restricted" {
		out.Sensitivity = "private"
	}
	if !inspectedCreateLimits(out, file) {
		return CreateInput{}, report, ErrInvalid
	}
	return out, report, nil
}

// inspectWalker inspects every string of a decoded create input.
type inspectWalker struct {
	onSecret string
	mask     secretscan.Masker
	report   *Inspection
}

// unredactable are references, identity and scope: redaction cannot silently rewrite them.
var unredactable = map[string]bool{"source_id": true, "id": true, "collection": true, "run_id": true, "evaluation_id": true, "skill_id": true, "skill_version": true}

func (w inspectWalker) walk(v any, redactable bool) (any, error) {
	switch x := v.(type) {
	case string:
		return inspectString(x, w.onSecret, redactable, w.mask, w.report)
	case []any:
		for i, value := range x {
			clean, e := w.walk(value, redactable)
			if e != nil {
				return nil, e
			}
			x[i] = clean
		}
		return x, nil
	case map[string]any:
		for k, value := range x {
			clean, e := w.walk(value, redactable && !unredactable[k])
			if e != nil {
				return nil, e
			}
			x[k] = clean
		}
		return x, nil
	default:
		return v, nil
	}
}

// inspectString records personal data in report and redacts secrets when allowed.
func inspectString(x, onSecret string, redactable bool, mask secretscan.Masker, report *Inspection) (string, error) {
	if personalPattern.MatchString(x) {
		report.PersonalData = true
	}
	if !redactable {
		onSecret = "block"
	}
	clean, counts, err := scrubText(x, onSecret, mask)
	if err != nil {
		return "", err
	}
	report.Redacted = report.Redacted || len(counts) > 0
	report.noteRedactions(counts)
	return clean, nil
}

// scrubText is the write gate's one decision for a text: no secret passes it.
// onSecret "redact" with a mask replaces each secret by mask and returns the
// count per kind (never a value); anything else refuses with ErrSecretDetected.
func scrubText(x, onSecret string, mask secretscan.Masker) (string, map[string]int, error) {
	if !containsSecret(x) {
		return x, nil, nil
	}
	if onSecret != "redact" || mask == nil {
		return "", nil, ErrSecretDetected
	}
	clean, counts := secretscan.RedactWith(x, mask)
	if containsSecret(clean) {
		return "", nil, ErrSecretDetected
	}
	observeSecretRedactions(counts)
	return clean, counts, nil
}

// scrubBeforeWrite applies the write policy to text bound for storage in
// scope: "block" (or "") refuses a secret, "redact" masks each one as
// [REDACTED:<KIND>:<hash>] under the space's mask key.
func (s *Service) scrubBeforeWrite(scope Scope, text, onSecret string) (string, map[string]int, error) {
	return scrubText(text, onSecret, s.secretMasker(scope))
}

// secretMaskLabel separates the mask key from every other use of the root key.
const secretMaskLabel = "arkism/secret-mask/v1"

// fallbackMaskKey is a process-local root for servers without a session
// archive key: masks then repeat only within one process lifetime.
var fallbackMaskKey = sync.OnceValue(func() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return key
})

// secretMasker masks secrets for one space (workspace and project). The key is
// HMAC(root, label, space) where root is the session archive key the daemon
// already holds, so no new secret is stored and spaces never share masks.
func (s *Service) secretMasker(scope Scope) secretscan.Masker {
	root := s.SessionArchiveKey
	if len(root) != 32 {
		root = fallbackMaskKey()
	}
	m := hmac.New(sha256.New, root)
	m.Write([]byte(secretMaskLabel + "\x00" + scope.WorkspaceID + "\x00" + scope.ProjectID))
	return secretscan.HashMask(m.Sum(nil))
}

func inspectedCreateLimits(out CreateInput, file bool) bool {
	// Empty original data does not become meaningful merely by passing a scanner.
	if !file && strings.TrimSpace(out.Text) == "" || len(out.Text) > 64000 || len(out.Summary) > 8000 {
		return false
	}
	for _, keyword := range out.Keywords {
		if len(keyword) > 256 {
			return false
		}
	}
	return true
}
