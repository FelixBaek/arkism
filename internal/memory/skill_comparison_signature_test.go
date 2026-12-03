package memory

import (
	"math"
	"testing"
)

func TestSkillComparisonSignatureUsesCurrentIndex(t *testing.T) {
	version := Record{Text: "approved test instruction", Summary: "verified synthetic summary"}
	v := make([]float64, VectorDimension)
	v[2] = 1
	version.Embedding = &Embedding{Space: "synthetic-local-index", Dimension: VectorDimension, Vector: v, ContentHash: ContentHash(recordContent(version))}
	a := comparisonSignature(version)
	if a == nil || a.Space == version.Embedding.Space || len(a.Bits) != 64 {
		t.Fatal(a)
	}
	restricted := version
	restricted.Sensitivity = "restricted"
	if comparisonSignature(restricted) != nil {
		t.Fatal("restricted index")
	}
	probe := version
	probe.Text += " changed"
	if comparisonSignature(probe) != nil {
		t.Fatal("stale index")
	}
	version.Embedding.Vector[3] = math.NaN()
	if comparisonSignature(version) != nil {
		t.Fatal("invalid index")
	}
	version.Embedding.Vector[3] = 0
	version.Embedding.Vector[2] = 0
	if comparisonSignature(version) != nil {
		t.Fatal("zero index")
	}
	version.Embedding = nil
	if comparisonSignature(version) != nil {
		t.Fatal("missing index")
	}
}
