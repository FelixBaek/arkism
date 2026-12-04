package skills

import (
	"strings"
	"unicode"

	"github.com/FelixBaek/arkism/internal/host"
)

func shouldSuggestTranslation(query string, args map[string]any, out host.Obj) bool {
	if objGet(out, "result") != host.NoRelatedMemory || objGet(out, "degraded") != nil || args["ids"] != nil || args["related_to"] != nil {
		return false
	}
	q := strings.TrimSpace(query)
	return len(strings.Fields(q)) >= 2 && strings.ContainsFunc(q, func(r rune) bool { return unicode.Is(unicode.Hangul, r) }) && !strings.HasPrefix(q, "\"") && !strings.HasPrefix(q, "“")
}
