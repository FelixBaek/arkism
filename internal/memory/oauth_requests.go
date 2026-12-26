package memory

// Answering a connection request in the app. The consent page is on the public address, where the owner
// has nothing to prove who they are with but the owner token. So the page opens a request with a short
// number and waits; the app, where the owner is signed in on the private network, lists the request, shows
// the same number and sends 허용 or 거절. The page then takes the answer to the assistant.
//
//   - A request lives in this process only, for ten minutes, and is answered and collected once. It holds
//     the validated authorization request (client, redirect URI, PKCE challenge, resource, access), and
//     none of it can be changed afterwards.
//   - Only the browser that opened the page can collect the answer: it holds the page's cookie. The id in
//     the address is worth nothing without it.
//   - The answer goes through the same database function as the token form (oauth_issue_code), so only a
//     human principal who may manage connections in the space, and holds what it hands out, can allow one.
//   - Anyone can open the page, so requests are few per address and in total. A request the owner did not
//     start is one to refuse; the app says so, and the number is how the owner tells them apart.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	oauthWaitingMax  = 30 // open requests in all; a new one is then answered on the page only
	oauthWaitingEach = 3  // open requests of one address; the oldest makes room
)

// OAuthConnectRequest is one assistant waiting for the owner's answer, as the app shows it. The name is
// what the assistant calls itself; the address the answer is sent to is what tells who it is.
type OAuthConnectRequest struct {
	ID           string    `json:"id"`
	Number       string    `json:"number"` // also on the consent page, for the owner to compare
	ClientName   string    `json:"client_name"`
	RedirectHost string    `json:"redirect_host"`
	RedirectURI  string    `json:"redirect_uri"`
	Loopback     bool      `json:"loopback"`     // the answer goes to a program on the computer that asked
	Access       string    `json:"access"`       // the most it asked for: read or write
	WorkspaceID  string    `json:"workspace_id"` // set when the assistant's address named a space, else empty
	ProjectID    string    `json:"project_id"`
	CreatedAt    time.Time `json:"created_at"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// OAuthConnectRequestList is what waits for the owner of one space, oldest first.
type OAuthConnectRequestList struct {
	Items     []OAuthConnectRequest `json:"items"`
	Authority string                `json:"authority"`
}

// OAuthConnectDecisionInput is the owner's answer. Access is what an approval allows, read when empty.
type OAuthConnectDecisionInput struct {
	Scope    Scope  `json:"scope"`
	Decision string `json:"decision"`
	Access   string `json:"access,omitempty"`
}

// OAuthConnectDecisionResult repeats what was decided.
type OAuthConnectDecisionResult struct {
	ID       string `json:"id"`
	Decision string `json:"decision"`
	Access   string `json:"access,omitempty"`
}

const (
	oauthDecisionApprove = "approve"
	oauthDecisionDeny    = "deny"
)

type oauthWaitingState int

const (
	oauthWaits    oauthWaitingState = iota
	oauthAnswers                    // an answer is being stored
	oauthApproved                   // the code waits for the page
	oauthDenied
)

type oauthWaiting struct {
	OAuthConnectRequest
	req     oauthRequest
	address string
	nonce   string // the cookie of the browser that opened the page
	state   oauthWaitingState
	code    string
	ends    time.Time
}

// inSpace: a request that names a space is only for that one; any other goes to the space the owner has open.
func (w *oauthWaiting) inSpace(s Scope) bool {
	return w.WorkspaceID == "" || w.WorkspaceID == s.WorkspaceID && w.ProjectID == s.ProjectID
}

// oauthWaitingRoom holds the open requests of this process.
type oauthWaitingRoom struct {
	mu    sync.Mutex
	items map[string]*oauthWaiting
}

// live drops what has ended and returns the rest, oldest first. The caller holds the lock.
func (m *oauthWaitingRoom) live(now time.Time) []*oauthWaiting {
	out := make([]*oauthWaiting, 0, len(m.items))
	for id, w := range m.items {
		if now.Before(w.ends) {
			out = append(out, w)
		} else {
			delete(m.items, id)
		}
	}
	slices.SortFunc(out, func(a, b *oauthWaiting) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// open adds a request and returns its id, "" when no more can wait.
func (m *oauthWaitingRoom) open(client OAuthClient, req oauthRequest, named Scope, address string, now time.Time) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	open := m.live(now)
	var same []*oauthWaiting
	numbers := map[string]bool{}
	for _, w := range open {
		numbers[w.Number] = true
		if w.address == address && w.state == oauthWaits {
			same = append(same, w)
		}
	}
	if len(same) >= oauthWaitingEach {
		delete(m.items, same[0].ID)
	} else if len(open) >= oauthWaitingMax {
		return ""
	}
	number, err := oauthNumber(numbers)
	if err != nil {
		return ""
	}
	id, ends := ID(), now.Add(oauthConsentTTL)
	req.Waiting = id // the page drawn again from here binds the same request
	m.items[id] = &oauthWaiting{req: req, address: address, ends: ends,
		OAuthConnectRequest: OAuthConnectRequest{ID: id, Number: number, ClientName: client.Name, RedirectHost: redirectHost(req.RedirectURI),
			RedirectURI: req.RedirectURI, Loopback: loopbackRedirectHost(req.RedirectURI), Access: req.Access,
			WorkspaceID: named.WorkspaceID, ProjectID: named.ProjectID, CreatedAt: now.UTC(), ExpiresAt: ends.UTC()}}
	return id
}

// oauthNumber is six digits in two groups, unlike any other that waits.
func oauthNumber(taken map[string]bool) (string, error) {
	for {
		n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			return "", ErrUnavailable
		}
		if s := fmt.Sprintf("%03d %03d", n.Int64()/1000, n.Int64()%1000); !taken[s] {
			return s, nil
		}
	}
}

func redirectHost(uri string) string {
	if u, err := url.Parse(uri); err == nil {
		return u.Host
	}
	return uri
}

// bind gives a waiting request the cookie of the page being drawn; false when it no longer waits.
func (m *oauthWaitingRoom) bind(id, nonce string, now time.Time) (OAuthConnectRequest, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.items[id]
	if w == nil || w.state > oauthAnswers || !now.Before(w.ends) {
		return OAuthConnectRequest{}, false
	}
	w.nonce = nonce
	return w.OAuthConnectRequest, true
}

// look is the request of the browser that opened it; false for any other browser and when it has ended.
func (m *oauthWaitingRoom) look(id, nonce string, now time.Time) (oauthWaiting, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.items[id]
	if w == nil || !now.Before(w.ends) || nonce == "" || !hmac.Equal([]byte(w.nonce), []byte(nonce)) {
		return oauthWaiting{}, false
	}
	return *w, true
}

// collect is look that takes an answered request away, so its code leaves here once.
func (m *oauthWaitingRoom) collect(id, nonce string, now time.Time) (oauthWaiting, bool) {
	w, ok := m.look(id, nonce, now)
	if !ok || w.state < oauthApproved {
		return w, ok
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items[id] == nil {
		return oauthWaiting{}, false // another load of the page took it meanwhile
	}
	delete(m.items, id)
	return w, true
}

// drop ends a request the page itself answered: cancelled there, or approved with the token.
func (m *oauthWaitingRoom) drop(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, id)
}

func (m *oauthWaitingRoom) list(scope Scope, now time.Time) []OAuthConnectRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []OAuthConnectRequest{}
	for _, w := range m.live(now) {
		if w.state == oauthWaits && w.inSpace(scope) {
			out = append(out, w.OAuthConnectRequest)
		}
	}
	return out
}

// claim holds a waiting request for one answer; a second answer finds none.
func (m *oauthWaitingRoom) claim(id string, scope Scope, now time.Time) (oauthRequest, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.items[id]
	if w == nil || w.state != oauthWaits || !now.Before(w.ends) || !w.inSpace(scope) {
		return oauthRequest{}, false
	}
	w.state = oauthAnswers
	return w.req, true
}

// settle ends a claim. An answer stays long enough for the page to collect it; oauthWaits gives the
// request back after a failure. false: the page cancelled it meanwhile, and the code is never handed out.
func (m *oauthWaitingRoom) settle(id string, state oauthWaitingState, code string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.items[id]
	if w == nil {
		return false
	}
	w.state, w.code = state, code
	if state != oauthWaits {
		w.ends = now.Add(oauthCodeTTL)
	}
	return true
}

// oauthWaitPage serves the page of an open request again: its script asks with poll=1 whether there is an
// answer, and loads the page once there is one, which sends the browser on to the assistant.
func (s *Service) oauthWaitPage(w http.ResponseWriter, r *http.Request, o *OAuthServer, store OAuthStore, id string) {
	t, now := consentLanguage(r), o.now()
	if !o.poll.allow(r, now) {
		w.Header().Set("Retry-After", "5")
		oauthPage(w, http.StatusTooManyRequests, consentView{Text: t, Problem: t.TooMany})
		return
	}
	nonce := ""
	if cookie, err := r.Cookie(oauthCSRFCookie); err == nil {
		nonce = cookie.Value
	}
	if r.URL.Query().Get("poll") != "" {
		state := "ended"
		if found, ok := o.waiting.look(id, nonce, now); ok {
			state = "answered"
			if found.state < oauthApproved {
				state = "waiting"
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]string{"state": state})
		return
	}
	found, ok := o.waiting.collect(id, nonce, now)
	if !ok {
		oauthPage(w, http.StatusBadRequest, consentView{Text: t, Problem: t.Expired})
		return
	}
	switch found.state {
	case oauthApproved:
		o.spendConsent(w)
		o.redirectCode(w, r, found.req, found.code)
	case oauthDenied:
		o.spendConsent(w)
		o.redirectError(w, r, found.req.RedirectURI, found.req.State, "access_denied")
	default:
		o.consentForm(w, http.StatusOK, t, OAuthClient{ID: found.req.ClientID, Name: found.ClientName}, found.req, consentInput{scope: oauthDefaultSpace(Scope{WorkspaceID: found.WorkspaceID, ProjectID: found.ProjectID})}, "")
	}
}

func (s *Service) oauthListRequests(w http.ResponseWriter, r *http.Request, o *OAuthServer, _ OAuthStore) {
	respond(w, OAuthConnectRequestList{Items: o.waiting.list(projectScope(scopeQuery(r)), o.now()), Authority: AuthorityDataOnly}, nil)
}

func (in *OAuthConnectDecisionInput) valid() bool {
	return validScope(projectScope(in.Scope)) && (in.Decision == oauthDecisionApprove || in.Decision == oauthDecisionDeny) &&
		(in.Access == "" || in.Access == "read" || in.Access == "write")
}

// oauthDecideRequest is the owner's answer from the app. Like oauthOwnerRevoke it decodes first.
func (s *Service) oauthDecideRequest(w http.ResponseWriter, r *http.Request) {
	var in OAuthConnectDecisionInput
	if !decodeLimit(w, r, &in, 4<<10) {
		return
	}
	store, ok := s.oauthStore()
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !in.valid() {
		respond(w, nil, ErrInvalid)
		return
	}
	out, err := s.answerOAuthRequest(r.Context(), store, bearer(r), r.PathValue("id"), in)
	respond(w, out, err)
}

func (s *Service) answerOAuthRequest(ctx context.Context, store OAuthStore, token, id string, in OAuthConnectDecisionInput) (OAuthConnectDecisionResult, error) {
	o, scope := s.OAuth, projectScope(in.Scope)
	out := OAuthConnectDecisionResult{ID: id, Decision: in.Decision}
	req, ok := o.waiting.claim(id, scope, o.now())
	if !ok {
		return out, ErrNotFound
	}
	if in.Decision == oauthDecisionDeny {
		o.waiting.settle(id, oauthDenied, "", o.now())
		actor := ""
		if a, ok := ctx.Value(httpActorKey{}).(*httpActor); ok {
			actor = a.principal
		}
		s.oauthAudit(ctx, token, OAuthGrant{ID: "client:" + req.ClientID, WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID}, actor, "oauth:deny")
		return out, nil
	}
	out.Access = "read"
	if in.Access == "write" && req.Access == "write" { // never more than the assistant asked for
		out.Access = "write"
	}
	code, err := s.issueOAuthCode(ctx, store, consentInput{req: req, token: token, scope: scope, access: out.Access})
	if err != nil {
		o.waiting.settle(id, oauthWaits, "", o.now())
		return out, err
	}
	if !o.waiting.settle(id, oauthApproved, code, o.now()) {
		return out, ErrNotFound
	}
	return out, nil
}
