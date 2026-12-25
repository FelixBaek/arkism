package memory

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// detailOf is the 400 detail an error turns into, "" when it is not a field-naming invalid_request.
func detailOf(t *testing.T, err error) string {
	t.Helper()
	var why reasonError
	if !errors.Is(err, ErrInvalid) || !errors.As(err, &why) {
		t.Fatalf("not a detailed invalid_request: %v", err)
	}
	return why.detail
}

// E2E round 3: 33 claims came back as a bare 400; the body now says how many are allowed.
func TestCaptureInputErrorNamesTheField(t *testing.T) {
	now := time.Now().UTC()
	at := now.Add(-time.Minute)
	in := CaptureInput{Scope: Scope{WorkspaceID: "w", ProjectID: "p", UserID: "u"}, Event: CaptureEvent{ID: "e1", Type: "turn_completed", OriginProduct: "claude-code", OccurredAt: &at}, Generator: &Generator{Model: "m", PromptVersion: "p", PipelineVersion: "v"}}
	in.Claims = make([]CaptureClaim, 33)
	if d := detailOf(t, captureInputError(in, now)); !strings.Contains(d, "claims: 33 sent, at most 32") {
		t.Fatal(d)
	}
	in.Claims = in.Claims[:1]
	if err := captureInputError(in, now); err != nil {
		t.Fatal(err)
	}
	in.Event.Type = "later"
	if d := detailOf(t, captureInputError(in, now)); !strings.HasPrefix(d, "event.type:") {
		t.Fatal(d)
	}
}

// A conflict resolve or a graph relation without a revision says which field is missing.
func TestConflictAndRelationInputsNameTheField(t *testing.T) {
	refs := []Ref{{Collection: "memories", ID: "a", Revision: 1}, {Collection: "memories", ID: "b", Revision: 1}}
	_, _, err := validConflict(ConflictInput{Memories: refs, Action: "resolve", Reason: "x", ConflictID: "c1", Resolution: "keep_first"})
	if d := detailOf(t, err); !strings.HasPrefix(d, "expected_revision:") {
		t.Fatal(d)
	}
	_, _, err = validConflict(ConflictInput{Memories: refs, Action: "resolve", Reason: "x", ConflictID: "c1", ExpectedRevision: 1, Resolution: "winner"})
	if d := detailOf(t, err); !strings.HasPrefix(d, "resolution:") {
		t.Fatal(d)
	}
	_, _, err = validConflict(ConflictInput{Memories: []Ref{refs[0], {Collection: "memories", ID: "b"}}, Action: "mark", Reason: "x"})
	if d := detailOf(t, err); !strings.HasPrefix(d, "memories[1]:") {
		t.Fatal(d)
	}
	if _, w, err := validConflict(ConflictInput{Memories: refs, Action: "resolve", Reason: "x", ConflictID: "c1", ExpectedRevision: 2, Resolution: "second_supersedes_first"}); err != nil || w != 1 {
		t.Fatal(w, err)
	}
	rel := KnowledgeRelationInput{Scope: Scope{WorkspaceID: "w", ProjectID: "p", UserID: "u"}, Source: GraphEntity{Kind: "service", ID: "api"},
		Target: GraphEntity{Kind: "database", ID: "pg"}, Relation: "uses", Evidence: Ref{Collection: "memories", ID: "m1"}}
	if d := detailOf(t, knowledgeRelationInputError(rel)); !strings.HasPrefix(d, "evidence:") || !strings.Contains(d, "revision") {
		t.Fatal(d)
	}
	rel.Evidence.Revision = 3
	if err := knowledgeRelationInputError(rel); err != nil {
		t.Fatal(err)
	}
}

// A time that is not RFC 3339 is named as such, without the value that was sent, and no 400 leaves without a detail.
func TestInvalidRequestBodiesCarryADetail(t *testing.T) {
	var v struct {
		Event CaptureEvent `json:"event"`
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"event":{"occurred_at":"yesterday"}}`))
	rec := httptest.NewRecorder()
	if decodeLimit(rec, req, &v, 1<<10) {
		t.Fatal("decoded")
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 400 || !strings.Contains(body["detail"], `RFC 3339`) || strings.Contains(body["detail"], "yesterday") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	respond(rec, nil, ErrInvalid)
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != 400 || body["code"] != "invalid_request" || body["detail"] != invalidRequestDetail {
		t.Fatal(rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	respond(rec, nil, ErrNotFound)
	if strings.Contains(rec.Body.String(), "detail") {
		t.Fatal(rec.Body.String())
	}
}

// A person who cannot change a memory, or save a file or a text, reads why.
func TestRefusalsSayWhatIsWrong(t *testing.T) {
	f := newFixture(t)
	m := f.activeMemory("점심은 12시에 먹는다")
	says := func(err, base error, want string) {
		t.Helper()
		var why reasonError
		if !errors.Is(err, base) || !errors.As(err, &why) || !strings.Contains(why.detail, want) {
			t.Fatalf("%v, want %v saying %q", err, base, want)
		}
	}
	_, err := f.svc.RestoreMemory(testCtx, f.human, m.ID, MemoryRestoreInput{Scope: scopeA, ExpectedRevision: m.Revision})
	says(err, ErrInvalid, "status: the memory is active")
	_, err = f.svc.SetMemoryExpiry(testCtx, f.human, m.ID, MemoryExpiryInput{Scope: scopeA, ExpectedRevision: m.Revision + 1})
	says(err, ErrConflict, "revision: sent")
	gone, err := f.svc.Transition(testCtx, f.human, colMemories, m.ID, ChangeInput{Scope: scopeA, ExpectedRevision: m.Revision, Status: "rejected", ReasonCode: "wrong"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.SetMemoryExpiry(testCtx, f.human, m.ID, MemoryExpiryInput{Scope: scopeA, ExpectedRevision: gone.Revision})
	says(err, ErrConflict, "status: the memory is not in use")
	_, err = f.svc.ConfirmMemory(testCtx, f.human, colMemories, m.ID, MemoryConfirmInput{Scope: scopeA})
	says(err, ErrConflict, "status: the memory is not in use")

	if _, err = f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExtractionMode: ptr(spaceExtractChunks)}, false); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.ExtractFileMemories(testCtx, f.human, FileMemoriesInput{Scope: scopeA, Filename: "a.txt"})
	says(err, ErrInvalid, "file: it is empty")
	_, err = f.svc.ExtractFileMemories(testCtx, f.human, FileMemoriesInput{Scope: scopeA, Filename: "a.txt", ContentBase64: "%%%"})
	says(err, ErrInvalid, "content_base64: not valid base64")
	_, err = f.svc.ExtractFileMemories(testCtx, f.human, FileMemoriesInput{Scope: scopeA, Filename: "a/b.txt", ContentBase64: "YQ=="})
	says(err, ErrInvalid, "filename:")

	in := sourceInput(CreateInput{Scope: scopeA, Text: "회의록 원문", IdempotencyKey: "k1"})
	src := f.create(f.human, "sources", in)
	other := in
	other.IdempotencyKey, other.SourceRef = "", "another/file"
	_, err = f.svc.Create(testCtx, f.human, "sources", other)
	says(err, ErrConflict, "text: this scope already holds the same text")
	other.IdempotencyKey = "k1"
	_, err = f.svc.Create(testCtx, f.human, "sources", other)
	says(err, ErrConflict, "idempotency_key: already used")
	if err = f.svc.Delete(testCtx, f.human, "sources", src.ID, ChangeInput{Scope: scopeA, ExpectedRevision: src.Revision}); err != nil {
		t.Fatal(err)
	}
	in.IdempotencyKey = ""
	_, err = f.svc.Create(testCtx, f.human, "sources", in)
	says(err, ErrConflict, "text: the source with this text was deleted")
}
