//go:build linux || windows

package memory

import (
	"testing"
	"time"
)

func TestServerZone(t *testing.T) {
	for _, tc := range []struct{ tz, standalone, want string }{
		{"", "", "Asia/Seoul"}, {"America/New_York", "", "America/New_York"}, {":America/New_York", "", "America/New_York"},
		{"/etc/localtime", "", "Asia/Seoul"}, {"Local", "", "Asia/Seoul"}, {"UTC", "", "UTC"},
		// the app's built-in server is the person's own computer
		{"", "true", time.Local.String()}, {"America/New_York", "true", "America/New_York"},
	} {
		t.Setenv("TZ", tc.tz)
		t.Setenv("MEMORY_LOCAL_STANDALONE", tc.standalone)
		if got, space := serverZone().String(), (SpaceConfig{}).zone().String(); got != tc.want || space != tc.want {
			t.Errorf("TZ %q, standalone %q: %s, a space without a zone %s, want %s", tc.tz, tc.standalone, got, space, tc.want)
		}
	}
}

// Time words are read in the zone the space names, unless the request names its own.
func TestRecallReadsTimeWordsInTheSpaceZone(t *testing.T) {
	f, now := recallFixture(t)
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	yesterday := func(zone *time.Location) time.Time {
		y, m, d := now.In(zone).AddDate(0, 0, -1).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, zone)
	}
	if yesterday(ny).Equal(yesterday(usageZone())) {
		t.Fatal("the fixture's clock tells the two zones apart")
	}
	read := func(timezone string, want time.Time) {
		t.Helper()
		out, err := f.svc.Search(testCtx, f.human, SearchInput{Scope: scopeA, Query: "어제 뭐 바꿨지", Explain: true, Timezone: timezone})
		if err != nil || out.Explain == nil || out.Explain.TimeWindow == nil || !out.Explain.TimeWindow.From.Equal(want) {
			t.Fatalf("timezone %q: %+v %v, want from %v", timezone, out.Explain, err, want)
		}
	}
	read("", yesterday(usageZone()))
	putSettings(t, f, scopeA, SpaceConfigInput{ExpectedRevision: -1, DefaultTimezone: ptr("America/New_York")})
	read("", yesterday(ny))
	read("Asia/Seoul", yesterday(usageZone()))
}

// The day a memory happened is the day the person said, also for a reader's server in another zone.
func TestPackedHitSaysTheDayAsItWasCut(t *testing.T) {
	ny := time.FixedZone("", -5*3600)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, ny) }
	if got := packHit(Hit{Occurred: &RecallTimeWindow{From: day(24), To: day(25)}}).Happened; got != "2026-12-24" {
		t.Fatal(got)
	}
	if got := packHit(Hit{Occurred: &RecallTimeWindow{From: day(24), To: day(26)}}).Happened; got != "2026-12-24/2026-12-25" {
		t.Fatal(got)
	}
}
