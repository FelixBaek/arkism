package recalltext

import (
	"strings"
	"testing"
)

func TestQueryTopic(t *testing.T) {
	for words, want := range map[string]string{
		// question words in any spoken form
		"뭐 뭐가 뭘로 뭐였더라 뭔가요 언제야 언제였지 언제까지 어디다 어디예요 누구랑 누군지 얼마야 며칠 몇시 무슨 어떤 어떻게": "",
		// verbs that only ask, and light verbs
		"했지 정했지 정했더라 먹었어 갔나요 있었지 있는지 하겠습니까 쓸까 좋을까요 쓰는지 쓰더라 열리나요 하는 되나 써야 그거 거였지": "",
		// the noun a question verb was built on
		"배포했지 배포했었나 배포할까 배포할지 배포하는지 배포되나요 배포였지": "배포",
		"생일이야 생일인가요 생일이었지 생일이에요":                "생일",
		"프레임워크예요 프레임워크였더라":                      "프레임워크",
		// a bare ending asks, unless it is a noun of its own
		"할지 될지 하죠 되죠 합니까 됩니까 이야 이에요 예요 인가요": "",
		"인지": "인지", "메타인지": "메타인지", "인가": "인가", "비인가": "비인가",
		// statements, nouns and prohibitions stay as they are
		"정했다": "정했다", "배포되지": "배포되지", "않으면": "않으면", "없나": "없나", "하나": "하나", "편지": "편지", "나라": "나라", "글쓰기": "글쓰기", "api": "api",
	} {
		for _, word := range strings.Fields(words) {
			if got := QueryTopic(word); got != want {
				t.Errorf("QueryTopic(%q)=%q, want %q", word, got, want)
			}
		}
	}
}
