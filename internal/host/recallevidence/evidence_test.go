package recallevidence

import "testing"

func TestLabelSubsetDoesNotDescribeAlternatives(t *testing.T) {
	if alternativeLabels([]string{"one", "two"}, []string{"one", "two", "three"}) {
		t.Fatal("subset of labels")
	}
}
