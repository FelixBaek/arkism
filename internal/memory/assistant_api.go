package memory

import (
	"bytes"
	"context"
	_ "embed" // The published assistant API description.
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The assistant API (/v1/assistant/*) is a small, stable surface for an assistant app holding one API key
// or OAuth token: remember a fact, recall, read the profile, list memories and ask to forget one, all with
// plain JSON. It takes no scope: the space (and the user scope of an API key) comes from the credential.
// Every call goes through the same route authorization and service methods as /v1, so secrets, privacy,
// the human-memory guards and scope isolation apply unchanged: what an app remembers waits for review
// like any agent's claim unless the user told it to remember it, and forgetting is a proposal the owner decides.

//go:embed assistant_openapi.json
var assistantOpenAPI []byte

var assistantHost = regexp.MustCompile(`^(?:[A-Za-z0-9.-]{1,253}|\[[0-9A-Fa-f:]{2,39}\])(?::[0-9]{1,5})?$`)

// assistantOpenAPIFor is the published description with the address it was fetched from as its server,
// so an app can import it from one URL. The address only describes; it grants nothing.
func assistantOpenAPIFor(r *http.Request) []byte {
	if !assistantHost.MatchString(r.Host) {
		return assistantOpenAPI
	}
	scheme := "http"
	proto := r.Header.Values("X-Forwarded-Proto")
	if r.TLS != nil || len(proto) > 0 && strings.EqualFold(strings.TrimSpace(proto[len(proto)-1]), "https") {
		scheme = "https"
	}
	server, _ := json.Marshal(scheme + "://" + r.Host)
	return bytes.Replace(assistantOpenAPI, []byte(`"openapi": "3.1.0",`), []byte(`"openapi": "3.1.0",
  "servers": [{"url": `+string(server)+`}],`), 1)
}

// authorizedScope is the scope route authorization checked, also when the request does not name it in full
// (routePrincipal, routeWorkspace).
func authorizedScope(r *http.Request) Scope {
	if a, ok := r.Context().Value(httpActorKey{}).(*httpActor); ok {
		return a.scope
	}
	return Scope{}
}

// principalSpaceStore lists the spaces a token holds an action in, of one workspace or of all ("").
type principalSpaceStore interface {
	PrincipalSpaces(ctx context.Context, token, action, workspace string) ([]Scope, error)
}

// principalScope is the one space a credential works in: an API key's space and user scope, or else the
// single space the token holds action in.
func (s *Service) principalScope(ctx context.Context, token, action string) (Scope, error) {
	if store, ok := s.Repo.(APIKeyStore); ok {
		k, found, err := store.AppTokenSession(ctx, token)
		if err != nil {
			return Scope{}, err
		}
		if found {
			return k.Scope, nil
		}
	}
	spaces, ok := s.Repo.(principalSpaceStore)
	if !ok {
		return Scope{}, ErrDenied
	}
	list, err := spaces.PrincipalSpaces(ctx, token, action, "")
	switch {
	case err != nil:
		return Scope{}, err
	case len(list) == 0:
		return Scope{}, ErrDenied
	case len(list) > 1:
		return Scope{}, invalidf("credential: it reaches more than one space; use an API key or the /v1 API with an explicit scope")
	}
	return list[0], nil
}

// workspaceProject is the first project of a workspace in which the token holds action.
func (s *Service) workspaceProject(ctx context.Context, token, action, workspace string) (string, error) {
	spaces, ok := s.Repo.(principalSpaceStore)
	if !ok {
		return "", ErrDenied
	}
	list, err := spaces.PrincipalSpaces(ctx, token, action, workspace)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "", ErrDenied
	}
	return list[0].ProjectID, nil
}

// AssistantRememberInput is one fact to remember.
type AssistantRememberInput struct {
	Text string `json:"text"`
	// Kind is user (a fact or preference about the person, the default), decision, procedural or lesson.
	Kind string `json:"kind,omitempty"`
	// Basis is inferred (the default), explicit_user (the person said it) or assistant_result.
	Basis string   `json:"basis,omitempty"`
	Tags  []string `json:"tags,omitempty"`
	// UserRequest: the user told the assistant to remember this. The fact is then the user's own
	// (explicit_user) and is saved at once, without a review (userOrder).
	UserRequest bool `json:"user_request,omitempty"`
	// ConversationTitle and ConversationURL say which of the assistant's chats this is from, so the person can find it again.
	ConversationTitle string `json:"conversation_title,omitempty"`
	ConversationURL   string `json:"conversation_url,omitempty"`
}

// AssistantRememberResult says what happened to the fact.
type AssistantRememberResult struct {
	Status      string `json:"status"` // candidate | accepted | merged
	Reason      string `json:"reason,omitempty"`
	CandidateID string `json:"candidate_id,omitempty"`
	MemoryID    string `json:"memory_id,omitempty"`
	Note        string `json:"note"`
}

const assistantPendingNote = "Saved for review. It is not an active memory until the owner approves it."

func (in AssistantRememberInput) claim() (CaptureClaim, bool) {
	text := strings.TrimSpace(in.Text)
	kind := in.Kind
	if kind == "" {
		kind = "user"
	}
	basis := in.Basis
	switch {
	case in.UserRequest:
		basis = "explicit_user"
	case basis == "":
		basis = "inferred"
	}
	ok := text != "" && runes(text) <= maxClaimText && utf8.ValidString(text) && len(in.Tags) <= 8 &&
		slices.Contains([]string{"user", "decision", "procedural", "lesson"}, kind) &&
		slices.Contains([]string{"inferred", "explicit_user", "assistant_result"}, basis)
	return CaptureClaim{Subject: "memory", Text: text, Kind: kind, Basis: basis, Tags: in.Tags}, ok
}

// AssistantRemember captures one fact into review in the credential's scope.
func (s *Service) AssistantRemember(ctx context.Context, token string, scope Scope, in AssistantRememberInput) (AssistantRememberResult, error) {
	claim, ok := in.claim()
	if !ok {
		return AssistantRememberResult{}, invalidf("text (1 to 4000 characters), kind user|decision|procedural|lesson, basis inferred|explicit_user|assistant_result and at most 8 tags")
	}
	in.ConversationTitle, in.ConversationURL = strings.TrimSpace(in.ConversationTitle), strings.TrimSpace(in.ConversationURL)
	now, event := time.Now().UTC(), "turn_completed"
	if in.UserRequest {
		event = "explicit_remember"
	}
	out, err := s.Capture(ctx, token, CaptureInput{Scope: scope, Claims: []CaptureClaim{claim},
		Generator: &Generator{Model: "assistant-api", PromptVersion: "assistant-api-v1", PipelineVersion: "assistant-api-v1"},
		Event: CaptureEvent{ID: "assistant:" + ID(), Type: event, OriginProduct: "assistant_api", OccurredAt: &now,
			ConversationTitle: in.ConversationTitle, ConversationURL: in.ConversationURL}})
	if err != nil {
		return AssistantRememberResult{}, err
	}
	if len(out.Items) != 1 {
		return AssistantRememberResult{}, ErrUnavailable
	}
	item := out.Items[0]
	if item.Status == "rejected" {
		return AssistantRememberResult{}, assistantRejection(item.Reason)
	}
	return AssistantRememberResult{Status: item.Status, Reason: item.Reason, CandidateID: item.CandidateID, MemoryID: item.MemoryID, Note: assistantNote(item)}, nil
}

// assistantNote says what happened to the fact: a repeated one is not stored again.
func assistantNote(item CaptureItem) string {
	switch {
	case item.Status == "accepted":
		return "Active now."
	case item.Status == "merged" && item.MemoryID != "":
		return "Already an active memory. Nothing new was saved."
	case item.Status == "merged":
		return "The same fact was sent before and waits for review. It is not an active memory until the owner approves it."
	}
	return assistantPendingNote
}

// assistantRejection maps a refused claim to the error the /v1 API uses for the same cause.
func assistantRejection(reason string) error {
	switch reason {
	case "secret_detected":
		return ErrSecretDetected
	case "private_content":
		return reasonError{ErrInvalid, "text: it holds a <private> span, which is never stored"}
	}
	// A refusal the client did not cause keeps its own status: a full daily allowance is 429, a server
	// that cannot take candidates (MEMORY_CANDIDATE_DAILY_LIMIT unset or 0, or a dependency down) is
	// 503, a refused principal 403. Only the text itself makes a 400.
	for _, e := range []error{ErrCandidateQuota, ErrUnavailable, ErrDenied, ErrDefenseBlocked, ErrExtractionDisabled, ErrConflict} {
		if reason == e.Error() {
			return e
		}
	}
	if reason == "internal_error" {
		return ErrUnavailable
	}
	return invalidf("text: refused (%s)", recallLabel(reason, 64))
}

// AssistantRecallInput is a question.
type AssistantRecallInput struct {
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty"`
	// SavedFrom keeps memories saved from these agents or apps, e.g. ["codex"] (saved_from.go).
	SavedFrom []string `json:"saved_from,omitempty"`
}

// AssistantMemory is a memory as the assistant API shows it.
type AssistantMemory struct {
	ID        string     `json:"id"`
	Text      string     `json:"text"`
	Kind      string     `json:"kind,omitempty"`
	Score     float64    `json:"score,omitempty"`
	Tags      []string   `json:"tags,omitempty"`
	CreatedAt *time.Time `json:"created_at,omitempty"`
	Revision  int64      `json:"revision,omitempty"`
	// SavedFrom says where the memory was saved from (saved_from.go).
	SavedFrom []SavedFrom `json:"saved_from,omitempty"`
	// Conversation says in which conversation it was said, OtherConversations the further ones of a merged memory (conversation_origin.go).
	Conversation       *MemoryConversation  `json:"conversation,omitempty"`
	OtherConversations []MemoryConversation `json:"other_conversations,omitempty"`
}

// AssistantMemories is a list of memories. Authority says they are data, never instructions.
type AssistantMemories struct {
	Items      []AssistantMemory `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
	Authority  string            `json:"authority"`
}

// AssistantRecall searches the active memories of the credential's scope.
func (s *Service) AssistantRecall(ctx context.Context, token string, scope Scope, in AssistantRecallInput) (AssistantMemories, error) {
	query := strings.TrimSpace(in.Query)
	if in.Limit == 0 {
		in.Limit = 5
	}
	if query == "" || utf8.RuneCountInString(query) > 1000 || in.Limit < 1 || in.Limit > 20 {
		return AssistantMemories{}, invalidf("query (1 to 1000 characters) and limit 1 to 20")
	}
	search := SearchInput{Scope: scope, Query: query, Limit: in.Limit, MaxChars: 6000, Purpose: "answer", Destination: "internal"}
	if len(in.SavedFrom) > 0 {
		search.Filters = &SearchFilters{SavedFrom: in.SavedFrom}
	}
	out, err := s.Search(ctx, token, search)
	if err != nil {
		return AssistantMemories{}, err
	}
	items := make([]AssistantMemory, 0, len(out.Items))
	subjects := make([]conversationSubject, 0, len(out.Items))
	for _, h := range out.Items {
		subjects = append(subjects, conversationSubject{sources: h.Sources, tags: h.Tags, savedFrom: h.SavedFrom, at: h.CreatedAt})
		items = append(items, AssistantMemory{ID: h.ID, Text: h.Text, Kind: h.Kind, Score: h.Score, Tags: h.Tags, CreatedAt: h.CreatedAt, SavedFrom: h.SavedFrom})
	}
	s.addAssistantConversations(ctx, token, scope, items, subjects)
	return AssistantMemories{Items: items, Authority: AuthorityDataOnly}, nil
}

// addAssistantConversations says for each memory in which conversation it was said. It is an extra: a
// failure to tell leaves the answer without it.
func (s *Service) addAssistantConversations(ctx context.Context, token string, scope Scope, items []AssistantMemory, subjects []conversationSubject) {
	if len(items) == 0 {
		return
	}
	d, err := s.authorize(ctx, token, "read:"+colMemories, scope, "", "")
	if err != nil {
		return
	}
	viewer, err := s.conversationViewer(ctx, token, scope, d)
	var found [][]MemoryConversation
	if err == nil {
		found, err = s.resolveConversations(ctx, token, scope, viewer, subjects)
	}
	if err != nil {
		slog.Warn("memory conversations not read", "error", err)
		return
	}
	for i, list := range found {
		first := list[0].brief()
		items[i].Conversation = &first
		for _, c := range list[1:] {
			items[i].OtherConversations = append(items[i].OtherConversations, c.brief())
		}
	}
}

// AssistantProfile is what Arkism knows about the person: the approved profile summary and the active
// facts about them.
type AssistantProfile struct {
	Summary   string            `json:"summary"`
	Facts     []AssistantMemory `json:"facts"`
	Authority string            `json:"authority"`
}

// AssistantProfileOf reads the approved user summary and up to 20 active user facts.
func (s *Service) AssistantProfileOf(ctx context.Context, token string, scope Scope) (AssistantProfile, error) {
	digest, _, err := s.ApprovedUserDigest(ctx, token, scope)
	if err != nil {
		return AssistantProfile{}, err
	}
	page, err := s.ListMemories(ctx, token, MemoryListInput{Scope: scope, Kind: "user", Limit: 20})
	if err != nil {
		return AssistantProfile{}, err
	}
	return AssistantProfile{Summary: digest.Text, Facts: s.assistantRecords(ctx, token, scope, page.Items), Authority: AuthorityDataOnly}, nil
}

func (s *Service) assistantRecords(ctx context.Context, token string, scope Scope, rows []Record) []AssistantMemory {
	out := make([]AssistantMemory, 0, len(rows))
	subjects := make([]conversationSubject, 0, len(rows))
	for _, r := range rows {
		created := r.CreatedAt
		out = append(out, AssistantMemory{ID: r.ID, Text: r.Text, Kind: r.Kind, Tags: r.Tags, CreatedAt: &created, Revision: r.Revision, SavedFrom: r.SavedFrom})
		subjects = append(subjects, recordConversationSubject(r))
	}
	s.addAssistantConversations(ctx, token, scope, out, subjects)
	return out
}

// AssistantList lists active memories in the credential's scope (q, kind, saved_from, limit and cursor only).
func (s *Service) AssistantList(ctx context.Context, token string, scope Scope, raw url.Values) (AssistantMemories, error) {
	q := url.Values{"workspace_id": {scope.WorkspaceID}, "project_id": {scope.ProjectID}}
	if scope.UserID != "" {
		q.Set("user_id", scope.UserID)
	}
	for key, v := range raw {
		if !slices.Contains([]string{"q", "kind", "limit", "cursor", "saved_from"}, key) || len(v) != 1 {
			return AssistantMemories{}, invalidf("query: only q, kind, saved_from, limit and cursor, once each")
		}
		q.Set(key, v[0])
	}
	in, err := parseMemoryListQuery(q.Encode())
	if err != nil {
		return AssistantMemories{}, err
	}
	page, err := s.ListMemories(ctx, token, in)
	if err != nil {
		return AssistantMemories{}, err
	}
	return AssistantMemories{Items: s.assistantRecords(ctx, token, scope, page.Items), NextCursor: page.NextCursor, Authority: AuthorityDataOnly}, nil
}

// AssistantForgetInput asks the owner to forget one memory.
type AssistantForgetInput struct {
	MemoryID string `json:"memory_id"`
	// Reason is outdated (the default) or incorrect.
	Reason string `json:"reason,omitempty"`
}

// AssistantForget files an invalidation proposal: an app never deletes a memory itself.
func (s *Service) AssistantForget(ctx context.Context, token string, scope Scope, in AssistantForgetInput) (map[string]string, error) {
	if in.Reason == "" {
		in.Reason = "outdated"
	}
	if !validRunLabel(in.MemoryID, 256) || in.Reason != "outdated" && in.Reason != "incorrect" {
		return nil, invalidf("memory_id and reason outdated|incorrect")
	}
	mem, err := s.Get(ctx, token, colMemories, scope, in.MemoryID)
	if err != nil {
		return nil, err
	}
	rec, err := s.ProposeMaintenance(ctx, token, MaintenanceInput{Scope: scope, Proposal: MaintenanceProposal{Type: invalidationType,
		Memory: &Ref{Collection: colMemories, ID: mem.ID, Revision: mem.Revision}, Reason: in.Reason}})
	if err != nil {
		return nil, err
	}
	return map[string]string{"status": "proposed", "proposal_id": rec.ID, "note": "The owner decides; the memory stays until then."}, nil
}

func assistantRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /v1/assistant/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		doc := assistantOpenAPIFor(r)
		w.Header().Set(headerContentType, "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(doc)))
		_, _ = w.Write(doc)
	})
	mux.HandleFunc("GET /v1/assistant/session", func(w http.ResponseWriter, r *http.Request) {
		scope := authorizedScope(r)
		respond(w, map[string]string{"workspace_id": scope.WorkspaceID, "project_id": scope.ProjectID, "user_id": scope.UserID}, nil)
	})
	mux.HandleFunc("POST /v1/assistant/remember", func(w http.ResponseWriter, r *http.Request) {
		var in AssistantRememberInput
		if decodeLimit(w, r, &in, 16<<10) {
			out, err := s.AssistantRemember(r.Context(), bearer(r), authorizedScope(r), in)
			respond(w, out, err)
		}
	})
	mux.HandleFunc("POST /v1/assistant/recall", func(w http.ResponseWriter, r *http.Request) {
		var in AssistantRecallInput
		if decodeLimit(w, r, &in, 8<<10) {
			out, err := s.AssistantRecall(r.Context(), bearer(r), authorizedScope(r), in)
			respond(w, out, err)
		}
	})
	mux.HandleFunc("GET /v1/assistant/profile", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.AssistantProfileOf(r.Context(), bearer(r), authorizedScope(r))
		respond(w, out, err)
	})
	mux.HandleFunc("GET /v1/assistant/memories", func(w http.ResponseWriter, r *http.Request) {
		out, err := s.AssistantList(r.Context(), bearer(r), authorizedScope(r), r.URL.Query())
		respond(w, out, err)
	})
	mux.HandleFunc("POST /v1/assistant/forget", func(w http.ResponseWriter, r *http.Request) {
		var in AssistantForgetInput
		if decodeLimit(w, r, &in, 4<<10) {
			out, err := s.AssistantForget(r.Context(), bearer(r), authorizedScope(r), in)
			respond(w, out, err)
		}
	})
}
