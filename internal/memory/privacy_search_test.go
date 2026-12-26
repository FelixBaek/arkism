package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

func mustPhrase(t *testing.T, q string) privacyPhrase {
	t.Helper()
	p, err := newPrivacyPhrase(q)
	if err != nil {
		t.Fatalf("%q: %v", q, err)
	}
	return p
}

// A store the search does not read must have a reason, or a person is told that their name is nowhere while it is there.
func TestPrivacySearchReadsEveryStoreOrSaysWhyNot(t *testing.T) {
	stores := slices.Clone(Collections)
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no source files", err)
	}
	named := regexp.MustCompile(`\bcol[A-Z]\w*\s*=\s*"([a-z_]+)"`)
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range named.FindAllSubmatch(raw, -1) {
			stores = append(stores, string(m[1]))
		}
	}
	if len(stores) < len(Collections)+40 {
		t.Fatalf("found only %d stores", len(stores))
	}
	for _, store := range stores {
		if slices.Contains(privacyStores, store) == (privacyNotSearched[store] != "") {
			t.Errorf("%s: search it (privacyStores) or say why not (privacyNotSearched)", store)
		}
	}
	for _, store := range privacyErasableStores {
		if !slices.Contains(privacyStores, store) {
			t.Errorf("%s can be erased but is not searched", store)
		}
	}
	once := slices.Clone(privacyStores)
	if slices.Sort(once); len(slices.Compact(once)) != len(privacyStores) {
		t.Error("a store is searched twice")
	}
}

func TestPrivacyPhraseIsCheckedAndKeepsItsForms(t *testing.T) {
	for _, q := range []string{"", " ", "a", " a ", "a\nb", "a\x00b", strings.Repeat("a", 257), "\xff\xfe\xfd"} {
		if _, err := newPrivacyPhrase(q); err == nil {
			t.Errorf("%q was taken", q)
		}
	}
	if p := mustPhrase(t, " Kim "); !slices.Equal(p.forms, []string{"kim"}) {
		t.Errorf("forms = %q", p.forms)
	}
	if p := mustPhrase(t, "홍길동"); len(p.forms) != 2 {
		t.Errorf("a Korean name has a composed and a decomposed form: %q", p.forms)
	}
	if p := mustPhrase(t, `C:\Users\"kim"`); p.quoted[0] != `c:\\users\\\"kim\"` {
		t.Errorf("quoted = %q", p.quoted)
	}
}

func TestPrivacyPhraseInADocument(t *testing.T) {
	for _, c := range []struct {
		q, doc string
		want   bool
	}{
		{"hollis marrow", `{"text":"About Hollis MARROW"}`, true},
		{"José", `{"text":"JOSÉ wrote"}`, true},
		{norm.NFD.String("José"), `{"text":"José wrote"}`, true},
		{"José", `{"text":"` + norm.NFD.String("José") + ` wrote"}`, true},
		{"홍길동", `{"a":{"b":[{"c":"홍길동 님"}]}}`, true},
		{"홍길동", `{"text":"\ud64d\uae38\ub3d9"}`, true},
		{`say "hi"`, `{"text":"they say \"hi\" to all"}`, true},
		{"hollis", `{"text":"nobody"}`, false},
		{"hollis", `not json hollis`, false},
		// JSON in a text, once and twice quoted, and beside the same letters written plainly
		{"홍길동", `{"text":"{\"name\":\"\\ud64d\\uae38\\ub3d9\"}"}`, true},
		{"홍길동", `{"text":"{\"raw\":\"{\\\"name\\\":\\\"\\\\ud64d\\\\uae38\\\\ub3d9\\\"}\"}"}`, true},
		{"иван", `{"text":"{\"name\":\"\\u0418\\u0432\\u0430\\u043d\"}"}`, true},
		{"홍길동", `{"text":"\\ud64d and nothing more"}`, false},
		// ids, accounts and checksums only tell which record it is
		{"hollis", `{"_id":"hollis-1","created_by":"team:hollis","kind":"hollis","source_id":"hollis","scope":{"user_id":"team:hollis"}}`, false},
		{"abcd", `{"content_hash":"0123456789abcdef0123456789abcdef"}`, false},
		{"abcde", `{"text":"0123456789abcdef0123456789abcdef and more"}`, true},
		// an object below such a key is read all the same
		{"hollis", `{"kind":{"text":"hollis"}}`, true},
	} {
		if _, _, got := mustPhrase(t, c.q).inDoc([]byte(c.doc)); got != c.want {
			t.Errorf("%q in %s = %v", c.q, c.doc, got)
		}
	}
}

// A short Latin name is part of too many words, so only the word itself counts. A longer one inside a word is found but
// marked, and the passage shows the place that says it best.
func TestPrivacyPhraseStandsAlone(t *testing.T) {
	for _, c := range []struct {
		q, text       string
		said, partial bool
		passage       string
	}{
		{"Ann", "We cannot plan the annual channel.", false, false, ""},
		{"Ann", "The annual plan. Ann signs it.", true, false, "The annual plan. Ann signs it."},
		{"Ann", "ann@example.com", true, false, "ann@example.com"},
		{"42", "Room 1428", false, false, ""},
		{"Kim", "Kimchi, and KIM's tea", true, false, "Kimchi, and KIM's tea"},
		{"Marie", "Mariella called", true, true, "Mariella called"},
		{"Marie", "Mariella met\n\n Marie", true, false, "Mariella met Marie"},
		{"Marie", "Rosemarie-Anne", true, true, "Rosemarie-Anne"},
		{"José", "Josélito", true, true, "Josélito"},
		{"Иван", "Иванов", true, true, "Иванов"},
		// what follows a Korean name is written onto it
		{"김철수", "김철수가 왔어요", true, false, "김철수가 왔어요"},
		{"kim", "김kim님", true, false, "김kim님"},
		{"Marie", strings.Repeat("before ", 40) + "Marie" + strings.Repeat(" after", 40), true, false,
			"…"},
	} {
		p := mustPhrase(t, c.q)
		doc, _ := json.Marshal(map[string]any{"text": c.text})
		text, place, said := p.inDoc(doc)
		if said != c.said || place.partial != c.partial {
			t.Errorf("%q in %q: said %v, partial %v", c.q, c.text, said, place.partial)
			continue
		}
		if !said {
			continue
		}
		if got := p.passage(text, place); !strings.HasPrefix(got, c.passage) || len([]rune(got)) > passageBefore+passageAfter+len([]rune(c.q))+2 || !strings.Contains(strings.ToLower(got), strings.ToLower(c.q)) {
			t.Errorf("%q in %q shows %q", c.q, c.text, got)
		}
	}
	// a word of its own in any field goes before a longer word in another
	if _, place, said := mustPhrase(t, "Marie").inDoc([]byte(`{"a":"Mariella","b":["x","Marie"],"c":"Mariella"}`)); !said || place.partial {
		t.Error("the better place was not taken")
	}
	secret := "gh" + "p_" + strings.Repeat("a1B2", 9)
	p := mustPhrase(t, "Marie")
	text := "Marie uses " + secret
	if place, _ := p.find(text); strings.Contains(p.passage(text, place), secret[:12]) {
		t.Error("the passage shows a secret")
	}
}

func TestPrivacyPhraseInAConversationFile(t *testing.T) {
	quoted := func(text string) string { return strings.ReplaceAll(text, `\`, `\\`) }
	hong := `\ud64d\uae38\ub3d9`
	for _, c := range []struct {
		q, part string
		inJSON  bool
		want    bool
	}{
		{"Hollis Marrow", `{"content":"write to HOLLIS marrow"}`, true, true},
		{"홍길동", `{"content":"홍길동"}`, true, true},
		{"홍길동", `{"content":"` + norm.NFD.String("홍길동") + `"}`, true, true},
		{"홍길동", `{"content":"` + hong + `"}`, true, true},
		{"홍길동", `{"content":"{\"x\":\"` + quoted(hong) + `\"}"}`, true, true},
		{"홍길동", `{"content":"` + quoted(quoted(hong)) + `"}`, true, true},
		{"😀 fan", `{"content":"\ud83d\ude00 fan"}`, true, true},
		{`say "hi"`, `{"content":"they say \"hi\""}`, true, true},
		// a short Latin word turns up by chance in ids and pictures, so it has to stand alone
		{"kim", `{"content":"Kim, tea?"}`, true, true},
		{"kim", `{"content":"\nkim\t"}`, true, true},
		{"kim", `{"data":"aGkimQ=="}`, true, false},
		{"kim", `{"id":"toolu_kim42"}`, true, false},
		{"kim", `kimono kim`, true, true},
		{"kimo", `kimono`, true, false},
		{"kimon", `kimono`, true, true},
		{"kim", "\x01kim\x02", false, true},
		// the n of \n is no letter of a name
		{"nora", `{"content":"line\nora et labora"}`, true, false},
		{"nora", `{"content":"line\\nora"}`, true, true},
		{"nora", `C:\nora`, false, true},
		{"nolan", `{"content":"line\nolan and nolan"}`, true, true},
	} {
		if got, _ := mustPhrase(t, c.q).inFile([]byte(c.part), c.inJSON); got != c.want {
			t.Errorf("%q in %s = %v", c.q, c.part, got)
		}
	}
}

func TestPrivacyPhraseInsideAWordOfAConversationFile(t *testing.T) {
	for part, want := range map[string]bool{
		`{"content":"Mariella"}`:           true,
		`{"content":"Mariella and Marie"}`: false,
		`{"content":"a\nMarie"}`:           false, // the n belongs to the end of the line
		`{"content":"MARIE,"}`:             false,
	} {
		if said, partial := mustPhrase(t, "marie").inFile([]byte(part), true); !said || partial != want {
			t.Errorf("%s: said %v, partial %v", part, said, partial)
		}
	}
}

// Every way to cut a file in two finds a phrase that lies on the border, because the end of a part is read again.
func TestPrivacyPhraseOnTheBorderOfTwoParts(t *testing.T) {
	escaped := func(q string) string { // as JSON inside JSON inside JSON writes it
		var out strings.Builder
		for _, r := range q {
			fmt.Fprintf(&out, `\\\\u%04x`, r)
		}
		return out.String()
	}
	for _, q := range []string{"Hollis Marrow", "홍길동", norm.NFD.String("홍길동"), "Иван Петров"} {
		p := mustPhrase(t, q)
		for _, said := range []string{q, strings.ToUpper(q), escaped(norm.NFC.String(q))} {
			file := []byte(`{"content":"` + strings.Repeat("x", 300) + said + strings.Repeat("y", 300) + `"}`)
			for cut := range file {
				first, second := file[:cut], file[cut:]
				kept := first[max(0, len(first)-p.overlap()):]
				before, _ := p.inFile(first, true)
				after, _ := p.inFile(slices.Concat(kept, second), true)
				if !before && !after {
					t.Fatalf("%q was lost by a cut at %d", said, cut)
				}
			}
		}
	}
}

func TestPrivacySearchCursorIsBoundToItsSearch(t *testing.T) {
	at := privacySearchMark{Binding: "b", Store: privacyStores[3], privacyKey: privacyKey{UserID: "u", ID: "i"}, Open: "c", Part: 4}
	got, err := decodePrivacyMark(at.encode(), "b")
	if err != nil || got != at {
		t.Fatalf("mark = %+v %v", got, err)
	}
	if first, err := decodePrivacyMark("", "b"); err != nil || first.Store != privacyStores[0] || first.privacyKey != (privacyKey{}) {
		t.Fatalf("the first mark = %+v %v", first, err)
	}
	for name, bad := range map[string]privacySearchMark{
		"another search":  {Binding: "other", Store: privacyStores[0]},
		"unknown store":   {Binding: "b", Store: "audit_events"},
		"a negative part": {Binding: "b", Store: privacyStores[0], Part: -1},
		"too many rows":   {Binding: "b", Store: privacyStores[0], Rows: privacySearchRows + 1},
	} {
		if _, err := decodePrivacyMark(bad.encode(), "b"); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	for _, cursor := range []string{"x", "!!", at.encode() + "A", strings.Repeat("A", 5000)} {
		if _, err := decodePrivacyMark(cursor, "b"); err == nil {
			t.Errorf("cursor %.20q was taken", cursor)
		}
	}
}

// privacyContractRepo reads the rows of the fake store as Postgres does, for a space of a few records.
type privacyContractRepo struct{ *fakeRepo }

func (r privacyContractRepo) PrivacyRows(_ context.Context, q privacyRowsQuery) ([]privacyRow, privacyKey, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rows := []privacyRow{}
	for _, rec := range r.store[q.Store] {
		if q.IDs != nil && !slices.Contains(q.IDs, rec.ID) {
			continue
		}
		doc, err := storeMarshal(rec)
		if err != nil {
			return nil, privacyKey{}, 0, err
		}
		rows = append(rows, privacyRow{privacyKey{rec.Scope.UserID, rec.Scope.AgentID, rec.ID}, rec, doc})
	}
	return rows, privacyKey{}, len(rows), nil
}

func (r privacyContractRepo) PrivacyErasureOf(context.Context, Scope, Ref) (string, error) {
	return privacyPurgingDerived, nil
}

// privacyHTTPContractResponses records the answers of the two personal data routes: a memory and its candidate are
// found; one that is gone counts as erased, one that this store cannot delete says why.
func privacyHTTPContractResponses(t *testing.T) []apiContractCase {
	t.Helper()
	f := newFixture(t)
	kept := f.activeMemory("Quokka Lindgren chairs the review", "chair")
	f.svc.Repo = privacyContractRepo{f.repo}
	f.auth.actors[f.human].verbs["db"] = true
	c := &contractHTTP{t: t, f: f, scope: scopeA, seen: map[string]bool{}}
	answer := func(op string, body, out any) {
		t.Helper()
		raw, err := json.Marshal(c.call(op, "", body, nil))
		if err == nil {
			err = json.Unmarshal(raw, out)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var found PrivacySearchOutput
	answer("POST /v1/privacy/search", PrivacySearchInput{Scope: scopeA, Query: "quokka lindgren"}, &found)
	if len(found.Items) != 2 || found.Next != "" {
		t.Fatalf("search = %+v", found)
	}
	item := PrivacyRecord{Collection: colMemories, ID: kept.ID, UserID: scopeA.UserID, AgentID: scopeA.AgentID}
	gone := item
	gone.ID = "gone"
	var erased PrivacyEraseOutput
	answer("POST /v1/privacy/erase", PrivacyEraseInput{Scope: scopeA, Query: "quokka lindgren", Items: []PrivacyRecord{item, gone}}, &erased)
	if erased.Erased != 1 || len(erased.Failed) != 1 || erased.Failed[0].PrivacyRecord != item {
		t.Fatalf("erase = %+v", erased)
	}
	return c.cases
}
