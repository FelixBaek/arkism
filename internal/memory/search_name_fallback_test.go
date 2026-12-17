package memory

import (
	"reflect"
	"slices"
	"testing"
)

func TestSearchQueryNames(t *testing.T) {
	for q, want := range map[string][]string{
		"When are Atlas deployments scheduled?": {"atlas"},
		"Why was CI slow before?":               {"ci"},
		"Do I prefer Vim keybindings or Emacs?": {"vim", "emacs"},
		"postgres 테이블에 인덱스를 무중단으로 추가하는 마이그레이션": {"postgres"},
		"roll out k8s v2":                               {"k8s", "v2"},
		"Atlas encryption key rotation":                 {}, // a capital that opens the sentence is not a name
		"make lint before every push":                   {},
		"What is the name of the mobile design system?": {},
		"파이썬 패키지 매니저는 뭘 써?":                             {},
	} {
		if got := searchQueryNames(q); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %v want %v", q, got, want)
		}
	}
}

// Question words are not topics: "어떤", "얼마나" and "나한테" no longer count toward
// the two concepts a long question must share.
func TestSearchQueryTermsDropKoreanQuestionWords(t *testing.T) {
	for q, gone := range map[string][]string{
		"나한테 어떤 언어로 답변해야 해?":   {"나한테", "어떤"},
		"로그는 어디로 보내고 얼마나 보관해?": {"얼마", "얼마나"},
	} {
		terms := searchQueryTerms(q)
		if slices.ContainsFunc(gone, func(w string) bool { return slices.Contains(terms, w) }) {
			t.Errorf("%q kept a question word: %v", q, terms)
		}
	}
}

// Without the meaning lane, a question whose only shared word is a name still finds the
// memory written in another language; a question with no name stays empty, and beside the
// meaning lane memory recall keeps the two-concept rule.
func TestPostgresKeywordLaneFallsBackToNames(t *testing.T) {
	f := newFixture(t)
	p := isolatedPostgres(t)
	f.svc.Repo = p
	atlas := f.activeMemory("Atlas 배포는 매주 화요일 오전 10시(KST)에 진행한다.")
	f.activeMemory("금요일 오후에는 배포하지 않는다.")
	search := func(q string) []string {
		t.Helper()
		out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: q, Limit: 5, MaxChars: 6000, Modes: []string{"exact", "fts"}})
		if err != nil {
			t.Fatal(q, err)
		}
		ids := []string{}
		for _, it := range out.Items {
			ids = append(ids, it.ID)
		}
		return ids
	}
	if got := search("When are Atlas deployments scheduled?"); !slices.Equal(got, []string{atlas.ID}) {
		t.Fatal("name fallback missed", got)
	}
	for _, q := range []string{"Atlas encryption key rotation", "make lint before every push", "Can we deploy on Friday afternoon?"} {
		if got := search(q); len(got) != 0 {
			t.Fatal("a generic word filled the window", q, got)
		}
	}
	vector := make([]float64, VectorDimension)
	vector[0] = 1
	lists, err := p.SearchCollection(testCtx, colMemories, SearchInput{Scope: scopeA, Query: "When are Atlas deployments scheduled?", Limit: 5, Modes: []string{"fts", "vector"}}, vector, "test-space")
	if err != nil || len(lists[1]) != 0 {
		t.Fatal("hybrid memory recall relaxed the keyword rule", lists, err)
	}
}

// Skill routing: a Korean request naming the tool reaches the English skill by that name.
func TestPostgresSkillRouteFindsNamedTool(t *testing.T) {
	f := newFixture(t)
	f.svc.Repo = isolatedPostgres(t)
	ids := map[string]string{}
	for id, desc := range map[string]string{
		"pg-migration": "Write and review safe PostgreSQL schema migrations with zero downtime on a live Postgres database.",
		"sql-perf":     "Diagnose slow SQL queries with EXPLAIN ANALYZE and index choices.",
	} {
		body := "# " + id + "\n" + desc
		hash := ContentHash(body)
		a := &SkillAnalysis{SkillID: id, Version: hash[:16], ContentHash: hash, Name: id, Description: desc, Problem: desc, UseWhen: []string{desc},
			InputFormat: "요청", OutputFormat: "결과", SuccessCriteria: []string{"지시를 따른다"}, Verification: []string{"결과를 확인한다"},
			SourcePath: "/skills/" + id + "/SKILL.md", SourceFile: "SKILL.md"}
		res, err := f.svc.ImportSkill(testCtx, f.human, ImportSkillInput{Scope: scopeA, SkillID: id, Path: a.SourcePath, Content: body, Analysis: a})
		if err != nil {
			t.Fatal(id, err)
		}
		ids[res.Record.ID] = id
	}
	q := "postgres 테이블에 인덱스를 무중단으로 추가하는 마이그레이션"
	out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: q, Purpose: "skills", Limit: 3, MaxChars: 6000, Modes: []string{"exact", "fts"}, retrievalQuery: skillQueryVariants(q)})
	if err != nil || len(out.Items) == 0 || ids[out.Items[0].ID] != "pg-migration" {
		t.Fatal(out.Items, err)
	}
}
