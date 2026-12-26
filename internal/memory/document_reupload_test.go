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

// The same text under another file name or document id is its own document with the same evidence:
// its facts are not asked twice, and deleting it leaves the first document's candidates alone.
func TestSameTextUnderAnotherNameIsAccepted(t *testing.T) {
	answer := factsAnswer("semantic", docFactTest)
	f, _ := wikiFixture(t, answer, answer, answer, answer)
	f.svc.Repo = opsFakeRepo{f.repo}
	first := uploadNamed(t, f, "규칙.txt", docFactTest)
	copied := uploadNamed(t, f, "규칙 (1).txt", docFactTest)
	if copied.DocumentID == first.DocumentID || copied.SourceID != first.SourceID || copied.CandidatesCreated != 0 || len(copied.Skipped) != 1 || copied.Skipped[0].Reason != "merged:duplicate_claim" {
		t.Fatalf("copy %+v", copied)
	}
	sent, err := f.svc.Ingest(testCtx, f.human, IngestInput{Scope: scopeA, Items: []IngestItem{{Content: docFactTest, DocumentID: "rules"}}})
	if err != nil || sent.Items[0].Status != JobStatusDone {
		t.Fatalf("ingest %+v %v", sent, err)
	}
	gone, err := f.svc.DeleteExtractDocument(testCtx, f.human, copied.DocumentID, WikiScopeInput{Scope: scopeA})
	if err != nil || gone.Rejected != 0 || !slices.Equal(candidateTexts(f, "candidate"), []string{docFactTest}) {
		t.Fatalf("delete the copy %+v %v, waiting %q", gone, err, candidateTexts(f, "candidate"))
	}
	// A deleted document that is uploaded again asks again.
	if gone, err = f.svc.DeleteExtractDocument(testCtx, f.human, first.DocumentID, WikiScopeInput{Scope: scopeA}); err != nil || gone.Rejected != 1 {
		t.Fatalf("delete %+v %v", gone, err)
	}
	if back := uploadNamed(t, f, "규칙.txt", docFactTest); back.CandidatesCreated != 1 || !slices.Equal(candidateTexts(f, "candidate"), []string{docFactTest}) {
		t.Fatalf("upload after delete %+v, waiting %q", back, candidateTexts(f, "candidate"))
	}
}

// Where a space keeps no document text, every document still has its own evidence, a text sent
// without an id too.
func TestDocumentsWithoutStoredTextDoNotCollide(t *testing.T) {
	f, _ := wikiFixture(t, factsAnswer("semantic", docFactTest), factsAnswer("semantic", docFactColor), factsAnswer("semantic", docFactOld), factsAnswer("semantic", docFactNew))
	putSettings(t, f, scopeA, SpaceConfigInput{StoreDocumentText: ptr(false)})
	first, second := uploadNamed(t, f, "a.txt", docFactTest), uploadNamed(t, f, "b.txt", docFactColor)
	if first.SourceID == second.SourceID || second.CandidatesCreated != 1 {
		t.Fatalf("first %+v second %+v", first, second)
	}
	sent, err := f.svc.Ingest(testCtx, f.human, IngestInput{Scope: scopeA, Items: []IngestItem{{Content: docFactOld}, {Content: docFactNew}}})
	if err != nil || len(sent.Items) != 2 || sent.Items[0].SourceID == "" || sent.Items[0].SourceID == sent.Items[1].SourceID {
		t.Fatalf("ingest %+v %v", sent, err)
	}
}

// Deleting a document rejects what every version of it left waiting, and says so beforehand.
func TestDeleteReachesTheCandidatesOfEarlierVersions(t *testing.T) {
	f, _ := wikiFixture(t, factsAnswer("semantic", docFactTest), factsAnswer("semantic", docFactColor), factsAnswer("semantic", docFactNew))
	f.svc.Repo = opsFakeRepo{f.repo}
	up := extractUpload(t, f, docFactTest)
	for _, text := range []string{docFactColor, docFactNew} {
		if _, err := f.svc.EditDocumentText(testCtx, f.human, up.DocumentID, DocumentTextInput{Scope: scopeA, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	f.approveCandidate(candidateByText(f, docFactTest).ID)
	page, err := f.svc.DocumentChunks(testCtx, f.human, scopeA, up.DocumentID, DocumentPage{Limit: 10})
	if want := []DocumentCandidate{{ID: candidateByText(f, docFactColor).ID, Status: "candidate"}, {ID: candidateByText(f, docFactTest).ID, Status: "approved", MemoryID: candidateByText(f, docFactTest).ID}}; err != nil || !slices.Equal(page.Earlier, want) {
		t.Fatalf("earlier candidates %+v %v, want %+v", page.Earlier, err, want)
	}
	if tags, err := f.svc.EditDocumentTags(testCtx, f.human, up.DocumentID, DocumentTagsInput{Scope: scopeA, Add: []string{"team"}}); err != nil || tags.Candidates != 2 || tags.Memories != 1 {
		t.Fatalf("tags %+v %v", tags, err)
	}
	gone, err := f.svc.DeleteExtractDocument(testCtx, f.human, up.DocumentID, WikiScopeInput{Scope: scopeA})
	if err != nil || gone.Rejected != 2 || gone.Kept != 1 || gone.Jobs != 3 || len(candidateTexts(f, "candidate")) != 0 {
		t.Fatalf("delete %+v %v, waiting %q", gone, err, candidateTexts(f, "candidate"))
	}
}

// A chunk whose answer could not be read is not taken for an unchanged one: the same file uploaded
// again reads it once more, and only once it was read.
func TestReuploadReadsAChunkTheModelAnsweredBadly(t *testing.T) {
	f, llm := wikiFixture(t, "not json", factsAnswer("semantic", docFactTest))
	first := extractUpload(t, f, docFactTest)
	if first.CandidatesCreated != 0 || len(first.Skipped) != 1 || first.Skipped[0].Reason != "malformed_answer" {
		t.Fatalf("first %+v", first)
	}
	if again := extractUpload(t, f, docFactTest); again.CandidatesCreated != 1 || again.Delta.ChunksChanged != 1 || !slices.Equal(candidateTexts(f, "candidate"), []string{docFactTest}) {
		t.Fatalf("again %+v, waiting %q", again, candidateTexts(f, "candidate"))
	}
	if same := extractUpload(t, f, docFactTest); same.Delta.ChunksUnchanged != 1 || len(llm.prompts) != 2 {
		t.Fatalf("a read chunk was read again: %+v, %d calls", same, len(llm.prompts))
	}
}

// A claim the daily limit held back is offered when the document comes again.
func TestReuploadOffersWhatTheDailyLimitHeldBack(t *testing.T) {
	f, _ := wikiFixture(t, factsAnswer("semantic", docFactTest, docFactColor), factsAnswer("semantic", docFactTest, docFactColor))
	f.svc.CandidateDailyLimit = 1
	if first := extractUpload(t, f, docFactTest, docFactColor); first.CandidatesCreated != 1 || first.Skipped[0].Reason != "rejected:candidate_daily_limit" {
		t.Fatalf("first %+v", first)
	}
	f.svc.CandidateDailyLimit = 10
	if again := extractUpload(t, f, docFactTest, docFactColor); again.CandidatesCreated != 1 || len(candidateTexts(f, "candidate")) != 2 {
		t.Fatalf("again %+v, waiting %q", again, candidateTexts(f, "candidate"))
	}
}

// A finished document is found by a word of its current text, and only by its text: not by the
// chunk numbers stored beside it, a text it no longer has, or one the reader may not see.
func TestFinishedDocumentIsFoundByItsText(t *testing.T) {
	f, _ := wikiFixture(t, factsAnswer("semantic", docFactTest, docFactOld), factsAnswer("semantic", docFactTest, docFactNew))
	f.svc.Repo = opsFakeRepo{f.repo}
	find := func(q string) int {
		t.Helper()
		page, err := f.svc.ListExtractDocuments(testCtx, f.human, scopeA, DocumentPage{Limit: 10, Q: q})
		if err != nil {
			t.Fatal(err)
		}
		return len(page.Items)
	}
	extractUpload(t, f, docFactTest, docFactOld)
	if find("화요일") != 1 || find("실행한다. 정기 회의") != 1 || find("chunk:1") != 0 || find("목요일") != 0 {
		t.Fatalf("화요일 %d, across lines %d, chunk:1 %d, 목요일 %d", find("화요일"), find("실행한다. 정기 회의"), find("chunk:1"), find("목요일"))
	}
	up := extractUpload(t, f, docFactTest, docFactNew)
	if find("화요일") != 0 || find("목요일") != 1 {
		t.Fatalf("after the edit: 화요일 %d, 목요일 %d", find("화요일"), find("목요일"))
	}
	src, _ := f.repo.Get(testCtx, "sources", scopeA, up.SourceID)
	src.Sensitivity, src.CreatedBy = "private", "someone-else"
	f.repo.store["sources"][recKey(scopeA, src.ID)] = src
	if find("목요일") != 0 || find("rules.txt") != 1 {
		t.Fatalf("another person's private text was searched")
	}
}
