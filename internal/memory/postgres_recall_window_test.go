//go:build linux || windows

package memory

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
)

// The window lane picks its hits from the time fields alone and loads only those; the answer must
// stay the one that checking every whole record gives.
func TestPostgresWindowMatchesTheWholeRecordOrder(t *testing.T) {
	p, f := isolatedPostgres(t), newFixture(t)
	f.svc.Repo = p
	src, rnd := refs(f.source()), rand.New(rand.NewSource(7))
	at := func() time.Time {
		return time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(rnd.Intn(480)) * 3 * time.Hour)
	}
	rows := []Record{}
	for i := range 300 {
		created, effective, observed, event := at(), at(), at(), at()
		r := Record{ID: fmt.Sprintf("m-%03d", i), Scope: scopeA, Kind: "episodic", Status: statusActive, Revision: 1, Text: "fact", Sources: src, ApprovedBy: "human-1", CreatedAt: created, UpdatedAt: at()}
		if rnd.Intn(8) == 0 {
			r.ApprovedBy = ""
		}
		if rnd.Intn(3) == 0 {
			r.EffectiveAt = &effective
		}
		if rnd.Intn(4) == 0 {
			r.Occurred = &RecallTimeWindow{From: event, To: event.Add(time.Duration(rnd.Intn(200)+1) * time.Hour)}
		}
		if rnd.Intn(2) == 0 {
			r.MemoryContext = &MemoryContext{Domains: []string{"work"}, ValidFrom: []string{"", "2026-06-20", "2026-06-20T23:30:00-09:00", "soon"}[rnd.Intn(4)]}
			if rnd.Intn(2) == 0 {
				r.MemoryContext.ObservedAt = &observed
			}
		}
		insertPGRecords(t, p, colMemories, r)
		rows = append(rows, r)
	}
	slices.SortStableFunc(rows, func(a, b Record) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	for i := range 60 {
		from := at().In(time.FixedZone("KST", 9*3600))
		to, limit := from.Add(time.Duration(rnd.Intn(900)+1)*time.Hour), []int{1, 6, 18, 50}[i%4]
		want := windowHits(rows, SearchCriteria{}, time.Now().UTC(), timeWindow{From: from, To: to}, from.Location(), limit)
		got, err := p.SearchMemoriesInWindow(testCtx, SearchInput{Scope: scopeA, Limit: limit}, from, to)
		if err != nil || !slices.Equal(ids(got), ids(want)) {
			t.Fatalf("window %d: got %v, want %v, err %v", i, ids(got), ids(want), err)
		}
	}
}
