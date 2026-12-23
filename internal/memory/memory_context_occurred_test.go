//go:build linux || windows

package memory

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func seoulDay(y, m, d int) time.Time { return time.Date(y, time.Month(m), d, 0, 0, 0, 0, usageZone()) }

func TestResolveOccurredReadsDatesAgainstTheSourceTime(t *testing.T) {
	ref := time.Date(2026, 11, 2, 15, 0, 0, 0, usageZone()) // a Monday
	for _, c := range []struct {
		from, to, text string
		want           [2]time.Time
		phrase         string
	}{
		{"", "", "어제 배포했다", [2]time.Time{seoulDay(2026, 11, 1), seoulDay(2026, 11, 2)}, "어제"},
		{"", "", "We deployed it yesterday.", [2]time.Time{seoulDay(2026, 11, 1), seoulDay(2026, 11, 2)}, "yesterday"},
		{"", "", "지난주에 장애가 났다", [2]time.Time{seoulDay(2026, 10, 26), seoulDay(2026, 11, 2)}, "지난주"},
		{"", "", "3 days ago the cache broke", [2]time.Time{seoulDay(2026, 10, 30), seoulDay(2026, 10, 31)}, "3 days ago"},
		// dates the extractor gave win over the text, to is inclusive
		{"2026-10-25", "2026-10-27", "어제 정리했다", [2]time.Time{seoulDay(2026, 10, 25), seoulDay(2026, 10, 28)}, ""},
		{"2026-09", "", "", [2]time.Time{seoulDay(2026, 9, 1), seoulDay(2026, 10, 1)}, ""},
		{"", "2026-10-31T10:00:00+09:00", "", [2]time.Time{seoulDay(2026, 10, 31), seoulDay(2026, 11, 1)}, ""},
		// a reversed or far-future pair is not trusted: the text decides
		{"2026-10-27", "2026-10-25", "어제 배포했다", [2]time.Time{seoulDay(2026, 11, 1), seoulDay(2026, 11, 2)}, "어제"},
		{"2999-01-01", "2999-01-02", "오늘 배포했다", [2]time.Time{seoulDay(2026, 11, 2), seoulDay(2026, 11, 3)}, "오늘"},
	} {
		got := resolveOccurred(c.from, c.to, c.text, ref)
		if got == nil || !got.From.Equal(c.want[0]) || !got.To.Equal(c.want[1]) || got.Phrase != c.phrase {
			t.Fatalf("%q %q %q: %+v", c.from, c.to, c.text, got)
		}
	}
	for _, c := range [][3]string{{"", "", "항상 한국어로 답한다"}, {"2999-01-01", "", ""}, {"someday", "", "no date here"}} {
		if got := resolveOccurred(c[0], c[1], c[2], ref); got != nil {
			t.Fatalf("%q: %+v", c, got)
		}
	}
	if validOccurred(&RecallTimeWindow{From: seoulDay(2026, 11, 2), To: seoulDay(2026, 11, 2)}, ref) || validOccurred(&RecallTimeWindow{}, ref) {
		t.Fatal("an empty span is not a valid event time")
	}
}

func TestCaptureStoresTheEventTimeAndTheReviewerDecidesIt(t *testing.T) {
	f := newFixture(t)
	in := captureInput(scopeA, "evt-occurred", explicit("어제 Demo 결제 서버를 배포했다."), explicit("Demo 결제 화면은 2026-10-25에 바꿨다."))
	at := time.Date(2026, 11, 2, 1, 0, 0, 0, time.UTC) // 10:00 in Seoul
	in.Event.OccurredAt = &at
	in.Claims[1].OccurredFrom, in.Claims[1].OccurredTo = "2026-10-25", "2026-10-26"
	items := f.capture(f.human, in)
	var cands []Record
	for _, item := range items {
		cands = append(cands, f.get(f.human, "memory_candidates", scopeA, item.CandidateID))
	}
	if o := cands[0].Occurred; o == nil || !o.From.Equal(seoulDay(2026, 11, 1)) || !o.To.Equal(seoulDay(2026, 11, 2)) || o.Phrase != "어제" {
		t.Fatalf("relative date: %+v", o)
	}
	if o := cands[1].Occurred; o == nil || !o.From.Equal(seoulDay(2026, 10, 25)) || !o.To.Equal(seoulDay(2026, 10, 27)) {
		t.Fatalf("given dates: %+v", o)
	}
	review := func(c Record, o *RecallTimeWindow, action string) (Record, error) {
		return f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: action, Occurred: o, Reason: map[bool]string{true: "no"}[action == "reject"]})
	}
	for _, bad := range []struct {
		o      *RecallTimeWindow
		action string
	}{{&RecallTimeWindow{From: seoulDay(2026, 10, 3), To: seoulDay(2026, 10, 2)}, "approve"}, {&RecallTimeWindow{From: seoulDay(2999, 1, 1), To: seoulDay(2999, 1, 2)}, "approve"}, {&RecallTimeWindow{}, "reject"}} {
		if _, err := review(cands[0], bad.o, bad.action); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v %s: %v", bad.o, bad.action, err)
		}
	}
	// the reviewer moves the first date and clears the second; approval stays the person's act
	fixed := &RecallTimeWindow{From: seoulDay(2026, 10, 31), To: seoulDay(2026, 11, 1)}
	m, err := review(cands[0], fixed, "approve")
	if err != nil || m.Occurred == nil || !m.Occurred.From.Equal(fixed.From) || m.Occurred.Phrase != "" {
		t.Fatal(m.Occurred, err)
	}
	if m, err = review(cands[1], &RecallTimeWindow{}, "approve"); err != nil || m.Occurred != nil {
		t.Fatal(m.Occurred, err)
	}
}

func TestRecallTimeWindowFindsMemoriesByEventTime(t *testing.T) {
	f, now := recallFixture(t)
	old := now.AddDate(0, -3, 0).UTC()
	put := func(id, text string, from, to time.Time) {
		r := Record{ID: id, Scope: scopeA, Kind: "episodic", Text: text, Status: "active", ApprovedBy: "human", Revision: 1, Sources: refs(f.source()), CreatedAt: old, UpdatedAt: old,
			Occurred: &RecallTimeWindow{From: from, To: to}}
		if err := f.repo.Insert(testCtx, colMemories, r); err != nil {
			t.Fatal(err)
		}
	}
	// recorded months ago, but it happened last week (Sunday to Tuesday, across the week boundary)
	put("outage", "결제 장애 정리", seoulDay(2026, 10, 25), seoulDay(2026, 10, 28))
	put("trip", "출장 기록", seoulDay(2026, 9, 1), seoulDay(2026, 9, 3))
	out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "지난주에 무슨 일", Explain: true})
	if err != nil || !slices.Contains(ids(out.Items), "outage") || slices.Contains(ids(out.Items), "trip") {
		t.Fatal(ids(out.Items), err)
	}
	// a window outside the span finds nothing; one inside it finds the span
	hits, err := f.repo.SearchMemoriesInWindow(testCtx, SearchInput{Scope: scopeA, Limit: 10}, seoulDay(2026, 9, 1), seoulDay(2026, 9, 2))
	if err != nil || !slices.Equal(ids(hits), []string{"trip"}) {
		t.Fatal(ids(hits), err)
	}
}

func TestRecallWindowSQLReadsTheStoredEventSpan(t *testing.T) {
	_, doc, err := encodeRecord(Record{ID: "m", Text: "x", Occurred: &RecallTimeWindow{From: seoulDay(2026, 11, 1), To: seoulDay(2026, 11, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Occurred map[string]any `json:"occurred"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"from", "to"} {
		if v, _ := d.Occurred[k].(map[string]any); v["$date"] == nil || !strings.Contains(recallWindowSQL, "doc->'occurred'->'"+k+"'->>'$date'") {
			t.Fatalf("%s: stored %v", k, d.Occurred)
		}
	}
}

// The days are cut in the space's zone, so a reader sees them only with that zone's offset.
func TestPostgresEventSpanKeepsTheZoneItWasCutIn(t *testing.T) {
	f := newFixture(t)
	f.svc.Repo = isolatedPostgres(t)
	seen := func(want string) {
		t.Helper()
		in := captureInput(scopeA, "evt-"+want, explicit("Demo 2.4.0 "+want+"을 배포했다."))
		in.Claims[0].OccurredFrom, in.Claims[0].OccurredTo = "2026-01-10", "2026-01-11"
		c := f.get(f.human, "memory_candidates", scopeA, f.capture(f.human, in)[0].CandidateID)
		m, err := f.svc.ReviewCandidate(testCtx, f.human, c.ID, CandidateReviewInput{Scope: scopeA, ExpectedRevision: c.Revision, Action: "approve"})
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(f.get(f.human, colMemories, scopeA, m.ID).Occurred)
		if err != nil || string(got) != `{"phrase":"","from":"2026-01-10T00:00:00`+want+`","to":"2026-01-12T00:00:00`+want+`"}` {
			t.Fatalf("read back %s %v", got, err)
		}
		if line := occurredLine(f.get(f.human, colMemories, scopeA, m.ID).Occurred); line != "\n  happened: 2026-01-10 .. 2026-01-11" {
			t.Fatalf("%s in a prompt: %q", want, line)
		}
	}
	seen("+09:00")
	putSettings(t, f, scopeA, SpaceConfigInput{ExpectedRevision: -1, DefaultTimezone: ptr("America/New_York")})
	seen("-05:00")

	// stored before offsets were kept
	var old RecallTimeWindow
	if err := storeUnmarshal([]byte(`{"phrase":"","from":{"$date":"2026-01-09T15:00:00Z"},"to":{"$date":"2026-01-10T15:00:00Z"}}`), &old); err != nil || occurredLine(&old) != "\n  happened: 2026-01-10 .. 2026-01-10" {
		t.Fatalf("an older span: %q %v", occurredLine(&old), err)
	}
}

func TestFileClaimsTakeOnlyTheExtractorsDates(t *testing.T) {
	at := time.Date(2026, 11, 2, 1, 0, 0, 0, time.UTC)
	in := CaptureInput{Event: CaptureEvent{OccurredAt: &at}}
	session, _, _ := captureClaimKeys(in, CaptureClaim{Text: "어제 배포했다"}, scopeA)
	file, _, _ := captureClaimKeys(in, CaptureClaim{Text: "어제 배포했다", locator: "chunk:1"}, scopeA)
	dated, _, _ := captureClaimKeys(in, CaptureClaim{Text: "어제 배포했다", locator: "chunk:1", OccurredFrom: "2024-03-05"}, scopeA)
	// a file is read later than it was written, so its relative words say nothing about the read day
	if session.occurred == nil || file.occurred != nil || dated.occurred == nil || !dated.occurred.From.Equal(seoulDay(2024, 3, 5)) {
		t.Fatal(session.occurred, file.occurred, dated.occurred)
	}
}

func TestObservationSpansTheEventDaysOfItsCitedNotes(t *testing.T) {
	m := func(id string, o *RecallTimeWindow) Record { return Record{ID: id, Occurred: o} }
	members := []Record{
		m("a", &RecallTimeWindow{Phrase: "어제", From: seoulDay(2026, 10, 25), To: seoulDay(2026, 10, 26)}),
		m("b", &RecallTimeWindow{From: seoulDay(2026, 10, 20), To: seoulDay(2026, 10, 22)}),
		m("c", nil),
		m("x", &RecallTimeWindow{From: seoulDay(2026, 1, 1), To: seoulDay(2026, 1, 2)}), // not cited
	}
	cite := func(ids ...string) []Ref {
		out := []Ref{}
		for _, id := range ids {
			out = append(out, Ref{Collection: colMemories, ID: id, Revision: 1})
		}
		return out
	}
	got := citedOccurred(members, cite("a", "b", "c"))
	if got == nil || !got.From.Equal(seoulDay(2026, 10, 20)) || !got.To.Equal(seoulDay(2026, 10, 26)) || got.Phrase != "" {
		t.Fatal(got)
	}
	if citedOccurred(members, cite("c")) != nil {
		t.Fatal("undated notes give an undated observation")
	}
}

// A date without a year is not always a past one: told in December, "1월 25일" is next month.
func TestResolveOccurredChoosesTheYearOfAYearlessDate(t *testing.T) {
	ref := time.Date(2026, 12, 23, 10, 0, 0, 0, usageZone())
	for text, want := range map[string]time.Time{
		"docs 사이트 점검은 1월 25일에 한다.":             seoulDay(2027, 1, 25),
		"다음 출시는 1월 20일이다":                      seoulDay(2027, 1, 20),
		"계약은 3월에 끝난다":                          seoulDay(2027, 3, 1),
		"출시일을 1월 20일로 미뤘다":                     seoulDay(2027, 1, 20),
		"1월 25일에 점검하기로 했다":                     seoulDay(2027, 1, 25),
		"현우가 계약은 3월에 끝난다고 했다":                  seoulDay(2027, 3, 1),
		"The launch is planned for January 20": seoulDay(2027, 1, 20),
		"We moved the launch to January 20":    seoulDay(2027, 1, 20),
		"The contract ends in March":           seoulDay(2027, 3, 1),
		"发布日期是1月20日":                           seoulDay(2027, 1, 20),
		"El contrato termina el 3 de marzo":    seoulDay(2027, 3, 3),
		// told as past, still running, nearer behind than ahead, or with its own year
		"1월 20일에 새 앱을 출시했다":            seoulDay(2026, 1, 20),
		"We launched it on January 20": seoulDay(2026, 1, 20),
		"12월에 정리한다":                    seoulDay(2026, 12, 1),
		"12월 18일에 2.4를 출시한다":           seoulDay(2026, 12, 18),
		"10월 출시 준비":                    seoulDay(2026, 10, 1),
		"2026년 1월 25일에 점검한다":           seoulDay(2026, 1, 25),
	} {
		if w := resolveOccurred("", "", text, ref); w == nil || !w.From.Equal(want) {
			t.Errorf("%q occurred = %+v, want %s", text, w, want.Format(time.DateOnly))
		}
	}
	// the extractor's own dates are read the same way, and a question still means the last one
	if w := resolveOccurred("12월 30일", "1월 2일", "휴가", ref); w == nil || !w.From.Equal(seoulDay(2026, 12, 30)) || !w.To.Equal(seoulDay(2027, 1, 3)) {
		t.Errorf("a span over the new year = %+v", w)
	}
	if w, ok := parseTimeIntent("1월 25일에 뭐 했지", "", ref); !ok || !w.From.Equal(seoulDay(2026, 1, 25)) {
		t.Errorf("a question about a yearless date = %+v", w)
	}
}

func TestResolveOccurredTakesTheFirstTimePhrase(t *testing.T) {
	ref := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	for text, want := range map[string]time.Time{
		"어제 회의에서 출시일을 12월 3일로 정했다":                       day(2),
		"Yesterday we set the launch date to December 5": day(2),
		"출시일을 12월 1일로 정했다":                               day(1),
		"12월 1일에 점검했고 내일 다시 본다":                          day(1),
	} {
		w := resolveOccurred("", "", text, ref)
		if w == nil || !w.From.Equal(want) || !w.To.Equal(want.AddDate(0, 0, 1)) {
			t.Errorf("%q occurred = %+v, want the day %s", text, w, want.Format(time.DateOnly))
		}
	}
}
