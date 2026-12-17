package eval

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

func init() { host.Register("eval", evalMain) }

const tokenNote = "estimated with host.EstimateTokens over the injected text: recalled memory text, the route answer as JSON, or the whole static file"

// traceWait lets the server's background trace writes (2 s deadline) land before they are read.
const traceWait = 2500 * time.Millisecond

type options struct {
	queries      string
	conditions   string
	static       string
	staticIDs    string
	jsonOut      string
	serverTraces bool
	timeout      time.Duration
}

// deps are the parts tests replace: the server, the trace reader and the clock.
type deps struct {
	backend Backend
	traces  traceLister
	now     func() time.Time
	sleep   func(time.Duration)
}

func evalMain(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	opts, err := parseFlags(args, stderr)
	if err != nil {
		return 2
	}
	d := deps{backend: newServerBackend(opts.timeout), traces: serverTraces(opts.timeout), now: time.Now, sleep: time.Sleep}
	return run(opts, d, stdout, stderr)
}

func parseFlags(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.queries, "queries", "", "query file (.json, .yaml or .yml): a list of {id, query, kind: recall|skill_route, k, expected_ids|expected_skill_ids}")
	fs.StringVar(&o.conditions, "conditions", "", "comma-separated conditions among none,static,arkism (default: none,arkism, plus static when --static is given)")
	fs.StringVar(&o.static, "static", "", "static guidance file injected whole on every query (condition static)")
	fs.StringVar(&o.staticIDs, "static-ids", "", "comma-separated memory or skill ids the static file covers; without them the static condition finds nothing")
	fs.StringVar(&o.jsonOut, "json", "", "write the report as JSON to this file")
	fs.BoolVar(&o.serverTraces, "server-traces", false, "also read the server's own latency and token estimate from GET /v1/retrieval-traces (human token)")
	fs.DurationVar(&o.timeout, "timeout", 30*time.Second, "per-request timeout")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if o.queries == "" || fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: arkism eval --queries FILE [--conditions none,static,arkism] [--static FILE] [--static-ids IDS] [--json OUT] [--server-traces]")
		return o, errors.New("usage")
	}
	return o, nil
}

func run(opts options, d deps, stdout, stderr io.Writer) int {
	queries, err := LoadQueries(opts.queries)
	if err != nil {
		fmt.Fprintln(stderr, "eval:", err)
		return 2
	}
	conds, err := buildConditions(opts, d)
	if err != nil {
		fmt.Fprintln(stderr, "eval:", err)
		return 2
	}
	rep := Report{Schema: ReportSchema, GeneratedAt: d.now().UTC().Format(time.RFC3339), QueryFile: filepath.Base(opts.queries),
		TokenNote: tokenNote, TaskSuccess: TaskSuccessNote}
	failed := false
	for _, c := range conds {
		cr := runCondition(c, queries, opts, d, stderr)
		failed = failed || cr.Summary.Errors > 0
		rep.Conditions = append(rep.Conditions, cr)
	}
	if err := emit(rep, opts.jsonOut, stdout); err != nil {
		fmt.Fprintln(stderr, "eval:", err)
		return 1
	}
	if failed {
		return 1
	}
	return 0
}

func runCondition(c Condition, queries []Query, opts options, d deps, stderr io.Writer) ConditionReport {
	started := d.now()
	results := make([]result, 0, len(queries))
	for _, q := range queries {
		a, err := c.Answer(q)
		if err != nil {
			fmt.Fprintf(stderr, "eval: %s %s: %v\n", c.Name(), q.ID, err)
		}
		results = append(results, score(q, a, err))
	}
	cr := conditionReport(c.Name(), results)
	if opts.serverTraces && c.Name() == CondArkism {
		d.sleep(traceWait)
		found, err := collectTraces(d.traces, started)
		if err != nil {
			fmt.Fprintln(stderr, "eval: server traces:", err)
		}
		cr.ServerTraces = summarizeTraces(found, queries)
	}
	return cr
}

func buildConditions(opts options, d deps) ([]Condition, error) {
	names := opts.conditions
	if names == "" {
		names = CondNone + "," + CondArkism
		if opts.static != "" {
			names = CondNone + "," + CondStatic + "," + CondArkism
		}
	}
	var out []Condition
	for _, name := range strings.Split(names, ",") {
		c, err := condition(strings.TrimSpace(name), opts, d)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func condition(name string, opts options, d deps) (Condition, error) {
	switch name {
	case CondNone:
		return noMemory{}, nil
	case CondStatic:
		if opts.static == "" {
			return nil, errors.New("the static condition needs --static FILE")
		}
		text, err := os.ReadFile(opts.static)
		if err != nil {
			return nil, err
		}
		return newStatic(string(text), splitIDs(opts.staticIDs)), nil
	case CondArkism:
		return arkism{backend: d.backend, now: d.now}, nil
	}
	return nil, fmt.Errorf("unknown condition %q (use none, static or arkism)", name)
}

func splitIDs(s string) []string {
	var ids []string
	for _, id := range strings.Split(s, ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func emit(rep Report, jsonOut string, stdout io.Writer) error {
	if err := WriteTable(stdout, rep); err != nil {
		return err
	}
	if jsonOut == "" {
		return nil
	}
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(jsonOut, append(raw, '\n'), 0o644)
}
