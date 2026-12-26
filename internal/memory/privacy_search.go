package memory

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Finding a person's data by a phrase, a name or a mail address (the app's 개인정보 지우기).
//
// SearchPersonalData reads every store of a space that holds words and names the records that say the phrase, with the
// words around it: whoever erases them has to see what they are. It follows the rule for whole spaces (space_levels.go): the shared level and the caller's own, everyone's
// for an administrator. One answer looks at a bounded part and hands over a cursor, so a space of any size is read to
// its end. ErasePersonalData (privacy_erase.go) takes the records found.

const (
	// Stores with tables of their own. Relations are what a person or the server noted between two names; the memory
	// behind one takes it along.
	storeEntities        = "entities"
	storeRelations       = "relations"
	storeRetrievalTraces = "retrieval_traces"

	privacySearchRows          = 1000 // rows one step looks at
	privacySearchConversations = 20   // conversations one step looks at
	privacySearchItems         = 500  // found records after which an answer hands over
	privacySearchBytes         = 32 << 20
	privacySearchTime          = 3 * time.Second
	privacySlowStep            = 8 * time.Second
)

// privacyNotSearched are the stores the search leaves out, and why. Accounts, API keys and connected apps have tables
// outside these stores and are not searched either.
//
// The audit log holds words a person typed: the reason of a decision or an answer (up to 500 letters), and the start of
// request bodies where the server was told to keep them. It is most of a large database, has no index on words, and
// nobody may change a row of it; the audit retention takes the words. The app's page and the API name it.
var privacyNotSearched = map[string]string{
	"audit_events":            "who did what to which record and the reason they gave, until the audit retention removes it",
	colProviderUsage:          "counts of model use",
	colBlobs:                  "bytes of the files a space keeps",
	colSessionArchiveChunks:   "read with the conversation they belong to",
	colSessionArchiveSettings: "how long conversations are kept",
	colCodeRepos:              "outline of source code",
	colCodeSymbols:            "outline of source code",
	colCodeEdges:              "outline of source code",
}

// privacyStores is every store the search reads, the kept conversations last because they take longest.
var privacyStores = slices.DeleteFunc(append(slices.Clone(Collections), colWorkCheckpoints, colWorkCheckpointReceipts, colSessionMessages, colSpaceConfigs,
	colWebhooks, colConnectors, colCrewVersions, colLLMRequests, storeEntities, storeRelations, storeRetrievalTraces, colSessionArchives),
	func(store string) bool { return privacyNotSearched[store] != "" })

type PrivacySearchInput struct {
	Scope  Scope  `json:"scope"`
	Query  string `json:"q"`
	Cursor string `json:"cursor,omitempty"`
}

// PrivacyRecord names one record and the level it is kept at.
type PrivacyRecord struct {
	Collection string `json:"collection"`
	ID         string `json:"id"`
	UserID     string `json:"user_id,omitempty"`
	AgentID    string `json:"agent_id,omitempty"`
}

// PrivacyFinding is a record that says the phrase. Erasable: POST /v1/privacy/erase takes it; the others are changed or
// deleted where they are kept.
type PrivacyFinding struct {
	PrivacyRecord
	Erasable bool   `json:"erasable"`
	Partial  bool   `json:"partial,omitempty"` // the phrase only stands inside a longer word
	Passage  string `json:"passage,omitempty"` // the words around the phrase; of a conversation whose file says it, how its extract begins
}

type PrivacySearchOutput struct {
	Items      []PrivacyFinding `json:"items"`
	Next       string           `json:"next_cursor,omitempty"`
	Store      string           `json:"store,omitempty"` // where the next answer goes on
	Covers     string           `json:"covers"`          // own or everyone
	Erasing    int              `json:"erasing"`         // records that say the phrase and are out of use until their erasure ends
	Held       int              `json:"held"`            // records that say the phrase, are out of use and stay because of a legal hold
	Unreadable int              `json:"unreadable"`      // records this server cannot open: sealed with a key it lacks, or damaged
	Denied     []string         `json:"denied"`          // stores that hold something the caller may not read
}

// privacyKey is the place of a row in its store.
type privacyKey struct {
	UserID  string `json:"u,omitempty"`
	AgentID string `json:"a,omitempty"`
	ID      string `json:"i,omitempty"`
}

// privacyRow is a row that may say the phrase, with the document it keeps. One this server cannot open has none.
type privacyRow struct {
	privacyKey
	rec Record
	doc []byte
}

type privacyRowsQuery struct {
	Within time.Duration // give up with errPrivacySlow after this time; 0: never
	Store  string
	Space  Scope
	Users  []string // nil: every level
	IDs    []string // nil: every row
	After  privacyKey
	Phrase privacyPhrase
	Limit  int
}

var errPrivacySlow = errors.New("the rows take too long to read")

type privacySearchStore interface {
	// PrivacyRows looks at the next rows of a store and returns the ones that may say the phrase, the last key it
	// looked at and how many rows that were.
	PrivacyRows(ctx context.Context, q privacyRowsQuery) ([]privacyRow, privacyKey, int, error)
	// PrivacyErasureOf is how far the erasure is that took a record of this level out of use: privacyHeld,
	// privacyFailed when none goes on, or else privacyPurgingDerived.
	PrivacyErasureOf(ctx context.Context, level Scope, ref Ref) (string, error)
}

// privacyPhrase is what a person looks for, in lower case: with its letters composed and decomposed (NFC and NFD), and
// also as JSON writes them. stored is every way the document of a record may write it.
type privacyPhrase struct {
	forms, quoted, stored []string
}

func newPrivacyPhrase(q string) (privacyPhrase, error) {
	q = strings.TrimSpace(q)
	if utf8.RuneCountInString(q) < 2 || len(q) > 256 || !utf8.ValidString(q) || strings.IndexFunc(q, unicode.IsControl) >= 0 {
		return privacyPhrase{}, invalidf("q: two characters to 256 bytes, in one line")
	}
	var p privacyPhrase
	for _, form := range []string{norm.NFC.String(q), norm.NFD.String(q)} {
		if form = strings.ToLower(form); !slices.Contains(p.forms, form) {
			p.forms = append(p.forms, form)
			p.quoted = append(p.quoted, strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(form))
		}
	}
	p.stored = slices.Clone(p.quoted)
	// A text may be JSON itself, such as what a tool answered, with other letters or signs as \uXXXX. The document
	// quotes its backslash, once more for JSON inside JSON. A capital has a number of its own there, so the phrase is
	// also looked for as it was typed.
	for _, form := range slices.Compact(append(slices.Clone(p.forms), norm.NFC.String(q), norm.NFD.String(q))) {
		for _, escaped := range []string{escapedLetters(form, func(r rune) bool { return r >= utf8.RuneSelf }), escapedLetters(form, func(r rune) bool { return strings.ContainsRune("&<>", r) })} {
			if escaped != form {
				p.stored = append(p.stored, strings.ReplaceAll(escaped, "\x00", `\\`), strings.ReplaceAll(escaped, "\x00", `\\\\`))
			}
		}
	}
	return p, nil
}

// escapedLetters writes the letters as JSON may, uXXXX after a NUL that stands for its backslashes.
func escapedLetters(text string, which func(rune) bool) string {
	var out strings.Builder
	for _, r := range text {
		if !which(r) {
			out.WriteRune(r)
			continue
		}
		for _, unit := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&out, "\x00u%04x", unit)
		}
	}
	return out.String()
}

// privacyPlace is where a text says the phrase: how many letters into it, and how many it takes. partial: only inside a
// longer word, such as Ann in planning.
type privacyPlace struct {
	at, len int
	partial bool
}

// privacyAlone is the length up to which a Latin word or number must stand alone: one so short is part of too many words.
const privacyAlone = 4

func aloneOnly(form string) bool {
	return len(form) <= privacyAlone && utf8.RuneCountInString(form) == len(form)
}

// find looks for the phrase in a text: where it stands as words of its own, or else the first longer word that holds it.
func (p privacyPhrase) find(text string) (privacyPlace, bool) {
	low, best, said := strings.ToLower(text), privacyPlace{}, false // a letter stays one letter
	for _, form := range p.forms {
		for from := 0; ; {
			i := strings.Index(low[from:], form)
			if i < 0 {
				break
			}
			i += from
			partial := inLongerWord(low[:i], form, low[i+len(form):])
			if !partial || !said && !aloneOnly(form) {
				best, said = privacyPlace{utf8.RuneCountInString(low[:i]), utf8.RuneCountInString(form), partial}, true
			}
			if !partial {
				return best, true
			}
			_, n := utf8.DecodeRuneInString(low[i:])
			from = i + n
		}
	}
	return best, said
}

// inLongerWord reports whether a letter of a script that puts spaces between words, or a digit, goes on before or after
// form. Korean, Japanese and Chinese join a name and what follows it.
func inLongerWord(before, form, after string) bool {
	wordRune := func(r rune) bool {
		return unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic, unicode.Nd, unicode.Mn)
	}
	first, _ := utf8.DecodeRuneInString(form)
	last, _ := utf8.DecodeLastRuneInString(form)
	left, n := utf8.DecodeLastRuneInString(before)
	right, m := utf8.DecodeRuneInString(after)
	return n > 0 && wordRune(first) && wordRune(left) || m > 0 && wordRune(last) && wordRune(right)
}

const (
	passageBefore, passageAfter = 40, 80       // letters
	passageMargin               = 1000         // letters read around it, so that a secret in it is seen whole
	passageUntold               = "restricted" // sensitivity of what is not shown
)

// passage is the words around the place, without a secret that stands there.
func (p privacyPhrase) passage(text string, place privacyPlace) string {
	letters := []rune(text)
	near := redactSecrets(string(letters[max(0, place.at-passageMargin):min(len(letters), place.at+place.len+passageMargin)]))
	place, said := p.find(near)
	if !said {
		return ""
	}
	letters = []rune(near)
	return cutText(letters, max(0, place.at-passageBefore), place.at+place.len+passageAfter)
}

// cutText is one line of letters from..to, with a sign where more stands.
func cutText(letters []rune, from, to int) string {
	to = min(to, len(letters))
	out := strings.Join(strings.Fields(string(letters[from:to])), " ")
	if from > 0 {
		out = "…" + out
	}
	if to < len(letters) {
		out += "…"
	}
	return out
}

// inFile reports whether a part of a conversation file says the phrase. Such files are full of ids, checksums and encoded
// pictures, in which a short Latin word or number turns up by chance.
func (p privacyPhrase) inFile(part []byte, inJSON bool) (said, partial bool) {
	text := strings.ToLower(string(unescaped(part)))
	word := func(i int) bool {
		return i >= 0 && i < len(text) && (text[i] >= 'a' && text[i] <= 'z' || text[i] >= '0' && text[i] <= '9') && !(inJSON && inEscape(text, i))
	}
	for _, form := range slices.Concat(p.forms, p.quoted) {
		alone := aloneOnly(form)
		for at := 0; at < len(text); at++ {
			i := strings.Index(text[at:], form)
			if i < 0 {
				break
			}
			at += i
			if inJSON && inEscape(text, at) || alone && (word(at-1) || word(at+len(form))) {
				continue
			}
			if before := text[:at]; !inLongerWord(before, form, text[at+len(form):]) || inJSON && at > 0 && inEscape(text, at-1) && !word(at+len(form)) {
				return true, false
			}
			said = true
		}
	}
	return said, said
}

// inEscape reports whether the letter at i belongs to an escape such as \n: it follows an odd number of backslashes.
func inEscape(text string, i int) bool {
	if !strings.ContainsRune("bfnrt", rune(text[i])) {
		return false
	}
	before := text[:i]
	return (len(before)-len(strings.TrimRight(before, `\`)))%2 == 1
}

// unescaped turns the \uXXXX of JSON text into the letters they stand for, however often the text was quoted.
func unescaped(b []byte) []byte {
	if !bytes.Contains(b, []byte(`\u`)) {
		return b
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		if b[i] != '\\' {
			out = append(out, b[i])
			i++
			continue
		}
		r, n := escapedRune(b[i:])
		if r < 0 {
			out = append(out, b[i:i+n]...)
		} else {
			if low, m := escapedRune(b[i+n:]); utf16.DecodeRune(r, low) != utf8.RuneError {
				r, n = utf16.DecodeRune(r, low), n+m
			}
			out = utf8.AppendRune(out, r)
		}
		i += n
	}
	return out
}

// escapedRune reads a \uXXXX, quoted any number of times, at the start of b and its length. Without one it is -1 and the
// number of backslashes.
func escapedRune(b []byte) (rune, int) {
	n := len(b) - len(bytes.TrimLeft(b, `\`))
	if n == 0 || len(b) < n+5 || b[n] != 'u' {
		return -1, n
	}
	v, err := strconv.ParseUint(string(b[n+1:n+5]), 16, 16)
	if err != nil {
		return -1, n
	}
	return rune(v), n + 5
}

// overlap is how much of one part of a file is read again with the next, so that a phrase on the border is found: a
// letter may be written as \uXXXX, and quoted.
func (p privacyPhrase) overlap() int {
	return 16 * len(p.forms[len(p.forms)-1])
}

// inDoc finds the text of a stored document that says the phrase, one where it stands alone before any other. It leaves
// out the ids, accounts and checksums that only tell which record it is: a search for a person must not find everything
// that person ever saved.
func (p privacyPhrase) inDoc(doc []byte) (text string, place privacyPlace, said bool) {
	var v any
	if json.Unmarshal(doc, &v) == nil {
		p.inValue(v, func(in string, at privacyPlace) bool {
			if !said || !at.partial {
				text, place, said = in, at, true
			}
			return at.partial
		})
	}
	return text, place, said
}

var machineID = regexp.MustCompile(`^[0-9a-f-]{32,}$`)

// inValue gives found every text that says the phrase, until it wants no more; false then.
func (p privacyPhrase) inValue(v any, found func(string, privacyPlace) bool) bool {
	switch v := v.(type) {
	case string:
		if machineID.MatchString(v) {
			return true
		}
		place, said := p.find(v)
		if (!said || place.partial) && strings.Contains(v, `\u`) { // JSON in a text
			plain := string(unescaped([]byte(v)))
			if at, again := p.find(plain); again {
				v, place, said = plain, at, true
			}
		}
		return !said || found(v, place)
	case []any:
		return !slices.ContainsFunc(v, func(inner any) bool { return !p.inValue(inner, found) })
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if _, object := v[key].(map[string]any); (object || !privacyLabelKey(key)) && !p.inValue(v[key], found) {
				return false
			}
		}
	}
	return true
}

func privacyLabelKey(key string) bool {
	switch key {
	case "_id", "id", "by", "actor", "kind", "status", "cipher", "box":
		return true
	}
	return strings.HasPrefix(key, "$") || slices.ContainsFunc([]string{"_id", "_ids", "_by", "_type"}, func(end string) bool { return strings.HasSuffix(key, end) })
}

// privacySearchMark is where the next answer goes on: after a row of a store, and inside a conversation that was not
// read to its end.
type privacySearchMark struct {
	Binding string `json:"b"`
	Store   string `json:"s"`
	privacyKey
	Open string `json:"o,omitempty"` // the conversation being read
	Part int    `json:"p,omitempty"`
	Half bool   `json:"h,omitempty"` // what was read of it says the phrase inside a longer word
	Rows int    `json:"n,omitempty"` // how many rows a step looks at, when more took too long
}

func decodePrivacyMark(cursor, binding string) (privacySearchMark, error) {
	at := privacySearchMark{Binding: binding, Store: privacyStores[0]}
	if cursor == "" {
		return at, nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	at = privacySearchMark{}
	if len(cursor) > 4096 || err != nil || json.Unmarshal(raw, &at) != nil || structuredText(at) != string(raw) ||
		at.Binding != binding || !slices.Contains(privacyStores, at.Store) || at.Part < 0 || at.Rows < 0 || at.Rows > privacySearchRows {
		return at, errPageCursor
	}
	return at, nil
}

func (at privacySearchMark) encode() string {
	return base64.RawURLEncoding.EncodeToString([]byte(structuredText(at)))
}

// privacyReadAction is the right to read what a store holds.
func privacyReadAction(store string) string {
	switch store {
	case colSessionArchives:
		return "read:session_archive_raw"
	case storeRetrievalTraces:
		return "read:" + colRouting
	case storeRelations:
		return "read:" + colMemories
	}
	return "read:" + store
}

// privacyPerson checks that a person asks, and one who may erase what they find.
func (s *Service) privacyPerson(ctx context.Context, token string, scope Scope) (Decision, error) {
	d, err := s.authorize(ctx, token, "delete:sources", scope, "", "")
	if err == nil && d.Role != roleHuman {
		err = ErrDenied
	}
	return d, err
}

// privacyWalk fills one answer.
type privacyWalk struct {
	s      *Service
	rows   privacySearchStore
	token  string
	scope  Scope
	users  []string // nil: every level
	phrase privacyPhrase
	at     privacySearchMark
	out    *PrivacySearchOutput
	until  time.Time
	slow   time.Duration // a step that takes longer looks at fewer rows
	read   int           // conversation bytes
}

func (w *privacyWalk) spent() bool {
	return len(w.out.Items) >= privacySearchItems || w.read >= privacySearchBytes || time.Now().After(w.until)
}

// SearchPersonalData names the records of a space that say a phrase.
func (s *Service) SearchPersonalData(ctx context.Context, token string, in PrivacySearchInput) (PrivacySearchOutput, error) {
	return s.searchPersonalData(ctx, token, in, time.Now().Add(privacySearchTime))
}

// searchPersonalData gives one answer, which hands over when until has passed.
func (s *Service) searchPersonalData(ctx context.Context, token string, in PrivacySearchInput, until time.Time) (PrivacySearchOutput, error) {
	out := PrivacySearchOutput{Items: []PrivacyFinding{}, Denied: []string{}, Covers: spaceCoversOwn}
	phrase, err := newPrivacyPhrase(in.Query)
	if err != nil {
		return out, err
	}
	d, err := s.privacyPerson(ctx, token, in.Scope)
	if err != nil {
		return out, err
	}
	// Row security hides every row from an account without db:read, and nothing would be found.
	if _, err := s.authorize(ctx, token, "db:read", in.Scope, "", ""); err != nil {
		return out, err
	}
	rows, ok := s.Repo.(privacySearchStore)
	if !ok {
		return out, ErrUnavailable
	}
	w := &privacyWalk{s: s, rows: rows, token: token, scope: in.Scope, users: []string{"", in.Scope.UserID, d.PrincipalID}, phrase: phrase, out: &out, until: until, slow: privacySlowStep}
	if s.authorizeAllUsers(ctx, token, "read:memories", in.Scope) == nil {
		w.users, out.Covers = nil, spaceCoversEveryone
	}
	binding := ContentHash(strings.Join([]string{structuredText(in.Scope), d.PrincipalID, out.Covers, strings.Join(phrase.forms, "\n")}, "\x00"))
	if w.at, err = decodePrivacyMark(in.Cursor, binding); err != nil {
		return out, err
	}
	if in.Cursor == "" {
		if err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			return audit(ctx, tx, in.Scope, d.PrincipalID, "privacy:search", "personal_data")
		}); err != nil {
			return out, err
		}
	}
	return out, w.walk(ctx)
}

// walk goes on from the cursor until the last store is read or the answer is full.
func (w *privacyWalk) walk(ctx context.Context) error {
	for {
		done, err := w.step(ctx)
		if err != nil {
			return err
		}
		if done {
			next := slices.Index(privacyStores, w.at.Store) + 1
			if next == len(privacyStores) {
				return nil
			}
			w.at = privacySearchMark{Binding: w.at.Binding, Store: privacyStores[next]}
		}
		if w.spent() {
			w.out.Next, w.out.Store = w.at.encode(), w.at.Store
			return nil
		}
	}
}

// step looks at the next rows of the cursor's store and moves the cursor past them. done: nothing of the store is left.
func (w *privacyWalk) step(ctx context.Context) (done bool, err error) {
	rows, last, seen, limit, err := w.look(ctx)
	if err != nil || seen == 0 {
		return true, err
	}
	if _, err := w.s.authorize(ctx, w.token, privacyReadAction(w.at.Store), w.scope, "", ""); err != nil {
		w.out.Denied = append(w.out.Denied, w.at.Store)
		return true, ctx.Err()
	}
	for _, row := range rows {
		found, paused, err := w.says(ctx, row)
		if err != nil || paused {
			return false, err
		}
		if found != nil {
			if err := w.keep(ctx, row, *found); err != nil {
				return false, err
			}
		}
		w.at.privacyKey, w.at.Open, w.at.Part, w.at.Half = row.privacyKey, "", 0, false
		if w.spent() {
			return false, nil
		}
	}
	w.at.privacyKey = last
	return seen < limit, nil
}

// look reads the next rows of the cursor's store. When they take too long, because much text or many other people's
// rows lie between, it asks for fewer, and the cursor keeps that number: every answer gets further.
func (w *privacyWalk) look(ctx context.Context) (rows []privacyRow, last privacyKey, seen, limit int, err error) {
	limit = privacySearchRows
	if w.at.Store == colSessionArchives {
		limit = privacySearchConversations
	}
	if w.at.Rows > 0 {
		limit = min(limit, w.at.Rows)
	}
	for {
		q := privacyRowsQuery{Store: w.at.Store, Space: w.scope, Users: w.users, After: w.at.privacyKey, Phrase: w.phrase, Limit: limit}
		if limit > 1 {
			q.Within = w.slow
		}
		rows, last, seen, err = w.rows.PrivacyRows(ctx, q)
		if !errors.Is(err, errPrivacySlow) || limit == 1 {
			return rows, last, seen, limit, err
		}
		limit = max(1, limit/10)
		w.at.Rows = limit
	}
}

// keep adds a record that says the phrase to the answer. One that is out of use is not chosen again while its erasure
// goes on or a legal hold keeps it; when the erasure failed, its words are still there and it can be erased again.
func (w *privacyWalk) keep(ctx context.Context, row privacyRow, found PrivacyFinding) error {
	found.PrivacyRecord = PrivacyRecord{Collection: w.at.Store, ID: row.ID, UserID: row.UserID, AgentID: row.AgentID}
	found.Erasable = privacyErasable(w.at.Store, row.rec)
	if row.rec.PrivacyQuarantined {
		level := Scope{WorkspaceID: w.scope.WorkspaceID, ProjectID: w.scope.ProjectID, UserID: row.UserID, AgentID: row.AgentID}
		state, err := w.rows.PrivacyErasureOf(ctx, level, Ref{Collection: w.at.Store, ID: row.ID})
		switch {
		case err != nil:
			return err
		case state == privacyHeld:
			w.out.Held++
			return nil
		case state != privacyFailed:
			w.out.Erasing++
			return nil
		}
	}
	w.out.Items = append(w.out.Items, found)
	return nil
}

// says tells how a row says the phrase, nil when it does not, or that the answer is full before a conversation was read
// to its end.
func (w *privacyWalk) says(ctx context.Context, row privacyRow) (found *PrivacyFinding, paused bool, err error) {
	switch {
	case row.doc == nil:
		w.out.Unreadable++
		return nil, false, nil
	case row.rec.ContentErased && w.at.Store != colWikiPages:
		return nil, false, nil // what is left of it only tells which record it was
	}
	if text, place, said := w.phrase.inDoc(row.doc); said {
		found = &PrivacyFinding{Partial: place.partial}
		if row.rec.Sensitivity != passageUntold {
			found.Passage = w.phrase.passage(text, place)
		}
		return found, false, nil
	}
	if w.at.Store != colSessionArchives || !isSessionArchiveHeader(row.rec) {
		return nil, false, nil
	}
	said, partial, paused, err := w.inConversation(ctx, row)
	if said {
		letters := []rune(redactSecrets(row.rec.Text))
		found = &PrivacyFinding{Partial: partial, Passage: cutText(letters, 0, passageBefore+passageAfter)}
	}
	return found, paused, err
}

// inConversation reads the kept original of a conversation. The text its record shows is a short extract, without what
// tools answered. A call reads at least two parts, so a conversation of any length comes to its end.
func (w *privacyWalk) inConversation(ctx context.Context, row privacyRow) (said, partial, paused bool, err error) {
	from := 0
	if w.at.Open == row.ID {
		from, said = w.at.Part, w.at.Half
	}
	file := row.rec.SessionArchive
	reader := newArchiveLineReader(w.s, ctx, row.rec, ArchiveMessageRef{})
	var before []byte
	for i := from; i < len(file.Chunks); i++ {
		if i > from+1 && w.spent() {
			w.at.Open, w.at.Part, w.at.Half = row.ID, i-1, said // read once more, for a phrase on the border
			return false, false, true, nil
		}
		part, err := reader.chunk(i)
		if err != nil {
			if ctx.Err() != nil {
				return false, false, false, ctx.Err()
			}
			w.out.Unreadable++
			return said, said, false, nil
		}
		w.read += len(part)
		part = append(before, part...)
		here, inside := w.phrase.inFile(part, file.Format != "sqlite_snapshot")
		if here && !inside {
			return true, false, false, nil
		}
		said = said || here
		before = slices.Clone(part[max(0, len(part)-w.phrase.overlap()):])
	}
	return said, said, false, nil
}
