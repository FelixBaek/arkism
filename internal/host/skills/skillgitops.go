package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// arkism skill-gitops: a Git repository's skills directory is the reviewed source of skills (V3 plan
// 9-1). It runs on the host because gh and its credentials (gh's own keyring login) live here; no
// token is read, stored or printed by this command.
//
//	push  exports each drafted skill version the server lists (GET /v1/skill-gitops/drafts) to a new
//	      branch arkism/skill-<name>-<UTC time> and opens a pull request; it records the pull request on
//	      the version, and a version whose branch already exists is never pushed twice.
//	pull  fetches the branch and, when it moved or a webhook push is queued, imports the changed skills
//	      with the sync-skills import and asks the server to activate them: merging is the approval.
//	      A skill folder the branch no longer has is retired.
//
// Without ARKISM_SKILLS_REPO both print {"state": "off"} and do nothing.
func init() { host.Register("skill-gitops", gitopsMain) }

type gitopsConfig struct {
	repo, branch, dir, remote string
	github                    bool
}

var (
	gitopsRepoRx   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
	gitopsBranchRx = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
	gitopsTrailer  = regexp.MustCompile(`(?m)^Arkism-Skill-Version: (\S+)$`)
	gitopsNameRx   = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	// gitopsPullEvery spaces the fetches when no webhook push is queued.
	gitopsPullEvery = 10 * time.Minute
	gitopsDir       = func() string { return host.Env("ARKISM_SKILLS_GITOPS_STATE", filepath.Join(syncCacheDir, "gitops")) }
	// gitopsRun runs git or gh (a test seam); gitopsGet is the hub read.
	gitopsRun = runGitops
	gitopsGet = getHub
	gitopsNow = func() time.Time { return time.Now().UTC() }
)

func gitopsConfigFromEnv() (gitopsConfig, error) {
	repo := strings.TrimSpace(os.Getenv("ARKISM_SKILLS_REPO"))
	if repo == "" {
		return gitopsConfig{}, nil
	}
	c := gitopsConfig{repo: repo, branch: strings.TrimSpace(host.Env("ARKISM_SKILLS_REPO_BRANCH", "main")),
		dir: strings.Trim(filepath.ToSlash(strings.TrimSpace(host.Env("ARKISM_SKILLS_REPO_DIR", "skills"))), "/")}
	if !gitopsBranchRx.MatchString(c.branch) || strings.Contains(c.branch, "..") || strings.Contains(c.dir, "..") {
		return gitopsConfig{}, errors.New("ARKISM_SKILLS_REPO_BRANCH or ARKISM_SKILLS_REPO_DIR is not a plain name")
	}
	if gitopsRepoRx.MatchString(repo) && !isDir(repo) {
		c.github = true
		c.remote = strings.TrimRight(host.Env("ARKISM_GIT_REMOTE", "https://github.com"), "/") + "/" + repo + ".git"
		return c, nil
	}
	c.remote = expand(repo)
	if !isDir(c.remote) {
		return gitopsConfig{}, errors.New("ARKISM_SKILLS_REPO is neither owner/name nor a local repository folder")
	}
	return c, nil
}

func runGitops(dir string, env map[string]string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir, cmd.Stderr = dir, io.Discard
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1")
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.Output()
	if err != nil {
		// Never the command's output: it may name a remote with credentials in it.
		return "", fmt.Errorf("%s %s failed", args[0], gitopsVerb(args))
	}
	return strings.TrimSpace(string(out)), nil
}

func gitopsVerb(args []string) string {
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") && !strings.Contains(a, "=") {
			return a
		}
	}
	return ""
}

func getHub(base, token, path string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return host.DoJSON(http.DefaultClient, req)
}

// gitopsOpts is one run: the server, its owner token and the skills scope.
type gitopsOpts struct {
	cfg        gitopsConfig
	url, token string
	scope      map[string]any
	force      bool
	limit      int
}

func (o gitopsOpts) query() string {
	q := url.Values{}
	for _, k := range []string{"workspace_id", "project_id", "user_id", "agent_id"} {
		if v := str(o.scope[k]); v != "" {
			q.Set(k, v)
		}
	}
	return q.Encode()
}

func gitopsMain(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	p := newArgs("skill-gitops", stderr)
	base := p.str("--url", host.ClientSetting("ARKISM_URL", host.DefaultURL))
	tokenFile := p.str("--token-file", host.Env("ARKISM_TOKEN_FILE", "/srv/arkism/config/owner.token"))
	workspace := p.str("--workspace", "default")
	project := p.str("--project", "default")
	user := p.str("--user", "management:owner")
	limit := p.int("--limit", 20)
	force := p.flag("--force")
	if !p.parse(args, 1, 1) || !p.choice("command", p.pos[0], []string{"push", "pull"}) {
		return 2
	}
	out, err := gitopsCommand(p.pos[0], *base, *tokenFile, map[string]any{"workspace_id": *workspace, "project_id": *project, "user_id": *user, "agent_id": ""}, *force, *limit)
	if err != nil {
		fmt.Fprintln(stderr, "arkism skill-gitops:", err)
		return 1
	}
	_, _ = io.WriteString(stdout, host.MustDumps(out, host.DumpOpts{NoASCII: true})+"\n")
	if failed, ok := out.Get("failed"); ok && len(failed.(host.Obj)) > 0 {
		return 1
	}
	return 0
}

func gitopsCommand(command, base, tokenFile string, scope map[string]any, force bool, limit int) (host.Obj, error) {
	cfg, err := gitopsConfigFromEnv()
	if err != nil {
		return nil, err
	}
	if cfg.repo == "" {
		return host.Obj{{Key: "state", Value: "off"}}, nil
	}
	token, err := readToken(tokenFile)
	if err != nil {
		return nil, err
	}
	o := gitopsOpts{cfg: cfg, url: base, token: token, scope: scope, force: force, limit: max(1, min(limit, 200))}
	if command == "push" {
		return gitopsPush(o)
	}
	return gitopsPull(o)
}

// gitopsState is what the last pull synced: the commit and the skill folders it had.
type gitopsState struct {
	Head      string    `json:"head"`
	Skills    []string  `json:"skills"`
	FetchedAt time.Time `json:"fetched_at"`
}

func gitopsStatePath() string { return filepath.Join(gitopsDir(), "state.json") }

func loadGitopsState() gitopsState {
	var st gitopsState
	raw, err := os.ReadFile(gitopsStatePath())
	if err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	return st
}

func saveGitopsState(st gitopsState) error {
	if err := os.MkdirAll(gitopsDir(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(gitopsStatePath(), []byte(host.MustDumps(st, host.DumpOpts{SortKeys: true})), 0o600)
}

func gitopsCheckout() string { return filepath.Join(gitopsDir(), "checkout") }

// syncCheckout clones the repository once, then fetches the branch (and the arkism/ draft branches)
// and checks the branch head out detached. It returns that commit.
func syncCheckout(cfg gitopsConfig) (string, error) {
	co := gitopsCheckout()
	if !isDir(filepath.Join(co, ".git")) {
		if err := os.MkdirAll(gitopsDir(), 0o700); err != nil {
			return "", err
		}
		if _, err := gitopsRun(gitopsDir(), nil, "git", "clone", "--quiet", "--no-checkout", cfg.remote, co); err != nil {
			return "", err
		}
	}
	refspecs := []string{"+refs/heads/" + cfg.branch + ":refs/remotes/origin/" + cfg.branch, "+refs/heads/arkism/*:refs/remotes/origin/arkism/*"}
	if _, err := gitopsRun(co, nil, append([]string{"git", "fetch", "--quiet", "--prune", "origin"}, refspecs...)...); err != nil {
		return "", err
	}
	if _, err := gitopsRun(co, nil, "git", "checkout", "--quiet", "--force", "--detach", "refs/remotes/origin/"+cfg.branch); err != nil {
		return "", err
	}
	if _, err := gitopsRun(co, nil, "git", "clean", "-ffdq"); err != nil {
		return "", err
	}
	head, err := gitopsRun(co, nil, "git", "rev-parse", "HEAD")
	if err != nil || !shaRx.MatchString(head) {
		return "", cmpErr(err, errors.New("git rev-parse gave no commit"))
	}
	return head, nil
}

func cmpErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

// gitopsPull syncs the merged skills when the branch moved, a webhook push is queued, or --force.
func gitopsPull(o gitopsOpts) (host.Obj, error) {
	status, err := gitopsGet(o.url, o.token, "/v1/skill-gitops/status?"+o.query())
	if err != nil {
		return nil, err
	}
	requested := len(asList(status["pending"])) > 0
	st := loadGitopsState()
	if !requested && !o.force && gitopsNow().Sub(st.FetchedAt) < gitopsPullEvery {
		return host.Obj{{Key: "state", Value: "idle"}}, nil
	}
	head, err := syncCheckout(o.cfg)
	if err != nil {
		return nil, err
	}
	st.FetchedAt = gitopsNow()
	if head == st.Head && !requested && !o.force {
		return host.Obj{{Key: "state", Value: "up_to_date"}, {Key: "commit", Value: head}}, saveGitopsState(st)
	}
	plan, err := planGitopsPull(o, st, head)
	if err != nil {
		return nil, err
	}
	result, err := syncPost(o.url, o.token, "/v1/skill-gitops/apply", map[string]any{"scope": o.scope, "repository": o.cfg.repo, "commit_sha": head,
		"activate": plan.activate, "retire": plan.retire})
	if err != nil {
		return nil, err
	}
	st.Head, st.Skills = head, plan.recorded()
	if err := saveGitopsState(st); err != nil {
		return nil, err
	}
	return plan.summary(head, result), nil
}

// gitopsPlan is one pull: what to activate, retire, and what was refused before reaching the server.
type gitopsPlan struct {
	activate []any
	retire   []string
	present  []string
	retry    []string // re-added skills refused this time: left out of the record, tried again
	refused  host.Obj
	failed   host.Obj
	imported int
}

func planGitopsPull(o gitopsOpts, st gitopsState, head string) (*gitopsPlan, error) {
	root := filepath.Join(gitopsCheckout(), filepath.FromSlash(o.cfg.dir))
	rows := map[string]map[string]any{}
	plan := &gitopsPlan{refused: host.Obj{}, failed: host.Obj{}, activate: []any{}, retire: []string{}}
	for _, row := range discover([]skillRoot{{"agent-skills", root, "generic"}}) {
		sid := str(row["skill_id"])
		plan.present = append(plan.present, sid)
		if !truthy(row["has_frontmatter"]) {
			plan.refused = append(plan.refused, host.KV{Key: sid, Value: "invalid_skill"})
			continue
		}
		rows[sid] = row
	}
	slices.Sort(plan.present)
	for _, gone := range st.Skills {
		if st.Head != "" && !slices.Contains(plan.present, gone) {
			plan.retire = append(plan.retire, gone)
		}
	}
	return plan, plan.importChanged(o, st, head, rows)
}

func (p *gitopsPlan) importChanged(o gitopsOpts, st gitopsState, head string, rows map[string]map[string]any) error {
	for _, sid := range sortedKeys(rows) {
		if b, err := captureBundle(str(rows[sid]["path"]), str(rows[sid]["inventory_root"]), str(rows[sid]["content_hash"])); err == nil {
			rows[sid]["bundle"] = b
		} else {
			p.failed = append(p.failed, host.KV{Key: sid, Value: "bundle_capture_failed"})
			delete(rows, sid)
		}
	}
	current, err := syncRunResolve(o.url, o.token, o.scope, sortedKeys(rows))
	if err != nil {
		return err
	}
	known, err := knownAnalyses()
	if err != nil {
		return err
	}
	reviewed, err := reviewedRows()
	if err != nil {
		return err
	}
	for _, sid := range sortedKeys(rows) {
		if err := p.importOne(o, st, head, sid, rows[sid], current[sid], known, reviewed); err != nil {
			return err
		}
	}
	return nil
}

// importOne imports one skill folder unless the server already serves it. A skill the owner retired
// while its folder stayed in the repository stays retired; a folder added again restores it.
func (p *gitopsPlan) importOne(o gitopsOpts, st gitopsState, head, sid string, row, current map[string]any, known map[analysisKey]map[string]any, reviewed host.Obj) error {
	deprecated, back := current["error"] == "skill_deprecated", readded(st, sid, current)
	switch {
	case deprecated && !back:
		return nil
	case !deprecated && bundleMatches(current, str(row["content_hash"]), row["bundle"].(map[string]any)):
		return nil
	case back && truthy(row["credential_like"]):
		p.retryLater(sid, "secret_detected")
		return nil
	case truthy(row["credential_like"]):
		p.refused = append(p.refused, host.KV{Key: sid, Value: "secret_detected"})
		return nil
	}
	result, err := p.importVersion(o, head, sid, row, current, known, reviewed, back)
	if err != nil || result == nil {
		return err
	}
	p.imported++
	p.activate = append(p.activate, map[string]any{"skill_id": sid, "version_id": str(asMap(result["record"])["id"])})
	return nil
}

// importVersion imports the folder as a candidate version, switching a re-added
// skill back on first; a refusal is recorded and answers nil, nil.
func (p *gitopsPlan) importVersion(o gitopsOpts, head, sid string, row, current map[string]any, known map[analysisKey]map[string]any, reviewed host.Obj, back bool) (map[string]any, error) {
	updated := []any{}
	analysis, _, err := syncAnalysis(sid, row, current, known, reviewed, &updated)
	if errors.Is(err, errNotConfigured) {
		return nil, err
	}
	if err == nil && back {
		err = setGitopsAvailability(o, sid, "active")
	}
	var result map[string]any
	if err == nil {
		result, _, err = syncImport(sid, row, analysis, o.scope, o.url, o.token, syncOrigin{repository: o.cfg.repo, commit: head})
	}
	switch {
	case err == nil:
		return result, nil
	case back:
		_ = setGitopsAvailability(o, sid, "deprecated") // best effort: a failure leaves it on with its last version
		p.retryLater(sid, failureCode(err))
	default:
		p.refused = append(p.refused, host.KV{Key: sid, Value: failureCode(err)})
	}
	return nil, nil
}

func (p *gitopsPlan) summary(head string, result map[string]any) host.Obj {
	states := map[string][]any{}
	for _, raw := range asList(result["items"]) {
		item := asMap(raw)
		if item["state"] == "refused" {
			p.refused = append(p.refused, host.KV{Key: str(item["skill_id"]), Value: item["reason"]})
			continue
		}
		states[str(item["state"])] = append(states[str(item["state"])], item["skill_id"])
	}
	out := host.Obj{{Key: "state", Value: "synced"}, {Key: "commit", Value: head}, {Key: "approver", Value: result["approver"]}, {Key: "imported", Value: p.imported}}
	for _, k := range []string{"activated", "already_active", "retired", "already_retired"} {
		out = append(out, host.KV{Key: k, Value: orAnyList(states[k])})
	}
	return append(out, host.KV{Key: "refused", Value: p.refused}, host.KV{Key: "failed", Value: p.failed})
}

func orAnyList(l []any) []any {
	if l == nil {
		return []any{}
	}
	return l
}
