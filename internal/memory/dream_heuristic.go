package memory

import (
	"slices"

	"github.com/FelixBaek/arkism/internal/secretscan"
)

// heuristicLabel is the classification source of a risk call the server makes from fixed rules, on a
// server with no model to classify (guide/server.md). Nothing is stored: a model's or reviewer's later
// classification of the same candidate simply takes its place.
const heuristicLabel = "heuristic"

// heuristicClassification gives an unclassified candidate a risk from what the server already knows
// about it, so the dream can act without a model: anything private or sensitive is high, a one-time
// permission ("this time, skip the tests") is high even in the person's own words, as the AI reviewer
// rates it, the person's own words are low, a progress log or an instruction-like claim the person did not state is high, and
// the rest is medium. judgeCandidate keeps a heuristic call on an unstated claim below the
// auto-promote confidence, so it still waits for the automated reviewer.
func heuristicClassification(c Record) *CandidateClassification {
	risk, reason := "medium", "inferred claim"
	switch {
	case heuristicSensitive(c):
		risk, reason = "high", "private or sensitive content"
	case oneTimePermission(c.Kind, c.Text):
		risk, reason = "high", "one-time permission, not a lasting rule"
	case statedByUser(c):
		risk, reason = "low", "stated by the user"
	case c.Kind == "episodic":
		risk, reason = "high", "progress log"
	case slices.Contains(c.Tags, "review:instruction_like"):
		risk, reason = "high", "instruction-like claim the user did not state"
	}
	return &CandidateClassification{Risk: risk, Reasons: []string{reason}, By: heuristicLabel}
}

// heuristicSensitive: the candidate is marked private or restricted, holds personal data, a private
// marker, a secret or a credential written out in a sentence. Such a candidate waits for a person,
// even when the person said it.
func heuristicSensitive(c Record) bool {
	return c.Sensitivity == "private" || c.Sensitivity == "restricted" || c.Inspection != nil && c.Inspection.PersonalData ||
		hasPrivateMarker(c.Text) || secretscan.Sensitive(c.Text)
}

// heuristicJudged reports a classification the server's rules made rather than a model or a reviewer.
func heuristicJudged(c Record) bool {
	return c.Classification != nil && c.Classification.By == heuristicLabel
}

// heuristicNote marks a dream reason that rests on the heuristic risk call.
func heuristicNote(c Record) string {
	if heuristicJudged(c) {
		return " (" + heuristicLabel + ")"
	}
	return ""
}

// classifyWithoutModel fills in the heuristic risk call for a candidate no one classified, when the
// server has no model to classify with. With a model configured the candidate is left as it is.
func (d *dreamer) classifyWithoutModel(c Record) Record {
	if c.Classification == nil && !d.s.DreamModel.Configured() {
		c.Classification = heuristicClassification(c)
	}
	return c
}

// heuristicSkipKey is where the dream remembers a heuristic hold. It differs from the plain target, so
// a candidate an earlier run left as not_classified is judged again on the next run.
func heuristicSkipKey(target string) string { return target + "#" + heuristicLabel }
