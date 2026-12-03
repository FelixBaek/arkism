package skills

import (
	"reflect"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestRecallVisibleAmbiguity(t *testing.T) {
	for _, tc := range []struct {
		query, a, b string
		want        bool
	}{
		{"온실 야간 관람", "온실 오전 관람", "온실 오후 관람", true},
		{"visita nocturna", "visita matinal", "visita diurna", true},
		{"visita matinal", "visita matinal", "visita diurna", false},
		{"visita nocturna", "visita matinal", "nocturna", false},
		{"visita nocturna", "afternoon tour", "morning tour", false},
		{"visita nocturna", "visita nocturna jueves", "visita nocturna viernes", false},
		{"visita nocturna", "visita", "visita", false},
	} {
		input := []any{
			map[string]any{"id": "a", "text": tc.a, "tags": []any{"glasshouse", "morning"}},
			map[string]any{"id": "b", "text": tc.b, "tags": []any{"glasshouse", "afternoon"}},
		}
		hits, err := recallShape(input)
		if err != nil {
			t.Fatal(err)
		}
		before, err := recallShape(input)
		if err != nil {
			t.Fatal(err)
		}
		var out host.Obj
		addRecallTagEvidence(&out, hits, tc.query, nil, false)
		if (objGet(out, "tag_evidence_note") == recallTiedTagNote) != tc.want || !reflect.DeepEqual(before, hits) {
			t.Fatalf("%+v: %v", tc, out)
		}
		input = append(input, map[string]any{"id": "c", "text": tc.query})
		hits, err = recallShape(input)
		if err != nil {
			t.Fatal(err)
		}
		if indistinctRecallCases(hits, tc.query) {
			t.Fatal("third result covers query")
		}
	}
	if alternativeLabels([]string{"one", "two"}, []string{"one", "two", "three"}) {
		t.Fatal("subset of labels")
	}
}

func TestRecallExactLookupAdvice(t *testing.T) {
	tags := []any{"야간", "glasshouse"}
	search, err := recallSearchOptions(map[string]any{"tags": tags, "tags_match": "all_strict"})
	if err != nil {
		t.Fatal(err)
	}
	tail := recallTail(true, nil, search, nil)
	hint, ok := objGet(tail, "tag_lookup").(host.Obj)
	if !ok || objGet(tail, "result") != host.NoRelatedMemory || objGet(hint, "tool") != "browse_memory" {
		t.Fatal(tail)
	}
	args := objGet(hint, "arguments").(host.Obj)
	if !reflect.DeepEqual(objGet(args, "tags_all"), tags) || objGet(args, "kind") != "memories" {
		t.Fatal(args)
	}
	for _, out := range []host.Obj{recallTail(false, nil, search, nil), recallTail(true, "id", search, nil)} {
		if objGet(out, "tag_lookup") != nil {
			t.Fatal(out)
		}
	}
	for _, opts := range []map[string]any{
		nil, {"budget_tokens": 300, "filters": search["filters"]},
		{"filters": map[string]any{"tags": tags, "tags_match": "all"}},
		{"filters": map[string]any{"tags": tags, "tags_match": "all_strict", "kind": "fact"}},
		{"filters": map[string]any{"tags": []any{"capture"}, "tags_match": "all_strict"}},
	} {
		if objGet(recallTail(true, nil, opts, nil), "tag_lookup") != nil {
			t.Fatal(opts)
		}
	}
}
