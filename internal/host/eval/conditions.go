package eval

import (
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// Condition names, in report order.
const (
	CondNone   = "none"
	CondStatic = "static"
	CondArkism = "arkism"
)

// Answer is what one condition puts in front of the agent for one query.
type Answer struct {
	// Ranked are the ids handed over, best first. Each entry already names the expected id it
	// matched when it has several names (a skill version and its skill).
	Ranked []string
	// Unranked: the ids arrive as one fixed block (the static file), so k and rank do not apply.
	Unranked bool
	// Tokens is the estimated size of the injected text (host.EstimateTokens).
	Tokens int
	// Latency is the measured call time; Called is false when the condition makes no call.
	Latency time.Duration
	Called  bool
}

// Condition answers one query.
type Condition interface {
	Name() string
	Answer(q Query) (Answer, error)
}

// noMemory is condition 1: nothing is injected and nothing can be found.
type noMemory struct{}

func (noMemory) Name() string                 { return CondNone }
func (noMemory) Answer(Query) (Answer, error) { return Answer{}, nil }

// staticGuidance is condition 2: the same fixed instructions file on every query. IDs are the
// memory or skill ids its text is declared to cover (--static-ids); without them it finds nothing.
type staticGuidance struct {
	tokens int
	ids    []string
}

func newStatic(text string, ids []string) staticGuidance {
	return staticGuidance{tokens: host.EstimateTokens(text), ids: ids}
}

func (staticGuidance) Name() string { return CondStatic }
func (s staticGuidance) Answer(Query) (Answer, error) {
	return Answer{Ranked: s.ids, Unranked: true, Tokens: s.tokens}, nil
}

// Backend is the Arkism server as the eval sees it. Recall and Route return the ids handed back,
// best first, and the text an agent would receive; SkillOf names the skill of a skill version id.
type Backend interface {
	Recall(query string, k int) (ids []string, injected string, err error)
	Route(query string, k int) (ids []string, injected string, err error)
	SkillOf(versionID string) string
}

// arkism is condition 3: memory recall and skill routing through the server. Only the call itself
// is timed; naming a version's skill afterwards is not part of what an agent waits for.
type arkism struct {
	backend Backend
	now     func() time.Time
}

func (arkism) Name() string { return CondArkism }

func (a arkism) Answer(q Query) (Answer, error) {
	call := a.backend.Recall
	if q.Kind == KindSkillRoute {
		call = a.backend.Route
	}
	start := a.now()
	ids, injected, err := call(q.Query, q.K)
	latency := a.now().Sub(start)
	if err != nil {
		return Answer{}, err
	}
	if q.Kind == KindSkillRoute {
		ids = a.skillNames(ids, q.Expected())
	}
	return Answer{Ranked: ids, Tokens: host.EstimateTokens(injected), Latency: latency, Called: true}, nil
}

// skillNames replaces a version id by its skill id when the label names the skill, so either
// spelling in expected_skill_ids matches.
func (a arkism) skillNames(ids, expected []string) []string {
	want := set(expected)
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !want[id] {
			if skill := a.backend.SkillOf(id); skill != "" && want[skill] {
				id = skill
			}
		}
		out = append(out, id)
	}
	return out
}
