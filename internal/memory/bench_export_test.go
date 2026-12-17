package memory

import "testing"

func TestEmbeddingContentMatchesWorkerText(t *testing.T) {
	r := Record{Text: "a fact", Summary: "short", MemoryContext: &MemoryContext{SemanticKind: "fact"}}
	if EmbeddingContent(r) != recordContent(r) || EmbeddingContent(Record{Text: "plain"}) != recordContent(Record{Text: "plain"}) {
		t.Fatal("seeded vectors would not count as current for their record")
	}
}
