// Command seed fills one memory scope of an isolated benchmark database with synthetic approved
// memories, for recall latency measurements at 10k-1M memories (bench/scale, guide/benchmarks.md).
//
// Each synthetic memory is a copy of one template memory that was captured and approved through the
// API in the same scope (so its approval and source are real and readable there; scale/latency.py
// -make-template creates it), with a new ID, a generated sentence as its
// text, and a vector from a TEI-compatible embedder (-embed-url) or, with -random-vectors, a random
// unit vector. It writes through the store's normal Insert, so the payload, search tokens and
// indexes are what the API would have written. Never point it at a database holding real data.
//
//	MEMORY_DATABASE_URL=postgres://arkism_app:...@127.0.0.1:55471/arkism \
//	go run ./bench/scale/seed -token-file owner.token -scope default/bench-scale/scale-100k \
//	  -template-id <memory id> -n 100000 -embed-url http://127.0.0.1:28472/embed
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

type options struct {
	tokenFile, scope, templateScope, templateID, embedURL string
	n, batch, start                                       int
	random                                                bool
	seed                                                  uint64
}

func main() {
	var o options
	flag.StringVar(&o.tokenFile, "token-file", "", "principal token with write access to the scope")
	flag.StringVar(&o.scope, "scope", "", "workspace/project/user to fill")
	flag.StringVar(&o.templateScope, "template-scope", "", "workspace/project/user of the template memory (default -scope; sources are read in the scope that lists the memory)")
	flag.StringVar(&o.templateID, "template-id", "", "ID of an approved memory to copy")
	flag.StringVar(&o.embedURL, "embed-url", "", "TEI-compatible /embed URL for document vectors")
	flag.BoolVar(&o.random, "random-vectors", false, "random unit vectors instead of an embedder (label results as such)")
	flag.IntVar(&o.n, "n", 10000, "memories to write")
	flag.IntVar(&o.start, "start", 0, "index of the first memory (resume a partial run)")
	flag.IntVar(&o.batch, "batch", 256, "memories per transaction")
	flag.Uint64Var(&o.seed, "seed", 20261218, "text generator seed")
	flag.Parse()
	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
}

func parseScope(s string) (memory.Scope, error) {
	p := strings.SplitN(s, "/", 3)
	if len(p) != 3 {
		return memory.Scope{}, errors.New("scope must be workspace/project/user")
	}
	return memory.Scope{WorkspaceID: p[0], ProjectID: p[1], UserID: p[2]}, nil
}

func run(o options) error {
	if (o.embedURL == "") == !o.random || o.n <= 0 || o.batch <= 0 {
		return errors.New("give -n > 0 and exactly one of -embed-url or -random-vectors")
	}
	scope, err := parseScope(o.scope)
	if err != nil {
		return err
	}
	if o.templateScope == "" {
		o.templateScope = o.scope
	}
	tscope, err := parseScope(o.templateScope)
	if err != nil {
		return err
	}
	token, err := os.ReadFile(o.tokenFile)
	if err != nil {
		return err
	}
	ctx := memory.ContextWithPostgresToken(context.Background(), strings.TrimSpace(string(token)))
	store, err := memory.NewPostgres(ctx, os.Getenv("MEMORY_DATABASE_URL"))
	if err != nil {
		return err
	}
	defer store.Close()
	tmpl, err := store.Get(ctx, "memories", tscope, o.templateID)
	if err != nil || tmpl.Embedding == nil {
		return errors.New("template memory not found or not embedded yet")
	}
	return seed(ctx, store, o, scope, tmpl)
}

func seed(ctx context.Context, store *memory.Postgres, o options, scope memory.Scope, tmpl memory.Record) error {
	gen := newGenerator(o.seed)
	gen.skip(o.start)
	started := time.Now()
	for done := o.start; done < o.n; {
		size := min(o.batch, o.n-done)
		recs := make([]memory.Record, size)
		for i := range recs {
			recs[i] = synthetic(tmpl, scope, gen.sentence(), done+i)
		}
		if err := attachVectors(o, recs, gen); err != nil {
			return err
		}
		if err := insertBatch(ctx, store, recs); err != nil {
			return fmt.Errorf("batch at %d: %w", done, err)
		}
		done += size
		rate := float64(done-o.start) / time.Since(started).Seconds()
		fmt.Printf("{\"written\":%d,\"per_second\":%.1f,\"elapsed_s\":%.0f}\n", done, rate, time.Since(started).Seconds())
	}
	return nil
}

// insertBatch writes one batch in one transaction, retried up to 20 times with backoff: the
// store's serializable transactions give up under concurrent writers. A failed batch is rolled back.
func insertBatch(ctx context.Context, store *memory.Postgres, recs []memory.Record) error {
	var err error
	for attempt := range 20 {
		err = store.Transaction(ctx, func(ctx context.Context, tx memory.Tx) error {
			for _, r := range recs {
				if err := tx.Insert(ctx, "memories", r); err != nil {
					return err
				}
			}
			return nil
		})
		if err == nil {
			return nil
		}
		time.Sleep(time.Duration(min(attempt+1, 10)) * time.Second)
	}
	return err
}

// synthetic copies the template with a new identity, text and time. The time spreads the memories
// over the year before the template so recency ranking sees a realistic spread.
func synthetic(tmpl memory.Record, scope memory.Scope, text string, i int) memory.Record {
	r := tmpl
	r.ID = memory.ID()
	r.Scope = scope
	r.Text, r.Summary = text, ""
	r.Keywords, r.KeywordsLower, r.MemoryTimeline = nil, nil, nil
	r.Tags = append([]string{"bench-synthetic"}, tmpl.Tags...)
	r.NormalizedKey = ""
	r.ContentHash = memory.ContentHash(text)
	at := tmpl.CreatedAt.Add(-time.Duration(i%525600) * time.Minute)
	r.CreatedAt, r.UpdatedAt, r.Revision = at, at, 1
	e := *tmpl.Embedding
	r.Embedding = &e
	return r
}

func attachVectors(o options, recs []memory.Record, gen *generator) error {
	if o.random {
		for i := range recs {
			recs[i].Embedding.Vector = gen.unitVector(len(recs[i].Embedding.Vector))
			recs[i].Embedding.ContentHash = memory.ContentHash(memory.EmbeddingContent(recs[i]))
		}
		return nil
	}
	texts := make([]string, len(recs))
	for i := range recs {
		texts[i] = memory.EmbeddingContent(recs[i])
	}
	vectors, err := embed(o.embedURL, texts)
	if err != nil {
		return err
	}
	for i := range recs {
		recs[i].Embedding.Vector = vectors[i]
		recs[i].Embedding.ContentHash = memory.ContentHash(texts[i])
		recs[i].Embedding.EmbeddedAt = time.Now().UTC()
	}
	return nil
}

func embed(url string, texts []string) ([][]float64, error) {
	body, _ := json.Marshal(map[string]any{"inputs": texts})
	for attempt := 0; ; attempt++ {
		resp, err := http.Post(url, "application/json", bytes.NewReader(body))
		if err == nil && resp.StatusCode == http.StatusOK {
			var out [][]float64
			err = json.NewDecoder(resp.Body).Decode(&out)
			resp.Body.Close()
			if err == nil && len(out) != len(texts) {
				err = errors.New("embedder returned a different number of vectors")
			}
			return out, err
		}
		if resp != nil {
			resp.Body.Close()
		}
		if attempt == 4 {
			return nil, fmt.Errorf("embedder failed after retries: %v", err)
		}
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
	}
}

type generator struct{ rng *rand.Rand }

func newGenerator(seed uint64) *generator {
	return &generator{rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))}
}

func (g *generator) skip(n int) {
	for range n {
		g.sentence()
	}
}

var (
	people   = []string{"Priya", "Mateo", "Hana", "Olu", "Sven", "Aiko", "Dmitri", "Lena", "Kwame", "Rosa", "Jun", "Farah", "Tomas", "Ines", "Ravi", "Mina", "Eli", "Zara", "Bruno", "Yuki"}
	verbs    = []string{"decided to migrate", "postponed", "reviewed", "rewrote", "benchmarked", "approved the budget for", "found a bug in", "documented", "deprecated", "paired on", "load-tested", "rolled back", "shipped", "estimated", "split up"}
	objects  = []string{"the billing service", "the search index", "the onboarding flow", "the mobile release", "the data pipeline", "the auth gateway", "the reporting dashboard", "the payment retries", "the cache layer", "the export job", "the email digest", "the audit log", "the image resizer", "the pricing page", "the sync engine", "the queue workers"}
	reasons  = []string{"after the latency review", "because the vendor raised prices", "to unblock the Q3 launch", "after two incidents last month", "at the customer's request", "to cut cloud spend", "before the security audit", "since the old library is unmaintained", "after the design review", "to simplify on-call"}
	projects = []string{"Atlas", "Borealis", "Cobalt", "Dune", "Ember", "Fjord", "Granite", "Harbor", "Iris", "Juniper", "Kestrel", "Lumen", "Mosaic", "Nimbus", "Onyx", "Prism"}
)

func pick(r *rand.Rand, s []string) string { return s[r.IntN(len(s))] }

func (g *generator) sentence() string {
	r := g.rng
	day := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, r.IntN(730)).Format("2006-01-02")
	return fmt.Sprintf("%s: %s %s %s for project %s %s (ticket %c%c-%d).", day, pick(r, people), pick(r, verbs), pick(r, objects),
		pick(r, projects), pick(r, reasons), 'A'+rune(r.IntN(26)), 'A'+rune(r.IntN(26)), 100+r.IntN(9900))
}

func (g *generator) unitVector(dim int) []float64 {
	v := make([]float64, dim)
	var norm float64
	for i := range v {
		v[i] = g.rng.NormFloat64()
		norm += v[i] * v[i]
	}
	norm = math.Sqrt(norm)
	for i := range v {
		v[i] /= norm
	}
	return v
}
