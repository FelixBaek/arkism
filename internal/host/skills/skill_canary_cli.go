package skills

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

const skillCanaryUsage = `Skill canaries: serve an approved candidate to a share of sessions, then
promote it or roll it back from the recorded runs of both arms. Approve the candidate
without making it active first: arkism skill-review approve SKILL_ID@N --no-apply

  arkism skills canary start SKILL_ID --candidate VERSION_ID --runtime RUNTIME --weight 0..100
                             [--days 14] [--event-id ID]
  arkism skills canary evaluate SKILL_ID [--min-samples 30] [--margin 0.05]
                             [--token-margin 0.25] [--dry-run]

evaluate promotes the canary when both arms have at least --min-samples runs and its
success rate is at most --margin lower and its injected tokens at most --token-margin
(relative) higher than stable; otherwise it stops the canary. --dry-run only reports.
The server also evaluates a running canary by itself with these defaults, every 6 hours
unless MEMORY_SKILL_CANARY_EVAL_EVERY says otherwise (0: never), so a canary you start can
become the active version, or stop, without another question.
A promotion is undone with the skill's rollback; a stopped canary can be started again.
Needs ARKISM_URL, ARKISM_API_TOKEN (a person's token) and ARKISM_SKILL_SCOPE.
`

func skillCanaryMain(args []string, stdout, stderr io.Writer) int {
	if slices.Contains(args, "-h") || slices.Contains(args, "--help") {
		_, _ = io.WriteString(stdout, skillCanaryUsage)
		return 0
	}
	if len(args) == 0 || (args[0] != "start" && args[0] != "evaluate") {
		fmt.Fprint(stderr, skillCanaryUsage)
		return 2
	}
	var (
		payload map[string]any
		path    string
		ok      bool
	)
	if args[0] == "start" {
		path, payload, ok = canaryStartArgs(args[1:], stderr)
	} else {
		path, payload, ok = canaryEvaluateArgs(args[1:], stderr)
	}
	if !ok {
		return 2
	}
	c, err := cliClient()
	var out map[string]any
	if err == nil {
		payload["scope"] = c.scope
		out, err = c.post(path, payload)
	}
	if err != nil {
		fmt.Fprintln(stderr, host.WithServerReason(err))
		return 1
	}
	printJSON(stdout, out, 2)
	return 0
}

func canaryStartArgs(args []string, stderr io.Writer) (string, map[string]any, bool) {
	p := newArgs("skills canary start", stderr)
	candidate, runtime, event := p.str("--candidate", ""), p.str("--runtime", ""), p.str("--event-id", "canary-"+randHex(8))
	weight, days := p.int("--weight", -1), p.int("--days", 14)
	if !p.parse(args, 1, 1) || !p.need("--candidate", "--runtime") || !p.choice("--runtime", *runtime, canaryRuntimes) {
		return "", nil, false
	}
	if *weight < 0 || *weight > 100 || *days < 1 || *days > 90 {
		return "", nil, p.fail("--weight must be 0..100 and --days 1..90")
	}
	return "/v1/skills/" + pyQuote(p.pos[0]) + "/canary", map[string]any{"event_id": *event, "candidate_id": *candidate, "runtime": *runtime,
		"traffic_weight": *weight, "ends_at": time.Now().UTC().Add(time.Duration(*days) * 24 * time.Hour).Format(time.RFC3339)}, true
}

func canaryEvaluateArgs(args []string, stderr io.Writer) (string, map[string]any, bool) {
	p := newArgs("skills canary evaluate", stderr)
	minSamples := p.int("--min-samples", 30)
	margin, tokenMargin := p.str("--margin", "0.05"), p.str("--token-margin", "0.25")
	dryRun := p.flag("--dry-run")
	if !p.parse(args, 1, 1) {
		return "", nil, false
	}
	m, err := strconv.ParseFloat(*margin, 64)
	tm, err2 := strconv.ParseFloat(*tokenMargin, 64)
	if err = errors.Join(err, err2); err != nil || *minSamples < 1 {
		return "", nil, p.fail("--min-samples must be a positive integer; --margin and --token-margin numbers")
	}
	return "/v1/skills/" + pyQuote(p.pos[0]) + "/canary/evaluate", map[string]any{"min_samples": *minSamples, "margin": m, "token_margin": tm, "dry_run": *dryRun}, true
}
