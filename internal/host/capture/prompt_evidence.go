package capture

import (
	"github.com/FelixBaek/arkism/internal/recalltext"
)

const partialPromptNote = "질문에 나온 태그 하나만 일치하는 기록이 있습니다. 한 기록에서 모든 조건을 함께 확인하고 근거가 부족하면 그렇게 답하세요."
const tiedPromptNote = "목차의 서로 다른 사례가 질문의 같은 단어 일부와 일치합니다. 어느 기록이 모든 조건을 뒷받침하는지 확인하세요."

// Called only for full prompt-search rows after permission, delivery and budget filters.
// Never append record tags to the prompt or infer uncertainty from omitted rows.
func promptRecallHeader(query string, items []map[string]any) string {
	rows := make([]recalltext.Row, len(items))
	for i, item := range items {
		text := indexBody(item)
		rows[i] = recalltext.Row{Tags: recalltext.Labels(item["tags"]), Text: head(text, indexText)}
	}
	header := promptHeader
	query = head(query, 1000)
	if recalltext.MissingQuotedText(rows, query) {
		header += "\n표시된 기억 본문 중 따옴표 속 문구를 모두 그대로 담은 본문은 없습니다. 정확한 문구를 인용하려면 원문을 확인하세요."
	}
	matched, tied := recalltext.Assess(rows, query)
	if len(matched) > 0 {
		return header + "\n" + partialPromptNote
	}
	if tied {
		return header + "\n" + tiedPromptNote
	}
	return header
}
