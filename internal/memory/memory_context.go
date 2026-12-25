package memory

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// MemoryContext describes when evidence is useful. It never grants access or
// changes scope, trust, lifecycle dates, or the authority of retrieved data.
type MemoryContext struct {
	Domains       []string   `json:"domains" bson:"domains"`
	Applicability string     `json:"applicability,omitempty" bson:"applicability,omitempty"`
	EvidenceKind  string     `json:"evidence_kind" bson:"evidence_kind"`
	Uncertainty   string     `json:"uncertainty,omitempty" bson:"uncertainty,omitempty"`
	ObservedAt    *time.Time `json:"observed_at,omitempty" bson:"observed_at,omitempty"`
	ValidFrom     string     `json:"valid_from,omitempty" bson:"valid_from,omitempty"`
	SemanticKind  string     `json:"semantic_kind" bson:"semantic_kind"`
}

func validMemoryContext(c *MemoryContext, now time.Time) bool {
	if c == nil {
		return true
	}
	if len(c.Domains) < 1 || len(c.Domains) > 2 || !slices.Contains([]string{"user_statement", "tool_observation", "agent_statement", "inference"}, c.EvidenceKind) || !slices.Contains([]string{"fact", "preference", "correction", "lesson", "failure_recovery"}, c.SemanticKind) {
		return false
	}
	seen := map[string]bool{}
	for _, d := range c.Domains {
		if (d != "personal" && d != "work") || seen[d] {
			return false
		}
		seen[d] = true
	}
	for _, v := range []struct {
		s   string
		max int
	}{{c.Applicability, 2000}, {c.Uncertainty, 512}, {c.ValidFrom, 256}} {
		if !utf8.ValidString(v.s) || utf8.RuneCountInString(v.s) > v.max || strings.ContainsRune(v.s, '\x00') {
			return false
		}
	}
	return c.ObservedAt == nil || storableTime(*c.ObservedAt) && !c.ObservedAt.After(now)
}

func copyMemoryContext(c *MemoryContext) *MemoryContext {
	if c == nil {
		return nil
	}
	out := *c
	out.Domains = append([]string(nil), c.Domains...)
	slices.Sort(out.Domains)
	if c.ObservedAt != nil {
		at := c.ObservedAt.UTC().Truncate(time.Millisecond)
		out.ObservedAt = &at
	}
	return &out
}

// Observation timestamps vary across sessions and do not create new claims.
// Domain, condition and evidence distinctions must survive deduplication.
func memoryContextKey(c *MemoryContext) string {
	if c == nil {
		return ""
	}
	out := copyMemoryContext(c)
	out.ObservedAt = nil
	return structuredText(out)
}

// Evidence labels are checked against canonical sources, not model confidence.
// Returned archive headers are fenced in the candidate creation transaction.
func (s *Service) validateMemoryContextEvidence(ctx context.Context, token string, scope Scope, refs []SourceRef, c *MemoryContext) ([]Record, error) {
	if c == nil || c.EvidenceKind == "inference" {
		return nil, nil
	}
	if len(refs) == 0 {
		return nil, ErrInvalid
	}
	var headers []Record
	for _, ref := range refs {
		source, err := s.Get(ctx, token, "sources", scope, ref.SourceID)
		if err != nil {
			return nil, err
		}
		if !live(source) || source.ContentErased {
			return nil, ErrConflict
		}
		role := ""
		switch c.EvidenceKind {
		case "tool_observation":
			if source.Kind != "tool_result" {
				return nil, ErrInvalid
			}
		case "user_statement":
			if len(source.ArchiveMessages) == 0 && source.TrustLevel == "user_authored" {
				continue
			}
			role = "user"
		case "agent_statement":
			if len(source.ArchiveMessages) == 0 && source.CreatedByType == roleAgent {
				continue
			}
			role = "assistant"
		}
		if role != "" {
			if len(source.ArchiveMessages) == 0 {
				return nil, ErrInvalid
			}
			more, _, err := s.validateArchiveMessageRefs(ctx, token, scope, source.ArchiveMessages, "", role)
			if err != nil {
				return nil, err
			}
			headers = append(headers, more...)
		}
	}
	return headers, nil
}

// occurredMaxAhead bounds how far past its source an event may lie: a planned date, not a typo.
const occurredMaxAhead = 366 * 24 * time.Hour

// validOccurred accepts no span, or a non-empty span within the storable years that starts
// no later than occurredMaxAhead after ref. A zero From is only valid as a reviewer's "clear".
func validOccurred(w *RecallTimeWindow, ref time.Time) bool {
	return w == nil || utf8.ValidString(w.Phrase) && utf8.RuneCountInString(w.Phrase) <= 64 && w.From.Before(w.To) && storableTime(w.From) && storableTime(w.To) && !w.From.After(ref.Add(occurredMaxAhead))
}

// resolveOccurred is a claim's event span. Dates the extractor gave (a day, a month, an
// RFC 3339 time or a time word) are read with recall's time parser against the source
// time ref, inclusive of to; an unreadable or implausible pair is dropped. Without
// usable dates the first time phrase in text is read the same way ("어제" in a
// message of 11-02 is 11-01), keeping the phrase so a reviewer sees why.
func resolveOccurred(from, to, text string, ref time.Time) *RecallTimeWindow {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	if from == "" {
		from = to
	}
	if to == "" {
		to = from
	}
	if a, ok := parseTimeIntent(from, "", ref); ok {
		if b, ok := parseTimeIntent(to, "", ref); ok {
			a, b = occurredYear(a, text, ref), occurredYear(b, text, ref)
			if w := (&RecallTimeWindow{From: a.From, To: b.To}); validOccurred(w, ref) {
				return w
			}
		}
	}
	if w, ok := firstTimeIntent(text, ref); ok {
		w = occurredYear(w, text, ref)
		if out := (&RecallTimeWindow{Phrase: runeCutString(w.Phrase, 64), From: w.From, To: w.To}); validOccurred(out, ref) {
			return out
		}
	}
	return nil
}

var (
	englishPast    = regexp.MustCompile(`\b(was|were|did|had|went|began|came|met|left|took|made|[a-z]{2,}ed)\b`)
	englishPlanned = regexp.MustCompile(`\b(will|planned|scheduled|expected|due)\b|\b(to|for|until|till|by)\s*$`)
)

// occurredYear chooses the year of a date that named none ("1월 25일"). A question about it means the last
// one, which is what the parser gives; an event told in December may as well lie in January. So the nearer
// one counts, unless the words around the date say that it already happened.
func occurredYear(w timeWindow, text string, ref time.Time) timeWindow {
	next := timeWindow{From: w.From.AddDate(1, 0, 0), To: w.To.AddDate(1, 0, 0), Phrase: w.Phrase}
	if !w.yearless || w.To.After(ref) || next.From.Day() != w.From.Day() || next.From.Sub(ref) >= ref.Sub(w.To) {
		return w
	}
	before, after, _ := strings.Cut(foldTimeText(strings.Join(strings.Fields(text), " ")), w.Phrase)
	if koreanPast(after) || englishPast.MatchString(before+after) && !englishPlanned.MatchString(before) && !englishPlanned.MatchString(after) {
		return w
	}
	return next
}

// koreanPast: the first verb after a date is in the past tense ("에 출시했다"). A past tense that only
// tells of a plan is not: "로 미뤘다", "에 점검하기로 했다", "에 끝난다고 했다".
func koreanPast(after string) bool {
	if strings.HasPrefix(after, "로 ") {
		return false
	}
	prev := rune(0)
	for _, r := range after {
		switch final := (r - '가') % 28; {
		case r < '가' || r > '힣':
		case final == 20 && r != '있' && r != '겠': // ㅆ
			return true
		case r == '다' && (prev == '이' || prev >= '가' && (prev-'가')%28 == 4), r == '로' && prev == '기': // -이다, -ㄴ다, -기로
			return false
		}
		prev = r
	}
	return false
}

// firstTimeIntent is the time phrase that comes first in text. parseTimeIntent picks by rule
// order, so "yesterday we set the launch to December 3" would date the decision by the launch.
func firstTimeIntent(text string, ref time.Time) (timeWindow, bool) {
	q := foldTimeText(strings.Join(strings.Fields(text), " "))
	w, ok := parseTimeIntent(q, "", ref)
	for ok {
		i := strings.Index(q, w.Phrase)
		if i <= 0 {
			break
		}
		earlier, found := parseTimeIntent(q[:i], "", ref)
		if !found {
			break
		}
		w, q = earlier, q[:i]
	}
	return w, ok
}
