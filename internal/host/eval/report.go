package eval

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"
)

// ReportSchema names the JSON layout; bump it when a field changes meaning.
const ReportSchema = "arkism-eval/v1"

// TaskSuccessNote is printed and written in every report: this command measures retrieval only.
const TaskSuccessNote = "not measured: no LLM judge runs here; the numbers are retrieval quality and cost only"

// Summary is one condition's numbers over a set of queries. A pointer is null when the number
// does not apply (no call was made, or the injected block is unranked).
type Summary struct {
	Queries            int      `json:"queries"`
	Errors             int      `json:"errors"`
	RecallAtK          float64  `json:"recall_at_k"`
	MRR                *float64 `json:"mrr"`
	MeanInjectedTokens float64  `json:"mean_injected_tokens"`
	LatencyMSP50       *float64 `json:"latency_ms_p50"`
	LatencyMSP95       *float64 `json:"latency_ms_p95"`
}

// ConditionReport is one condition: overall and per query kind.
type ConditionReport struct {
	Condition    string             `json:"condition"`
	Retrieval    bool               `json:"retrieval"`
	Summary      Summary            `json:"summary"`
	ByKind       map[string]Summary `json:"by_kind"`
	ServerTraces *TraceSummary      `json:"server_traces,omitempty"`
	Note         string             `json:"note,omitempty"`
}

// Report is the JSON written for CI.
type Report struct {
	Schema      string            `json:"schema"`
	GeneratedAt string            `json:"generated_at"`
	QueryFile   string            `json:"query_file"`
	TokenNote   string            `json:"token_estimate"`
	TaskSuccess string            `json:"task_success"`
	Conditions  []ConditionReport `json:"conditions"`
}

// result is one query's outcome under one condition.
type result struct {
	kind   string
	answer Answer
	recall float64
	rr     float64
	err    error
}

func score(q Query, a Answer, err error) result {
	r := result{kind: q.Kind, answer: a, err: err}
	if err != nil {
		return r // a failed call found nothing: it stays in the denominator with 0
	}
	k := q.K
	if a.Unranked {
		k = 0
	}
	r.recall = RecallAtK(a.Ranked, q.Expected(), k)
	r.rr = ReciprocalRank(a.Ranked, q.Expected(), k)
	return r
}

func summarize(results []result) Summary {
	s := Summary{Queries: len(results)}
	var recalls, rrs, tokens, latencies []float64
	unranked := false
	for _, r := range results {
		recalls = append(recalls, r.recall)
		rrs = append(rrs, r.rr)
		unranked = unranked || r.answer.Unranked
		if r.err != nil {
			s.Errors++
			continue
		}
		tokens = append(tokens, float64(r.answer.Tokens))
		if r.answer.Called {
			latencies = append(latencies, float64(r.answer.Latency)/float64(time.Millisecond))
		}
	}
	s.RecallAtK, _ = Mean(recalls)
	s.MeanInjectedTokens, _ = Mean(tokens)
	if !unranked {
		s.MRR = ptr(Mean(rrs))
	}
	s.LatencyMSP50 = ptr(Percentile(latencies, 50))
	s.LatencyMSP95 = ptr(Percentile(latencies, 95))
	return s
}

func conditionReport(name string, results []result) ConditionReport {
	byKind := map[string][]result{}
	for _, r := range results {
		byKind[r.kind] = append(byKind[r.kind], r)
	}
	out := ConditionReport{Condition: name, Retrieval: name == CondArkism, Summary: summarize(results),
		ByKind: map[string]Summary{}, Note: conditionNotes[name]}
	for kind, rs := range byKind {
		out.ByKind[kind] = summarize(rs)
	}
	return out
}

var conditionNotes = map[string]string{
	CondNone:   "zero baseline: nothing is injected, so no expected id can be found",
	CondStatic: "the whole static file is injected every time; recall counts the ids declared with --static-ids, unranked (k and MRR do not apply)",
}

// WriteTable prints one row per condition and the task-success disclaimer.
func WriteTable(w io.Writer, rep Report) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "condition\tqueries\trecall@k\tmrr\tmean_tokens\tp50_ms\tp95_ms\terrors")
	for _, c := range rep.Conditions {
		s := c.Summary
		fmt.Fprintf(tw, "%s\t%d\t%.3f\t%s\t%.1f\t%s\t%s\t%d\n", c.Condition, s.Queries, s.RecallAtK, opt(s.MRR, "%.3f"),
			s.MeanInjectedTokens, opt(s.LatencyMSP50, "%.1f"), opt(s.LatencyMSP95, "%.1f"), s.Errors)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, line := range footnotes(rep) {
		fmt.Fprintln(w, line)
	}
	return nil
}

func footnotes(rep Report) []string {
	lines := []string{}
	for _, c := range rep.Conditions {
		if c.Note != "" {
			lines = append(lines, "- "+c.Condition+": "+c.Note)
		}
		if t := c.ServerTraces; t != nil {
			lines = append(lines, fmt.Sprintf("- %s server traces: %d matched, p50 %s ms, p95 %s ms, mean tokens %s",
				c.Condition, t.Matched, opt(t.LatencyMSP50, "%.1f"), opt(t.LatencyMSP95, "%.1f"), opt(t.MeanEstimatedToken, "%.1f")))
		}
	}
	return append(lines, "- tokens: "+rep.TokenNote, "- task success: "+rep.TaskSuccess)
}

func opt(v *float64, format string) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf(format, *v)
}
