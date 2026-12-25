//go:build linux

package memory

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWithoutTimePhrase(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, recallLocation(""))
	for query, want := range map[string]string{
		"이번 주 배포": "배포", "지난주에 난 장애": "난 장애", "작년 말에는 배포를": "말에는 배포를", "Last week's Release notes": "s Release notes",
		"지난 3개월 동안 출시한 버전": "출시한 버전", "10월부터 11월까지 있었던 장애": "있었던 장애", "11월에 무슨 장애": "무슨 장애", "어제": "",
	} {
		w, _ := parseTimeIntent(query, "", now)
		if got := strings.TrimSpace(withoutTimePhrase(query, w.Phrase)); got != want {
			t.Errorf("%q without %q: got %q, want %q", query, w.Phrase, got, want)
		}
	}
}

// A question about a whole period has no topic; one about something in it does.
func TestPeriodQuestionTopic(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, recallLocation(""))
	topic := func(query string) []string {
		w, ok := parseTimeIntent(query, "", now)
		if !ok {
			t.Fatalf("%q names no period", query)
		}
		return SearchInput{Query: query}.topicIn(w)
	}
	for _, query := range []string{
		"어제 뭐 했지", "지난주에 어떤 일을 했지?", "지난주엔 어떤 결정을 했지?", "오늘 작업한 내용 정리해줘", "이번 달에 뭐 바꿨어?", "지난주에 있었던 일",
		"어제 하던 작업 이어서 하자", "어제 하던 거 계속", "최근 일주일 동안 뭐 했는지 알려줘", "오늘 한 일 요약해줄래?", "엊그제 무슨 얘기 했더라", "어제랑 오늘 뭐 했지",
		"지난주 금요일에 뭐 했지", "10월에 뭐 했지", "10월부터 11월까지 한 일", "2026-10-31에 뭐 했지", "올해 가장 큰 변화는?", "이번 주 진행 상황 알려줘",
		"what did I do yesterday?", "what did we decide last week", "what happened last summer?", "summarize this week", "show me everything from last month",
		"what were we working on yesterday", "What's new this week?", "what have I been up to this week", "recap of the past 7 days",
		"昨日何を決めた", "qué hicimos la semana pasada",
	} {
		if got := topic(query); len(got) != 0 {
			t.Errorf("%q: topic %q, want the whole period", query, got)
		}
	}
	for query, want := range map[string]string{
		"이번 주 배포": "배포", "11월에 무슨 장애가 있었지?": "장애", "지난주에 고친 버그": "버그", "오늘 저녁 메뉴 추천해줘": "메뉴",
		"what did we ship last week": "ship", "last week's release notes": "release",
	} {
		if got := topic(query); !slices.Contains(got, want) {
			t.Errorf("%q: topic %q, want %q in it", query, got, want)
		}
	}
	window := TemporalWindow{From: now.AddDate(0, 0, -7), To: now}
	if got := (SearchInput{Query: "이번 주 배포", TemporalWindow: &window}).topicIn(timeWindow{From: window.From, To: window.To}); got != nil {
		t.Errorf("a period the caller set lists everything in it, got topic %q", got)
	}
}

func TestPeriodQuestionAnswersItsTopic(t *testing.T) {
	stores := map[string]func(*testing.T, *fixture){"memory": func(*testing.T, *fixture) {}, "postgres": func(t *testing.T, f *fixture) { f.svc.Repo = isolatedPostgres(t) }}
	for name, use := range stores {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			use(t, f)
			src := f.source()
			noon := time.Date(2026, 12, 23, 12, 0, 0, 0, recallLocation(""))
			f.svc.RecallNow = func() time.Time { return noon }
			save := func(id, text string, at time.Time) {
				r := Record{ID: id, Scope: scopeA, Kind: "fact", Text: text, Status: "active", ApprovedBy: "human", Revision: 1, Sources: refs(src), CreatedAt: at.UTC(), UpdatedAt: at.UTC()}
				if err := f.svc.Repo.Insert(testCtx, colMemories, r); err != nil {
					t.Fatal(err)
				}
			}
			save("deploy", "운영 배포는 목요일 오후 3시에 한다.", noon.Add(-4*time.Hour))
			save("old-deploy", "예전 배포는 금요일에 했다.", noon.AddDate(0, -3, 0))
			save("today-word", "오늘의집에서 책상을 샀다.", noon.AddDate(0, -2, 0))
			for i, text := range []string{"매운 음식을 못 먹는다.", "보험은 3월에 갱신한다.", "카메라는 필름으로 쓴다.", "회사까지 자전거로 간다.", "책은 자기 전에 읽는다."} {
				save("other-"+string(rune('a'+i)), text, noon.Add(-time.Duration(i+1)*time.Minute))
			}
			search := func(query string) []string {
				out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: query, Limit: 3})
				if err != nil {
					t.Fatal(err)
				}
				return ids(out.Items)
			}
			if got := search("이번 주 배포"); len(got) == 0 || got[0] != "deploy" || slices.ContainsFunc(got, func(id string) bool { return strings.HasPrefix(id, "other-") }) {
				t.Errorf("the period's own deployment memory must come first and unrelated ones stay out: %q", got)
			}
			if got := search("오늘 저녁 메뉴 추천해줘"); len(got) != 0 {
				t.Errorf("nothing in the period is about a menu: %q", got)
			}
			if got := search("오늘 뭐 했지?"); !slices.Equal(got, []string{"other-a", "other-b", "other-c"}) {
				t.Errorf("a question about the whole day lists it, newest first: %q", got)
			}
		})
	}
}

// An event date in the asked period lets a memory sit a little farther from the question; the day
// it was saved does not.
func TestDatedMemoryNeedsLessCloseness(t *testing.T) {
	vector := func(x, y float64) []float64 {
		v := make([]float64, VectorDimension)
		v[0], v[1] = x, y
		return v
	}
	in := SearchInput{windowTopic: []string{"outage"}, queryVector: vector(1, 0), querySpace: "s"}
	group := func(x float64, occurred *RecallTimeWindow) int {
		r := Record{ID: "m", Text: "로그인이 두 시간 멈췄다.", Occurred: occurred}
		r.Embedding = &Embedding{Space: "s", Dimension: VectorDimension, Vector: vector(x, 1), ContentHash: ContentHash(recordContent(r))}
		return in.windowTopicGroup(r, searchHit(r, colMemories, reasonTemporal), 0.5)
	}
	dated := &RecallTimeWindow{From: time.Unix(0, 0), To: time.Unix(86400, 0)}
	near, far := 0.5, 0.3 // cosine distances of about 0.55 and 0.71
	if group(near, dated) != windowTopicClose || group(near, nil) != windowOffTopic || group(far, dated) != windowOffTopic {
		t.Fatal(group(near, dated), group(near, nil), group(far, dated))
	}
}
