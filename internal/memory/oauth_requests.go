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
//   - Anyone can open the page, so requests are few per address and in total, and in a full room the
//     network that holds the most makes place. A request the owner did not start is one to refuse; the app
//     says so, and the number is how the owner tells them apart.
//   - Where several people may allow connections, a request that names no space is nobody's yet. The app
//     then does not show its number: whoever allows it types the number from their own page. Refusing
//     stays open to all of them, because it only makes the assistant start again.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"fmt"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	oauthWaitingMax  = 30 // open requests in all; a new one is then answered on the page only
	oauthWaitingEach = 3  // open requests of one address; the oldest makes room
	oauthNumberTries = 5  // wrong numbers one person may type for one request
)

var errOAuthNumber = invalidf("number: not the one on the connection page")

// OAuthConnectRequest is one assistant waiting for the owner's answer, as the app shows it. The name is
// what the assistant calls itself; the address the answer is sent to is what tells who it is.
type OAuthConnectRequest struct {
	ID           string    `json:"id"`
	Number       string    `json:"number"` // also on the consent page, for the owner to compare; empty when it has to be typed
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
// Number is needed to approve a request whose number the list left out.
type OAuthConnectDecisionInput struct {
	Scope    Scope  `json:"scope"`
	Decision string `json:"decision"`
	Access   string `json:"access,omitempty"`
	Number   string `json:"number,omitempty"`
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
	space   Scope          // where it was answered
	tries   map[string]int // wrong numbers by person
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
	var waits []*oauthWaiting // an answered request only waits for its page and takes no place
	numbers := map[string]bool{}
	for _, w := range m.live(now) {
		numbers[w.Number] = true
		if w.state <= oauthAnswers {
			waits = append(waits, w)
		}
	}
	leaves, ok := oauthRoomFor(waits, address, named != Scope{})
	if !ok {
		return ""
	}
	if leaves != nil {
		delete(m.items, leaves.ID)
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

// oauthRoomFor picks the request that makes place for a new one from address, nil when there is place;
// false when there is none. In a full room the network that would hold the most gives its oldest, so whoever
// opens many pages pushes out their own. When every network holds one, a request that names a space, which
// the owner sees only with that space open, makes place for one that does not. waits is oldest first.
func oauthRoomFor(waits []*oauthWaiting, address string, named bool) (*oauthWaiting, bool) {
	same, held, from := 0, map[string]int{}, oauthNetwork(address)
	for _, w := range waits {
		held[oauthNetwork(w.address)]++
		if w.address == address {
			same++
		}
	}
	oldest := func(match func(*oauthWaiting) bool) (*oauthWaiting, bool) {
		i := slices.IndexFunc(waits, func(w *oauthWaiting) bool { return w.state == oauthWaits && match(w) })
		if i < 0 {
			return nil, false
		}
		return waits[i], true
	}
	if same >= oauthWaitingEach {
		return oldest(func(w *oauthWaiting) bool { return w.address == address })
	}
	if len(waits) < oauthWaitingMax {
		return nil, true
	}
	most, n := from, held[from]+1
	for _, w := range waits {
		if network := oauthNetwork(w.address); held[network] > n {
			most, n = network, held[network]
		}
	}
	if n > 1 {
		return oldest(func(w *oauthWaiting) bool { return oauthNetwork(w.address) == most })
	}
	return oldest(func(w *oauthWaiting) bool { return !named && w.WorkspaceID != "" })
}

// oauthNetwork is the network of a client address (oauthClientAddress), what one renter usually gets
// whole: /24, or /48 for IPv6.
func oauthNetwork(address string) string {
	bits := 48
	p, err := netip.ParsePrefix(address) // an IPv6 client is counted by its /64
	if err != nil {
		a, err := netip.ParseAddr(address)
		if err != nil {
			return address
		}
		p, bits = netip.PrefixFrom(a, a.BitLen()), 24
	}
	network, _ := p.Addr().Prefix(bits)
	return network.String()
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

// list is what who can answer with scope open. With typed the numbers to be typed are left out.
func (m *oauthWaitingRoom) list(scope Scope, who string, typed bool, now time.Time) []OAuthConnectRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []OAuthConnectRequest{}
	for _, w := range m.live(now) {
		if w.state != oauthWaits || !w.inSpace(scope) || w.tries[who] >= oauthNumberTries {
			continue
		}
		item := w.OAuthConnectRequest
		if typed && w.WorkspaceID == "" {
			item.Number = ""
		}
		out = append(out, item)
	}
	return out
}

// claim holds a waiting request for one answer; a second answer finds none. With typed the person must
// have sent the number of a request that names no space.
func (m *oauthWaitingRoom) claim(id string, scope Scope, who, number string, typed bool, now time.Time) (oauthRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.items[id]
	if w == nil || w.state != oauthWaits || !now.Before(w.ends) || !w.inSpace(scope) || w.tries[who] >= oauthNumberTries {
		return oauthRequest{}, ErrNotFound
	}
	if typed && w.WorkspaceID == "" && strings.ReplaceAll(number, " ", "") != strings.ReplaceAll(w.Number, " ", "") {
		if w.tries == nil {
			w.tries = map[string]int{}
		}
		w.tries[who]++
		return oauthRequest{}, errOAuthNumber
	}
	w.state, w.space = oauthAnswers, scope
	return w.req, nil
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
	if cookie, err := r.Cookie(oauthCookie(id, "", 0).Name); err == nil {
		nonce = cookie.Value
	}
	if r.URL.Query().Get("poll") != "" {
		answer := map[string]string{"state": "ended"}
		if found, ok := o.waiting.look(id, nonce, now); ok {
			answer["state"] = "answered"
			if found.state < oauthApproved {
				answer["state"] = "waiting"
			}
			if found.state == oauthApproved { // the page names the space before it goes on
				answer["space"] = found.space.WorkspaceID + " / " + found.space.ProjectID
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, answer)
		return
	}
	found, ok := o.waiting.collect(id, nonce, now)
	if !ok {
		oauthPage(w, http.StatusBadRequest, consentView{Text: t, Problem: t.Expired})
		return
	}
	switch found.state {
	case oauthApproved:
		o.spendConsent(w, id)
		o.redirectCode(w, r, found.req, found.code)
	case oauthDenied:
		o.spendConsent(w, id)
		o.redirectError(w, r, found.req.RedirectURI, found.req.State, "access_denied")
	default:
		o.consentForm(w, http.StatusOK, t, OAuthClient{ID: found.req.ClientID, Name: found.ClientName}, found.req, consentInput{scope: oauthDefaultSpace(Scope{WorkspaceID: found.WorkspaceID, ProjectID: found.ProjectID})}, "")
	}
}

func oauthPerson(ctx context.Context) string {
	if a, ok := ctx.Value(httpActorKey{}).(*httpActor); ok {
		return a.principal
	}
	return ""
}

func (s *Service) oauthListRequests(w http.ResponseWriter, r *http.Request, o *OAuthServer, store OAuthStore) {
	typed, err := store.OAuthSharedApproval(ContextWithPostgresToken(r.Context(), bearer(r)))
	if err != nil {
		respond(w, nil, err)
		return
	}
	items := o.waiting.list(projectScope(scopeQuery(r)), oauthPerson(r.Context()), typed, o.now())
	respond(w, OAuthConnectRequestList{Items: items, Authority: AuthorityDataOnly}, nil)
}

func (in *OAuthConnectDecisionInput) valid() bool {
	return validScope(projectScope(in.Scope)) && (in.Decision == oauthDecisionApprove || in.Decision == oauthDecisionDeny) &&
		(in.Access == "" || in.Access == "read" || in.Access == "write") && len(in.Number) <= 16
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
	o, scope, who, typed := s.OAuth, projectScope(in.Scope), oauthPerson(ctx), false
	out := OAuthConnectDecisionResult{ID: id, Decision: in.Decision}
	var err error
	if in.Decision == oauthDecisionApprove {
		if typed, err = store.OAuthSharedApproval(ContextWithPostgresToken(ctx, token)); err != nil {
			return out, err
		}
	}
	req, err := o.waiting.claim(id, scope, who, in.Number, typed, o.now())
	if err != nil {
		return out, err
	}
	if in.Decision == oauthDecisionDeny {
		o.waiting.settle(id, oauthDenied, "", o.now())
		s.oauthAudit(ctx, token, OAuthGrant{ID: "client:" + req.ClientID, WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID}, who, "oauth:deny")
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
