package recalltext

import (
	"slices"
	"testing"
)

func TestLabelSubsetDoesNotDescribeAlternatives(t *testing.T) {
	if alternativeLabels([]string{"one", "two"}, []string{"one", "two", "three"}) {
		t.Fatal("subset of labels")
	}
}

func TestDisplayEvidenceUsesOnlyNamedCaseLabels(t *testing.T) {
	kiln := Row{Tags: Labels([]any{"jade kiln", "morning", "capture", "session:s", 17}), Text: "The chart shows morning use."}
	mill := Row{Tags: Labels([]any{"copper mill", "evening"}), Text: "The chart shows evening use."}
	for _, tc := range []struct {
		query   string
		rows    []Row
		matches []string
		tied    bool
	}{
		{"jade kiln evening", []Row{kiln, mill}, []string{"jade kiln", "evening"}, false},
		{"jade kiln morning", []Row{kiln, mill}, nil, false},
		{"“jade kiln”?", []Row{kiln, mill}, nil, false},
		{"unknown moon", []Row{kiln, mill}, nil, false},
		{"chart inspection", []Row{kiln, {Tags: []string{"jade kiln", "afternoon"}, Text: "Another chart shows afternoon use."}}, nil, true},
		{"question", nil, nil, false},
		{"", []Row{kiln}, nil, false},
		{"jade kiln evening", []Row{{Tags: []string{"jade kiln"}}}, nil, false},
	} {
		matched, tied := Assess(tc.rows, tc.query)
		if tied != tc.tied || !slices.Equal(matched, tc.matches) {
			t.Errorf("%q: %v, %t", tc.query, matched, tied)
		}
	}
	if !slices.Equal(kiln.Tags, []string{"jade kiln", "morning"}) {
		t.Fatal(kiln.Tags)
	}
}
