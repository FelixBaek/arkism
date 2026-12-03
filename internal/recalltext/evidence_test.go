package recalltext

import (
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
func TestSearchTokensNormalizesKoreanParticles(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"서버를 배포할 때는 태그를 먼저 확인한다", []string{"서버", "배포", "때는", "태그", "먼저", "확인"}},
		{"커밋은 서버에서는 데이터베이스의", []string{"커밋", "서버", "데이터베이스"}},
		{"사용자에게 모델이 정보가 결과를", []string{"사용자", "모델", "정보", "결과"}},
		// Stripping never leaves a single rune: 회의, 결과, 아이 stay whole.
		{"회의 결과 아이가", []string{"회의", "결과", "아이"}},
		// A particle glued to a Latin word is dropped; the Hangul tail of a mixed word splits off.
		{"PR을 Docker컨테이너를 main에서", []string{"pr", "docker", "컨테이너", "main"}},
		{"Deploy the API-server, v2 (go1.22) a I", []string{"deploy", "the", "api", "server", "v2", "go1", "22"}},
		{"  ...  ", []string{}},
	}
	for _, c := range cases {
		if got := SearchTokens(c.in); !slices.Equal(got, c.want) {
			t.Errorf("SearchTokens(%q)=%q, want %q", c.in, got, c.want)
		}
	}
}
