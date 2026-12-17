package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

// spaceCounter counts the stored records whose vector is not in a space.
type spaceCounter interface {
	CountOutsideEmbeddingSpace(context.Context, string) (int, error)
}

// spaceCheckContext gives the API process the worker identity for the count,
// as the maintenance modes already have; without a token the count may see nothing.
func spaceCheckContext(ctx context.Context, cfg daemonOptions) context.Context {
	if token := os.Getenv("MEMORY_WORKER_TOKEN"); token != "" && !cfg.usesWorkerToken() {
		return memory.ContextWithPostgresToken(ctx, token)
	}
	return ctx
}

// warnEmbeddingSpace logs when stored records sit outside the embedder's
// space: their vectors are not compared, so they are missing from semantic
// recall until -reindex queues them. It never reindexes by itself.
func warnEmbeddingSpace(ctx context.Context, store spaceCounter, embed memory.Embedder, log *slog.Logger) {
	if embed == nil || store == nil {
		return
	}
	count, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	pending, err := store.CountOutsideEmbeddingSpace(count, embed.Space())
	if err != nil {
		log.Warn("embedding space check skipped: stored records could not be counted", "reason", safeReason(err))
		return
	}
	if pending == 0 {
		return
	}
	log.Warn("stored records are not in the current embedding space; semantic recall skips them until they are reindexed",
		"records", pending, "space", embed.Space(),
		"reindex", "run `memoryd -reindex` once with the same settings: it queues one embedding job per record and exits, and the worker embeds them")
}
