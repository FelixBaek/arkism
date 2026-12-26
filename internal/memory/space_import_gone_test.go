// Slow under the race detector and one step at a time; the plain test run covers it.
//go:build (linux || windows) && !race

package memory

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// The deletion of a space takes the row of an import with it. What is not written yet stays out.
func TestSpaceImportStopsWhenItsJobIsGone(t *testing.T) {
	for _, want := range []int{0, spaceImportChunk, spaceImportChunk + 3} {
		f := newFixture(t)
		for i := range spaceImportChunk + 3 {
			f.activeMemory(fmt.Sprintf("팀 규칙 %d번: 배포 단계 %d을 확인한다", i, i*7), "rule")
		}
		m, lines, err := parseSpaceBundle(exportBundle(t, f, scopeA, SpaceExportInput{Include: []string{colMemories}}))
		if err != nil {
			t.Fatal(err)
		}
		imp := &spaceImporter{s: f.svc, token: f.human, d: Decision{Allowed: true, PrincipalID: "human-1", Role: roleHuman, Scope: scopeB}, scope: scopeB, m: m, checked: time.Now().Add(time.Hour), alive: func(context.Context) error {
			if len(scopeRecords(f, "memory_candidates", scopeB)) >= want {
				return ErrNotFound
			}
			return nil
		}}
		if r, err := f.svc.runSpaceImport(testCtx, imp, sliceLines(lines)); !errors.Is(err, ErrNotFound) || r.Imported != want {
			t.Fatalf("gone after %d: %+v %v", want, r, err)
		}
	}
}
