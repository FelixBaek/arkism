package skills

import (
	"slices"
	"testing"

	"github.com/FelixBaek/arkism/internal/host"
)

func TestRecallTagEvidence(t *testing.T) {
	for _, tt := range []struct{ query, label string }{
		{"Does the DAY PASS work at South Pier?", "day pass"},
		{"남쪽 부두 Day Pass 사용 가능?", "day pass"},
		{"Do day passes work here?", ""},
		{"Is “day pass” accepted at South Pier?", "day pass"},
		{"남쪽 부두에서 「Day Pass」 사용 가능?", "day pass"},
		{"Does 'day pass' work at 'North Pier'?", ""},
		{"“DAY PASS”?", ""},
		{"‘DAY PASS’?", ""},
		{"Does a 'weekday pass' work at South Pier?", ""},
		{"하루 이용권은 어디서 사용해?", ""},
		{"day pass?", ""},
		{"day pass at East Pier?", ""},
		{"session:private at West Pier?", ""},
	} {
		hits, err := recallShape([]any{
			map[string]any{"id": "n", "tags": []any{"day pass", "North Pier", "session:private"}},
			map[string]any{"id": "e", "tags": []any{"day pass", "East Pier"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		out := host.Obj{{Key: "memories", Value: hits}}
		addRecallTagEvidence(&out, hits, tt.query, nil, false)
		if (objGet(out, "tag_evidence_note") != nil) != (tt.label != "") {
			t.Fatalf("%s: %v", tt.query, out)
		}
		for i, v := range objGet(out, "memories").([]any) {
			row := v.(host.Obj)
			if objGet(row, "id") != []string{"n", "e"}[i] || len(objGet(row, "tags").([]string)) != 2 {
				t.Fatal(row)
			}
			tags, _ := objGet(row, "literal_query_tags").([]string)
			if tt.label != "" && !slices.Equal(tags, []string{tt.label}) || tt.label == "" && len(tags) > 0 {
				t.Fatal(row)
			}
		}
	}
}

func TestRecallTagEvidenceExcludedPaths(t *testing.T) {
	for _, tt := range []struct {
		search   map[string]any
		anchored bool
	}{
		{nil, true}, {map[string]any{"budget_tokens": 100}, false}, {map[string]any{"filters": map[string]any{"tags_match": "all_strict"}}, false},
	} {
		hits := []any{host.Obj{{Key: "tags", Value: []string{"student", "locker"}}}}
		var out host.Obj
		addRecallTagEvidence(&out, hits, "student tram fare", tt.search, tt.anchored)
		if len(out) != 0 || len(hits[0].(host.Obj)) != 1 {
			t.Fatal(out, hits)
		}
	}
}

func TestRecallTagEvidenceNeverCombinesRows(t *testing.T) {
	hits := []any{
		host.Obj{{Key: "tags", Value: []string{"dock", "morning"}}},
		host.Obj{{Key: "tags", Value: []string{"park", "evening"}}},
		host.Obj{{Key: "id", Value: "untagged"}},
	}
	var out host.Obj
	addRecallTagEvidence(&out, hits, "dock evening", nil, false)
	if objGet(out, "tag_evidence_note") == nil {
		t.Fatal("labels on different records are separate evidence")
	}
	for i, want := range []string{"dock", "evening"} {
		got, _ := objGet(hits[i].(host.Obj), "literal_query_tags").([]string)
		if !slices.Equal(got, []string{want}) {
			t.Fatal(got)
		}
	}
	if len(hits[2].(host.Obj)) != 1 {
		t.Fatal(hits[2])
	}
}
