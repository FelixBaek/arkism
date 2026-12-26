package memory

// What the AI decides about a candidate and what is left for a person. With MEMORY_DREAM=auto the
// reviewer's verdict settles a candidate whatever its risk: kept or reworded it becomes a memory (a hint,
// a directive only through ruleDirective), otherwise it is rejected and can be restored. A person is asked
// only about a written-out credential, what an order to remember was held for, text like an order to an AI
// that the user is said to have stated, two contradicting statements of the user without a known order, an
// open conflict, and what a person undid.

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/FelixBaek/arkism/internal/secretscan"
)

// usersOwn: the claim is the user's own statement, by its evidence or by the basis the capture gave (hooks and the
// remember tool send only the basis).
func usersOwn(r Record) bool { return userStated(r) || statedByUser(r) }

// settledByRule decides what no verdict changes: an order to an AI that comes from elsewhere is rejected, and
// an order to remember that was held stays with the user, whose answer said that they decide.
func settledByRule(c Record) (candidateJudgement, bool) {
	switch {
	case readsLikeInstruction(c) && !usersOwn(c) && !slices.Contains(c.Tags, needsPersonTag):
		return candidateJudgement{action: "reject", reason: "reads_like_instruction", confidence: 1}, true
	case needsPerson(c) || orderedByUser(c) && orderHeld(c) != "":
		return candidateJudgement{action: "skip", reason: "needs_person"}, true
	}
	return candidateJudgement{}, false
}

// judge is judgeCandidate with the memory the classification names looked up.
func (d *dreamer) judge(ctx context.Context, c Record) (candidateJudgement, error) {
	j := judgeCandidate(c, d.set.minConfidence)
	if j.action == "contradiction" {
		return d.judgeContradiction(ctx, c, j)
	}
	if j.action != "reject" || c.Classification == nil || c.Classification.DupHint == "" {
		return j, nil
	}
	old, err := d.s.Repo.Get(ctx, colMemories, d.scope, c.Classification.DupHint)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return j, err
	}
	if err != nil || old.Status != statusActive && !inConflict(old) { // nothing holds the fact it was a duplicate of
		return judgeCandidate(alone(c), d.set.minConfidence), nil
	}
	return j, nil
}

// alone is c without the memory it names, once that no longer stands: there is nothing left to merge it into.
func alone(c Record) Record {
	cl := *c.Classification
	cl.Relation, cl.DupHint = "", ""
	if cl.Verdict != nil && cl.Verdict.Action == "merge" {
		cl.Verdict = &CandidateVerdict{Action: "keep"}
	}
	c.Classification = &cl
	return c
}

// ownWords is the verdict with the user's own statement protected: a rule they stated is adopted as a directive
// (ruleDirective), so only in their words, and a merge that names no memory loses nothing they said.
func ownWords(c Record, verdict string) string {
	if verdict == "fix" && c.Classification.Verdict.Text != "" && ruleOf(c) != "" && statedByUser(c) ||
		verdict == "merge" && c.Classification.DupHint == "" && usersOwn(c) {
		return "keep"
	}
	return verdict
}

// unsaved turns a judgement that would save c into the reason not to: an inferred claim whose meaning the
// reviewer found changed is rejected, and a credential waits for a person whoever wrote it down.
func unsaved(c Record, verdict string, j candidateJudgement) candidateJudgement {
	if j.action == "skip" || j.action == "reject" {
		return j
	}
	if verdict != "" && !usersOwn(c) && slices.ContainsFunc(c.Classification.Semantic, func(k SemanticCheck) bool { return k.Check == "same_meaning" && !k.OK }) {
		return candidateJudgement{action: "reject", reason: "meaning_changed", confidence: j.confidence}
	}
	reworded := c // the reviewer's wording is model text: it is read like the claim's own
	reworded.Text = j.content
	if readsLikeInstruction(reworded) && !usersOwn(c) {
		return candidateJudgement{action: "reject", reason: "reads_like_instruction", confidence: 1}
	}
	// Without a verdict nobody has looked at it yet, so what an order would be held for waits too.
	if writtenCredential(c) || writtenCredential(reworded) || readsLikeInstruction(reworded) || verdict == "" && orderHeld(c) != "" {
		return candidateJudgement{action: "skip", reason: "needs_person", confidence: j.confidence}
	}
	return j
}

// writtenCredential: a text the memory would keep or show gives a password or key away, or is marked not to be
// shared. A sentence that only speaks of one passes. What merely seems to give one away (GivesCredential) counts
// when the reviewer named a credential or something sensitive, or called the claim high risk without a verdict or
// a reason: one who read it and gave another reason ("tells how to build") has seen that the word gives nothing away.
func writtenCredential(c Record) bool {
	if c.Sensitivity == "restricted" || hasPrivateMarker(c.Text) || containsSecret(c.Text) {
		return true
	}
	k := c.Classification
	unexplained := k.Risk == "high" && (k.Verdict == nil || len(k.Reasons) == 0)
	suspected := unexplained || slices.ContainsFunc(k.Reasons, func(r string) bool { return secretscan.NamesCredential(r) || saysSensitive.MatchString(r) })
	return slices.ContainsFunc(shownTexts(c), func(t string) bool {
		return secretscan.GivesCredential(t) && (suspected || secretscan.StatedCredential(t))
	})
}

// saysSensitive is a reviewer's reason that hints at a secret without naming one.
var saysSensitive = regexp.MustCompile(`(?i)민감|기밀|보안|비공개|개인\s*정보|sensitive|confidential|private|personal|secur`)

// awaitsPromotion: a lesson recorded from a run, which skill promotion takes up. Any other lesson is settled
// like every kind.
func awaitsPromotion(c Record) bool {
	return c.Kind == "lesson" && slices.ContainsFunc(c.Tags, func(t string) bool { return strings.HasPrefix(t, learningTagPrefix) })
}

func inConflict(r Record) bool { return r.ConflictID != "" || r.Status == "conflicted" }

// conflicted is inConflict for a row that may be missing.
func conflicted(r *Record) bool { return r != nil && inConflict(*r) }

// settledRefusal is what happens to a classified claim that may not replace the memories it names: it stands
// alone when they are gone, and an inferred one is rejected for what it may not retire. ok false: it waits.
func settledRefusal(c Record, j candidateJudgement, olds []*Record, reason string) (candidateJudgement, bool) {
	if j.op != "" || slices.ContainsFunc(olds, conflicted) {
		return j, false
	}
	if reason == "replaced_memory_gone" {
		j.action, j.replaces = "approve", nil
		if j.content != "" {
			j.action = "edit_approve"
		}
		return j, true
	}
	return candidateJudgement{action: "reject", reason: reason + " kept " + strings.Join(j.replaces, ","), confidence: j.confidence}, !usersOwn(c)
}

// candidateSkipKey is where the dream remembers a candidate it left waiting. "#verdict" names the rule: what
// an earlier run left under another key (when a high risk waited whatever the verdict) is looked at once more.
func candidateSkipKey(c Record) string {
	key := "memory_candidates/" + c.ID + "#verdict"
	if heuristicJudged(c) {
		key = heuristicSkipKey(key)
	}
	return key
}
