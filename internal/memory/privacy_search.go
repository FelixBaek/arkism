package memory

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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
// SearchPersonalData reads every store of a space that holds words and names the records that say the phrase, never
// their text. It follows the rule for whole spaces (space_levels.go): the shared level and the caller's own, everyone's
// for an administrator. One answer looks at a bounded part and hands over a cursor, so a space of any size is read to
// its end. ErasePersonalData (privacy_erase.go) takes the records found.

const (
	// Two stores with tables of their own.
	storeEntities        = "entities"
	storeRetrievalTraces = "retrieval_traces"

	privacySearchRows          = 1000 // rows one step looks at
	privacySearchConversations = 20   // conversations one step looks at
	privacySearchItems         = 500  // found records after which an answer hands over
	privacySearchBytes         = 32 << 20
	privacySearchTime          = 3 * time.Second
)

// privacyNotSearched are the stores the search leaves out, and why. Accounts, API keys and connected apps have tables
// outside these stores and are not searched either.
var privacyNotSearched = map[string]string{
	"audit_events":            "who did what to which record, by id",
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
	colWebhooks, colConnectors, colCrewVersions, colLLMRequests, storeEntities, storeRetrievalTraces, colSessionArchives),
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
	Erasable bool `json:"erasable"`
}

type PrivacySearchOutput struct {
	Items      []PrivacyFinding `json:"items"`
	Next       string           `json:"next_cursor,omitempty"`
	Store      string           `json:"store,omitempty"` // where the next answer goes on
	Covers     string           `json:"covers"`          // own or everyone
	Erasing    int              `json:"erasing"`         // records that say the phrase and are out of use until their erasure ends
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
	Store  string
	Space  Scope
	Users  []string // nil: every level
	IDs    []string // nil: every row
	After  privacyKey
	Phrase privacyPhrase
	Limit  int
}

type privacySearchStore interface {
	// PrivacyRows looks at the next rows of a store and returns the ones that may say the phrase, the last key it
	// looked at and how many rows that were.
	PrivacyRows(ctx context.Context, q privacyRowsQuery) ([]privacyRow, privacyKey, int, error)
}

// privacyPhrase is what a person looks for, in lower case: with its letters composed and decomposed (NFC and NFD), and
// also as JSON writes them.
type privacyPhrase struct {
	forms, quoted []string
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
	return p, nil
}

func (p privacyPhrase) inText(text string) bool {
	text = strings.ToLower(text)
	return slices.ContainsFunc(p.forms, func(form string) bool { return strings.Contains(text, form) })
}

// inFile reports whether a part of a conversation file says the phrase. Such files are full of ids, checksums and encoded
// pictures, in which a short Latin word or number turns up by chance: one of up to four characters must stand alone.
func (p privacyPhrase) inFile(part []byte, inJSON bool) bool {
	text := strings.ToLower(string(unescaped(part)))
	word := func(i int) bool {
		return i >= 0 && i < len(text) && (text[i] >= 'a' && text[i] <= 'z' || text[i] >= '0' && text[i] <= '9') && !(inJSON && inEscape(text, i))
	}
	for _, form := range slices.Concat(p.forms, p.quoted) {
		alone := len(form) <= 4 && utf8.RuneCountInString(form) == len(form)
		for at := 0; at < len(text); at++ {
			i := strings.Index(text[at:], form)
			if i < 0 {
				break
			}
			at += i
			if !(inJSON && inEscape(text, at)) && !(alone && (word(at-1) || word(at+len(form)))) {
				return true
			}
		}
	}
	return false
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

// inDoc reports whether a stored document says the phrase in anything but the ids, accounts and checksums that only
// tell which record it is: a search for a person must not find everything that person ever saved.
func (p privacyPhrase) inDoc(doc []byte) bool {
	var v any
	return json.Unmarshal(doc, &v) == nil && p.inValue(v)
}

var machineID = regexp.MustCompile(`^[0-9a-f-]{32,}$`)

func (p privacyPhrase) inValue(v any) bool {
	switch v := v.(type) {
	case string:
		return !machineID.MatchString(v) && p.inText(v)
	case []any:
		return slices.ContainsFunc(v, p.inValue)
	case map[string]any:
		for key, inner := range v {
			if _, object := inner.(map[string]any); (object || !privacyLabelKey(key)) && p.inValue(inner) {
				return true
			}
		}
	}
	return false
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
}

func decodePrivacyMark(cursor, binding string) (privacySearchMark, error) {
	at := privacySearchMark{Binding: binding, Store: privacyStores[0]}
	if cursor == "" {
		return at, nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	at = privacySearchMark{}
	if len(cursor) > 4096 || err != nil || json.Unmarshal(raw, &at) != nil || structuredText(at) != string(raw) ||
		at.Binding != binding || !slices.Contains(privacyStores, at.Store) || at.Part < 0 {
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
	read   int // conversation bytes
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
	w := &privacyWalk{s: s, rows: rows, token: token, scope: in.Scope, users: []string{"", in.Scope.UserID, d.PrincipalID}, phrase: phrase, out: &out, until: until}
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
	limit := privacySearchRows
	if w.at.Store == colSessionArchives {
		limit = privacySearchConversations
	}
	rows, last, seen, err := w.rows.PrivacyRows(ctx, privacyRowsQuery{Store: w.at.Store, Space: w.scope, Users: w.users, After: w.at.privacyKey, Phrase: w.phrase, Limit: limit})
	if err != nil || seen == 0 {
		return true, err
	}
	if _, err := w.s.authorize(ctx, w.token, privacyReadAction(w.at.Store), w.scope, "", ""); err != nil {
		w.out.Denied = append(w.out.Denied, w.at.Store)
		return true, ctx.Err()
	}
	for _, row := range rows {
		said, paused, err := w.says(ctx, row)
		if err != nil || paused {
			return false, err
		}
		if said && row.rec.PrivacyQuarantined {
			w.out.Erasing++
		} else if said {
			w.out.Items = append(w.out.Items, PrivacyFinding{Erasable: privacyErasable(w.at.Store, row.rec),
				PrivacyRecord: PrivacyRecord{Collection: w.at.Store, ID: row.ID, UserID: row.UserID, AgentID: row.AgentID}})
		}
		w.at.privacyKey, w.at.Open, w.at.Part = row.privacyKey, "", 0
		if w.spent() {
			return false, nil
		}
	}
	w.at.privacyKey = last
	return seen < limit, nil
}

// says reports whether a row says the phrase, or that the answer is full before a conversation was read to its end.
func (w *privacyWalk) says(ctx context.Context, row privacyRow) (said, paused bool, err error) {
	switch {
	case row.doc == nil:
		w.out.Unreadable++
		return false, false, nil
	case row.rec.ContentErased && w.at.Store != colWikiPages:
		return false, false, nil // what is left of it only tells which record it was
	case w.phrase.inDoc(row.doc):
		return true, false, nil
	case w.at.Store != colSessionArchives || !isSessionArchiveHeader(row.rec):
		return false, false, nil
	}
	return w.inConversation(ctx, row)
}

// inConversation reads the kept original of a conversation. The text its record shows is a short extract, without what
// tools answered. A call reads at least two parts, so a conversation of any length comes to its end.
func (w *privacyWalk) inConversation(ctx context.Context, row privacyRow) (said, paused bool, err error) {
	from := 0
	if w.at.Open == row.ID {
		from = w.at.Part
	}
	file := row.rec.SessionArchive
	reader := newArchiveLineReader(w.s, ctx, row.rec, ArchiveMessageRef{})
	var before []byte
	for i := from; i < len(file.Chunks); i++ {
		if i > from+1 && w.spent() {
			w.at.Open, w.at.Part = row.ID, i-1 // read once more, for a phrase on the border
			return false, true, nil
		}
		part, err := reader.chunk(i)
		if err != nil {
			if ctx.Err() != nil {
				return false, false, ctx.Err()
			}
			w.out.Unreadable++
			return false, false, nil
		}
		w.read += len(part)
		part = append(before, part...)
		if w.phrase.inFile(part, file.Format != "sqlite_snapshot") {
			return true, false, nil
		}
		before = slices.Clone(part[max(0, len(part)-w.phrase.overlap()):])
	}
	return false, false, nil
}
