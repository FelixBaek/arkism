package memory

// EmbeddingContent is the text the embedding worker embeds for r (recordContent), exported for the
// scale load tool (bench/scale/seed) so the vectors it writes count as current for their record.
func EmbeddingContent(r Record) string { return recordContent(r) }
