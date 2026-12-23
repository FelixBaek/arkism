package memory

import (
	"fmt"
	"testing"
)

func TestLookupIdentifier(t *testing.T) {
	for query, want := range map[string]string{
		"HarborQuartz853 표식": "HarborQuartz853", "JasperAster244e0ea187 로드맵 라벨": "JasperAster244e0ea187",
		"HarborQuartz853 말고 다른 표식": "", "한국어로 답해줘": "", "HarborQuartz853 or VioletCairn874610": "", "roadmaps": "",
	} {
		if got := lookupIdentifier(query); got != want {
			t.Errorf("%q: got %q, want %q", query, got, want)
		}
	}
	for text, want := range map[string]bool{"(harborquartz853)": true, "HarborQuartz8531": false, "aHarborQuartz853": false, "other_HarborQuartz853": false} {
		if got := containsLookupIdentifier(text, "HarborQuartz853"); got != want {
			t.Errorf("%q: got %t", text, got)
		}
	}
}
func TestSearchLiteralIdentifier(t *testing.T) {
	f := newFixture(t)
	record := f.activeMemory("The ticket is CraneLeaf724.", "CraneLeaf724")
	if err := f.svc.WorkOnce(testCtx, f.work); err != nil {
		t.Fatal(err)
	}
	f.emb.calls = nil
	for _, tc := range []struct {
		query string
		found bool
	}{
		{"CraneLeaf724 label", true}, {"VioletCairn874610", false}, {"VioletCairn874610 로드맵 라벨", false},
	} {
		out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: tc.query, Purpose: "answer"})
		if err != nil || len(out.Degraded) > 0 || len(f.emb.calls) != 0 {
			t.Fatalf("%s: err=%v degraded=%v embeds=%d", tc.query, err, out.Degraded, len(f.emb.calls))
		}
		if tc.found && (len(out.Items) != 1 || out.Items[0].ID != record.ID) || !tc.found && len(out.Items) != 0 {
			t.Fatalf("%s: found %d records", tc.query, len(out.Items))
		}
	}
	_, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "VioletCairn874610", Modes: []string{"vector"}})
	if err != nil || len(f.emb.calls) != 1 {
		t.Fatal("explicit vector search", err, len(f.emb.calls))
	}
}

func TestQuotedMemorySearch(t *testing.T) {
	t.Run("memory", func(t *testing.T) { testQuotedMemorySearch(t, newFixture(t)) })
	t.Run("postgres", func(t *testing.T) {
		f := newFixture(t)
		f.svc.Repo = isolatedPostgres(t)
		testQuotedMemorySearch(t, f)
	})
}

func testQuotedMemorySearch(t *testing.T, f *fixture) {
	t.Helper()
	right := f.activeMemory("The mark is Copper Pine 815602. 합성 표식은 모래폭포 연두별 87273462. Literal A+B (test). Also C++ and #7.", "first")
	f.activeMemory("The mark is Copper Pine 8156021.", "second")
	korean := f.activeMemory("급여일은 매달 10일이다. 결제 대행사는 토스페이먼츠이고 저장소는 Postgres로 옮긴다. 느린 이유는 N+1 쿼리였다. 한도는 815를 넘지 않고 예산은 20만원이다.", "third")
	for i := 0; i < 12; i++ {
		f.activeMemory(fmt.Sprintf("Copper 815602 Pine distractor %d", i), fmt.Sprintf("other%d", i))
	}
	for _, tc := range []struct {
		query string
		found bool
	}{
		{"\"Copper Pine 815602\"", true}, {"“copper pine 815602”", true},
		{"“모래폭포 연두별 87273462”", true}, {"\"A+B (test)\"", true},
		{"\"A+B\"", true}, {"\"C++\"", true}, {"\"#7\"", true}, {"\"#8\"", false},
		{"\"Copper Pine 815603\"", false}, {"“모래폭포 연두별 87273461”", false},
		{"Copper Pine 815602 label", true}, {"copper pine 815602 MARKER", true},
		{"Copper Pine 815603 표식", false}, {"모래폭포 연두별 87273462 라벨", true},
		{"모래폭포 연두별 87273461 표식", false}, {"Pine 8156020 label", false},
	} {
		before := len(f.emb.calls)
		got, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: tc.query, Limit: 1})
		if err != nil || len(f.emb.calls) != before {
			t.Fatalf("%s: %v, embedding calls %d", tc.query, err, len(f.emb.calls)-before)
		}
		if tc.found && (len(got.Items) != 1 || got.Items[0].ID != right.ID) || !tc.found && len(got.Items) != 0 {
			t.Fatalf("query %q: %d hits", tc.query, len(got.Items))
		}
	}
	for query, found := range map[string]bool{
		`"급여일"`: true, `"토스페이먼츠"`: true, `"postgres"`: true, `"N+1 쿼리"`: true, `"815"`: true,
		`"여일"`: false, `"Postgre"`: false, `"ostgres"`: false, `"81"`: false, `"20"`: false, `"급여일이"`: false,
	} {
		got, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: query, Limit: 1})
		if err != nil || found && (len(got.Items) != 1 || got.Items[0].ID != korean.ID) || !found && len(got.Items) != 0 {
			t.Errorf("query %s: %d hits, %v", query, len(got.Items), err)
		}
	}
	for _, q := range []string{"", "\"\"", "say \"hello\"", "\"one\" or \"two\"", "“unfinished"} {
		if quotedLookup(q) != "" {
			t.Fatal(q)
		}
	}
}

func TestNumberedLabelLeavesOrdinaryRecallAvailable(t *testing.T) {
	for _, q := range []string{"Copper Pine 815602", "find the marker for Copper Pine", "2026 label", "print 1 label", "표식은 뭐였지?", "Silver Maple 781604 or Amber Cedar 418362 label"} {
		in := SearchInput{Query: q}
		in.configureLiteralLookup(colMemories)
		if in.literalPhrase != nil || len(in.Modes) != 0 {
			t.Errorf("unexpected literal lookup for %q", q)
		}
	}
	in := SearchInput{Query: "Copper Pine 815602 label", Modes: []string{"vector"}}
	in.configureLiteralLookup(colMemories)
	if in.literalPhrase != nil || len(in.Modes) != 1 || in.Modes[0] != "vector" {
		t.Fatal("explicit vector search changed")
	}
}
