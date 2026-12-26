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
		// ids, accounts and checksums only tell which record it is
		{"hollis", `{"_id":"hollis-1","created_by":"team:hollis","kind":"hollis","source_id":"hollis","scope":{"user_id":"team:hollis"}}`, false},
		{"abcd", `{"content_hash":"0123456789abcdef0123456789abcdef"}`, false},
		{"abcd", `{"text":"0123456789abcdef0123456789abcdef and more"}`, true},
		// an object below such a key is read all the same
		{"hollis", `{"kind":{"text":"hollis"}}`, true},
	} {
		if got := mustPhrase(t, c.q).inDoc([]byte(c.doc)); got != c.want {
			t.Errorf("%q in %s = %v", c.q, c.doc, got)
		}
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
		if got := mustPhrase(t, c.q).inFile([]byte(c.part), c.inJSON); got != c.want {
			t.Errorf("%q in %s = %v", c.q, c.part, got)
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
				if !p.inFile(first, true) && !p.inFile(slices.Concat(kept, second), true) {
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
