package eval

import (
	"net/url"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// TraceSummary is what the server itself recorded for the arkism condition's calls in
// retrieval_traces (GET /v1/retrieval-traces): latency inside the server and its own token estimate.
type TraceSummary struct {
	Matched            int      `json:"matched"`
	LatencyMSP50       *float64 `json:"latency_ms_p50"`
	LatencyMSP95       *float64 `json:"latency_ms_p95"`
	MeanEstimatedToken *float64 `json:"mean_estimated_tokens"`
}

type traceRow struct {
	kind, query string
	tokens      float64
	latencyMS   float64
	at          time.Time
}

const (
	tracePages = 20
	// traceSkew tolerates a server clock slightly behind this machine's.
	traceSkew = 5 * time.Second
)

// traceLister pages the space's traces newest first; tests replace it.
type traceLister func(cursor string) (rows []traceRow, next string, err error)

func serverTraces(timeout time.Duration) traceLister {
	return func(cursor string) ([]traceRow, string, error) {
		q, _ := url.ParseQuery(scopeQuery())
		q.Set("limit", "200")
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		res, err := host.Get("/v1/retrieval-traces?"+q.Encode(), timeout)
		if err != nil {
			return nil, "", err
		}
		items, _ := res["items"].([]any)
		rows := make([]traceRow, 0, len(items))
		for _, raw := range items {
			rows = append(rows, toTraceRow(raw))
		}
		return rows, str(res["next_cursor"]), nil
	}
}

func toTraceRow(raw any) traceRow {
	item, _ := raw.(map[string]any)
	at, _ := time.Parse(time.RFC3339Nano, str(item["created_at"]))
	return traceRow{kind: str(item["kind"]), query: str(item["query"]), tokens: number(item["estimated_tokens"]),
		latencyMS: number(item["latency_ms"]), at: at}
}

// collectTraces keeps the newest trace per (kind, query) written since the run started. A trace is
// written in the background and may be dropped under load, so Matched can be below the query count.
func collectTraces(list traceLister, since time.Time) (map[[2]string]traceRow, error) {
	found := map[[2]string]traceRow{}
	cursor := ""
	for range tracePages {
		rows, next, err := list(cursor)
		if err != nil {
			return found, err
		}
		if addTraces(found, rows, since.Add(-traceSkew)) || next == "" {
			break
		}
		cursor = next
	}
	return found, nil
}

// addTraces adds rows not older than since; it reports whether an older row was reached.
func addTraces(found map[[2]string]traceRow, rows []traceRow, since time.Time) bool {
	for _, row := range rows {
		if row.at.Before(since) {
			return true
		}
		key := [2]string{row.kind, row.query}
		if _, seen := found[key]; !seen {
			found[key] = row
		}
	}
	return false
}

func summarizeTraces(found map[[2]string]traceRow, queries []Query) *TraceSummary {
	var latencies, tokens []float64
	for _, q := range queries {
		if row, ok := found[[2]string{q.Kind, traceQuery(q.Query)}]; ok {
			latencies = append(latencies, row.latencyMS)
			tokens = append(tokens, row.tokens)
		}
	}
	return &TraceSummary{Matched: len(latencies), LatencyMSP50: ptr(Percentile(latencies, 50)),
		LatencyMSP95: ptr(Percentile(latencies, 95)), MeanEstimatedToken: ptr(Mean(tokens))}
}

func ptr(v float64, ok bool) *float64 {
	if !ok {
		return nil
	}
	return &v
}

// traceQuery is the trace's query text as the server keeps it (its CHECK cuts at 512 characters).
func traceQuery(q string) string {
	if r := []rune(q); len(r) > 512 {
		return string(r[:512])
	}
	return q
}
