//go:build linux || windows

package memory

import (
	"slices"
	"testing"
)

func TestSpokenKoreanQuestionsFindTheirSubject(t *testing.T) {
	f := newFixture(t)
	f.svc.Repo = isolatedPostgres(t)
	framework := f.activeMemory("API 서버 프레임워크는 Gin 으로 정했다. Echo 도 비교했다.")
	deploy := f.activeMemory("운영 배포는 목요일 오후 3시에 한다.")
	f.activeMemory("블로그 글쓰기는 토요일 아침에 한다.")
	f.activeMemory("회의는 하기로 한 시간보다 5분 일찍 시작한다.")
	for query, want := range map[string]Record{
		"웹 프레임워크 뭐 쓰기로 했지?": framework,
		"프레임워크 뭘로 정했지?":     framework,
		"프레임워크 뭐 쓰고 있었더라":   framework,
		"배포 언제 하기로 했었지?":    deploy,
		"우리 배포했었나? 언제 하는지?": deploy,
	} {
		out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: query, Modes: []string{"exact", "fts"}})
		if err != nil || !slices.Equal(ids(out.Items), []string{want.ID}) {
			t.Errorf("%q: got %d hits (%v), want only %q", query, len(out.Items), err, want.Text)
		}
	}
}
