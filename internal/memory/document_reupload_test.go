//go:build linux

package memory

// A document that comes back: edited, renamed, read badly the first time, or deleted.

import (
	"fmt"
	"slices"
	"testing"
)

const (
	docFactTest  = "배포 전에 항상 테스트를 실행한다."
	docFactColor = "선택 상태에는 주황 강조선을 쓰지 않는다."
	docFactOld   = "정기 회의는 화요일 오후 세 시에 한다."
	docFactNew   = "정기 회의는 목요일 오후 세 시에 한다."
)

// factsAnswer is a model answer with one claim per fact, each quoting the whole fact.
func factsAnswer(kind string, facts ...string) string {
	claims := []string{}
	for _, v := range facts {
		claims = append(claims, fmt.Sprintf(`{"content":%q,"kind":%q,"semantic_kind":"fact","evidence_kind":"user_statement","occurred_from":"","occurred_to":"","evidence_quote":%q,"confidence":0.9}`, v, kind, v))
	}
	return extractAnswer(claims...)
}

// candidateTexts lists the texts of the candidates with this status, sorted.
func candidateTexts(f *fixture, status string) []string {
	out := []string{}
	for _, r := range f.repo.rows("memory_candidates") {
		if r.Status == status {
			out = append(out, r.Text)
		}
	}
	slices.Sort(out)
	return out
}

// An edited document asks only about what changed: a fact the person approved, rejected or has
// not read yet does not come back, whatever kind the model gives it this time.
func TestReuploadedDocumentAsksOnlyAboutTheChangedFact(t *testing.T) {
	f, _ := wikiFixture(t, factsAnswer("semantic", docFactTest, docFactColor, docFactOld), factsAnswer("procedural", docFactTest, docFactColor, docFactNew),
		factsAnswer("procedural", docFactTest, docFactColor, docFactNew))
	f.svc.Repo = opsFakeRepo{f.repo}
	extractUpload(t, f, docFactTest, docFactColor, docFactOld)
	f.approveCandidate(candidateByText(f, docFactTest).ID)
	no := candidateByText(f, docFactColor)
	if _, err := f.svc.ReviewCandidate(testCtx, f.human, no.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: no.Revision, Action: "reject", ReasonCode: "wrong"}); err != nil {
		t.Fatal(err)
	}
	edited := extractUpload(t, f, docFactTest, docFactColor, docFactNew)
	if want := []string{docFactOld, docFactNew}; edited.CandidatesCreated != 1 || !slices.Equal(candidateTexts(f, "candidate"), slices.Sorted(slices.Values(want))) || len(f.repo.rows("memory_candidates")) != 4 {
		t.Fatalf("edited upload %+v, waiting %q", edited, candidateTexts(f, "candidate"))
	}
	// Only the replaced fact is named as one the text no longer holds.
	if gone := edited.Delta.RemovedSources; len(gone) != 1 || !slices.Equal(gone[0].CandidateIDs, []string{candidateByText(f, docFactOld).ID}) {
		t.Fatalf("removed %+v", gone)
	}
	// The document still names the facts it holds, with the decision each one has.
	page, err := f.svc.DocumentChunks(testCtx, f.human, scopeA, edited.DocumentID, DocumentPage{Limit: 10})
	if err != nil || len(page.Items) != 1 || len(page.Items[0].Candidates) != 3 || page.Items[0].Candidates[0].Status != "approved" || page.Items[0].Candidates[1].Status != "rejected" {
		t.Fatalf("chunks %+v %v", page, err)
	}
	// Reading the document again on request offers the rejected fact once more, not the ones that stand.
	again, err := f.svc.ReprocessDocument(testCtx, f.human, edited.DocumentID, WikiScopeInput{Scope: scopeA})
	if err != nil || again.CandidatesCreated != 1 || !slices.Contains(candidateTexts(f, "candidate"), docFactColor) || len(f.repo.rows("memory_candidates")) != 5 {
		t.Fatalf("reprocess %+v %v, waiting %q", again, err, candidateTexts(f, "candidate"))
	}
}
