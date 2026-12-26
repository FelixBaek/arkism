// These tests take one step at a time and are the slowest under the race detector; the plain test run covers them.
//go:build !race

package codegraph

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestIndexArkismMemoryPackage(t *testing.T) {
	if testing.Short() {
		t.Skip("loads the repository's memory package")
	}
	started := time.Now()
	res, err := Index(context.Background(), Options{Root: "../..", Only: []string{"internal/memory"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("internal/memory: %d files, %d symbols, %d edges in %v", len(res.Files), res.Stats.Symbols, res.Stats.Edges, time.Since(started))
	for _, f := range res.Files {
		if !strings.HasPrefix(f.Path, "internal/memory/") {
			t.Fatalf("outside Only: %s", f.Path)
		}
	}
	g := load(t, res)
	const m = "github.com/FelixBaek/arkism/internal/memory."
	g.must(t,
		m+"Service.CodeReviews calls "+m+"Service.authorize",
		m+"Service.CodeReviews calls "+m+"validScope",
		m+"Service.authorize calls "+m+"Service.authorizeAt",
		m+"Postgres implements "+m+"Tx",
		m+"Postgres.Get implements "+m+"Tx.Get",
		m+"Service.CodeReviews calls "+m+"Tx.Get", // s.Repo.Get: Repository embeds Tx, the method belongs to Tx
	)
	if res.Stats.TypeErrors != 0 {
		t.Fatalf("type errors %d %v", res.Stats.TypeErrors, res.Warnings)
	}
}
