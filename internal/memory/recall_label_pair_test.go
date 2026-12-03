package memory

import (
	"context"
	"slices"
	"testing"
)

func TestLiteralRecallLabelsQuotedPhrases(t *testing.T) {
	tags := []string{"press pass", "east hall", "session:private"}
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"Does a press pass work in «East Hall»?", []string{"press pass", "east hall"}},
		{"‘PRESS PASS’ available?", []string{"press pass"}},
		{"「press pass」 있나요?", []string{"press pass"}},
		{"Does “press pass” work at 'west hall'?", []string{"press pass"}},
		{"Does “express pass” work in an east hallway?", nil},
		{"Does an unmatched “press pass work?", nil},
		{"Is 'session:private' visible?", nil},
	} {
		if got := LiteralRecallLabels(tc.query, tags); !slices.Equal(got, tc.want) {
			t.Errorf("LiteralRecallLabels(%q) = %v, want %v", tc.query, got, tc.want)
		}
	}
}

func TestRecallLabelPair(t *testing.T) {
	a := Hit{ID: "a", Tags: []string{"dock fee", "resident"}, Reasons: []string{reasonVector}}
	b := Hit{ID: "b", Tags: []string{"dock fee", "방문객", "event:approval"}, Reasons: []string{reasonVector}}
	hits := []Hit{a, b}
	for _, tc := range []struct{ q, want string }{
		{"방문객 Dock Fee?", "b"},
		{"dock fees 방문객", "a"},
		{"dock fee resident 방문객", "a"},
		{"dock fee event:approval", "a"},
		{"dock fee", "a"},
		{"방문객", "a"},
	} {
		got := preferLabelPair(tc.q, hits)
		if got[0].ID != tc.want || len(got) != 2 || hits[0].ID != "a" || slices.Contains(got[0].Reasons, "label_pair") != (tc.want == "b") {
			t.Fatalf("%q: %+v", tc.q, got)
		}
	}
	s := Service{}
	for _, tc := range []struct {
		in   SearchInput
		want string
	}{
		{SearchInput{}, "b"},
		{SearchInput{Modes: []string{"vector"}}, "a"},
		{SearchInput{Rerank: rerankOff}, "a"},
		{SearchInput{IncludeInactive: true}, "a"},
	} {
		tc.in.Query = "방문객 dock fee?"
		lanes, _, err := s.recallLanes(context.Background(), tc.in, colMemories, [][]Hit{nil, nil, hits}, nil)
		if err != nil || Fuse(lanes, 1)[0].ID != tc.want {
			t.Fatalf("lanes=%v err=%v", lanes, err)
		}
	}
	hits[1].Tags = []string{"fee", "dock fee"}
	if preferLabelPair("dock fee", hits)[0].ID != "a" {
		t.Fatal("overlapping labels counted twice")
	}
}

func TestTiedPartialRecallWords(t *testing.T) {
	for _, tc := range []struct {
		query string
		texts []string
		tied  bool
	}{
		{"blue gate", []string{"BLUE room", "Blue hall"}, true},
		{"blue gate", []string{"blue room", "rear gate"}, false},
		{"blue gate", []string{"blue room", "blue hall", "blue gate"}, false},
		{"blue gate", []string{"blue gate west", "blue gate east"}, false},
		{"blue gate", []string{"indigo door", "navy door"}, false},
		{"blue gate", []string{"blue"}, false},
		{"blue", []string{"blue room", "blue hall"}, false},
	} {
		if TiedPartialRecallWords(tc.query, tc.texts) != tc.tied {
			t.Fatalf("%+v", tc)
		}
	}
}
