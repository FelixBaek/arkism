package main

import (
	_ "embed"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/FelixBaek/arkism/internal/memory"
)

// A setting the server can do without never stops it: the same server started with that value before, and nobody
// would look for the reason in a file they did not touch. The log names such a setting and what it must be, but
// never the value, which may be a secret in the wrong place.

var (
	zeroOne, offOn, judge = []string{"0", "1"}, []string{"off", "on"}, []string{"clef", "jev", "fixed"}

	// settingWords are the settings that take one of a few words, and count as the first one when they hold another.
	settingWords = map[string][]string{
		"ARKISM_ANTHROPIC_SKILL_DRAFTER": zeroOne,
		"ARKISM_AUDIT_BODIES":            zeroOne,
		"ARKISM_LLM_TRACE_CONTENT":       zeroOne,
		"ARKISM_MODEL_JUDGE":             judge,
		"ARKISM_PROMETHEUS":              zeroOne,
		"ARKISM_RANK_SIGNAL":             {"on", "off"},
		"ARKISM_RECALL_GRAPH":            zeroOne,
		"ARKISM_REFLECT_REREAD":          {"off", "on", "1"},
		"ARKISM_RERANK_LOCAL":            zeroOne,
		"ARKISM_SKILL_JUDGE":             judge,
		"ARKISM_SPACE_TEMPLATE_AUTO":     zeroOne,
		"ARKISM_URL_ALLOW_PRIVATE":       zeroOne,
		"ARKISM_WEBHOOK_ALLOW_PRIVATE":   zeroOne,
		"ARKISM_WIKI":                    offOn,
		"GEMINI_IPV4_ONLY":               zeroOne,
		"MEMORY_ACTIVATION":              {"dream", "instant"},
		"MEMORY_AUTO_DERIVE":             offOn,
		"MEMORY_CONNECTOR_SYNC":          offOn,
		"MEMORY_DERIVE_SCHEDULE":         offOn,
		"MEMORY_EXTERNAL_EMBEDDER_OPTIN": zeroOne,
		"MEMORY_EXTRACT_BATCH":           zeroOne,
		"MEMORY_FILE_VISION":             zeroOne,
		"MEMORY_OIDC_EMAIL_VERIFIED":     {"required", "optional"},
		"MEMORY_PRIVACY_NO_BACKUPS":      {"false", "true"},
		"MEMORY_RECONCILE":               {"async", "sync"},
		"MEMORY_SEMANTIC_RETRIEVAL":      zeroOne,
		"TEI_SEND_DIMENSIONS":            zeroOne,
	}

	// knownSettings is every MEMORY_ and ARKISM_ name that a part of Arkism, or systemd for a service, may set.
	//go:embed settings.txt
	knownSettings string

	offWords, onWords = []string{"0", "false", "no", "off"}, []string{"1", "true", "yes", "on"}
)

// warnSettings logs, for a memoryd that works with memories, every setting of environ ("NAME=value") that does not do
// what whoever wrote it expects.
func warnSettings(mode string, environ []string) {
	if mode != "HTTP" && mode != "Worker" && mode != "Consolidate" {
		return
	}
	known := strings.Fields(knownSettings)
	for _, entry := range slices.Sorted(slices.Values(environ)) {
		name, value, _ := strings.Cut(entry, "=")
		if value == "" {
			continue
		}
		if words := settingWords[name]; words != nil {
			if !settingHolds(words, value) {
				last := len(words) - 1
				memory.WarnSetting(name, strings.Join(words[:last], ", ")+" or "+words[last]+"; it counts as "+words[0])
			}
			continue
		}
		if (strings.HasPrefix(name, "MEMORY_") || strings.HasPrefix(name, "ARKISM_")) && !slices.Contains(known, name) {
			message := name + " is not a setting and has no effect"
			if near := nearestSetting(name, known); near != "" {
				message += "; did you mean " + near + "?"
			}
			slog.Warn(message)
		}
	}
	memory.CheckSettings()
}

// warnNeedsModel logs the settings that were turned on without the server model that they need.
func warnNeedsModel(svc *memory.Service) {
	const model = "a server model (SKILL_LLM_*)"
	for _, s := range []struct {
		name, needs string
		missing     bool
	}{
		{"ARKISM_WIKI", model, svc.Wiki == nil},
		{"MEMORY_FILE_VISION", "ARKISM_WIKI=on and " + model, svc.Wiki == nil},
		{"MEMORY_EXTRACT_BATCH", "ARKISM_WIKI=on and " + model, svc.Wiki == nil},
		{"ARKISM_REFLECT_REREAD", model, svc.ReflectReread == nil},
		{"MEMORY_DREAM_MODEL", model, !svc.DreamModel.Configured()},
	} {
		value, words := os.Getenv(s.name), settingWords[s.name]
		if on := value != "" && (words == nil || slices.Index(words, value) > 0); on && s.missing {
			slog.Warn(s.name + " has no effect without " + s.needs)
		}
	}
}

// settingHolds: value is one of the words, or another way to say the one that holds anyway.
func settingHolds(words []string, value string) bool {
	said := strings.ToLower(strings.TrimSpace(value))
	return slices.Contains(words, value) ||
		slices.Contains(offWords, words[0]) && slices.Contains(offWords, said) ||
		slices.Contains(onWords, words[0]) && slices.Contains(onWords, said)
}

// envSwitch reads an optional on/off setting in any of its usual spellings; another word leaves it as standard.
func envSwitch(name string, standard bool) bool {
	said := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	switch {
	case slices.Contains(onWords, said):
		return true
	case slices.Contains(offWords, said):
		return false
	case said != "":
		memory.WarnSetting(name, fmt.Sprintf("true or false; it counts as %t", standard))
	}
	return standard
}

// nearestSetting is the known name whose part after MEMORY_ or ARKISM_ differs least from that of name, "" when
// none is within two letters. The two prefixes are the same length and easy to mix up.
func nearestSetting(name string, known []string) string {
	const prefix = len("MEMORY_")
	nearest, least := "", 6
	for _, k := range known {
		far := 2 * editDistance(name[prefix:], k[prefix:])
		if name[:prefix] != k[:prefix] {
			far++
		}
		if far < least {
			nearest, least = k, far
		}
	}
	return nearest
}

// editDistance is how many letters must be added, dropped or replaced to turn a into b.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			replaced := diagonal
			if a[i] != b[j] {
				replaced++
			}
			diagonal = row[j+1]
			row[j+1] = min(replaced, row[j]+1, diagonal+1)
		}
	}
	return row[len(b)]
}
