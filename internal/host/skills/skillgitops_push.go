package skills

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// The commit identity of a draft; the pull request itself is opened by the gh login.
var gitopsIdentity = map[string]string{"GIT_AUTHOR_NAME": "Arkism", "GIT_AUTHOR_EMAIL": "arkism@users.noreply.github.com",
	"GIT_COMMITTER_NAME": "Arkism", "GIT_COMMITTER_EMAIL": "arkism@users.noreply.github.com"}

// gitopsPush opens one pull request per drafted version the server lists.
func gitopsPush(o gitopsOpts) (host.Obj, error) {
	page, err := gitopsGet(o.url, o.token, fmt.Sprintf("/v1/skill-gitops/drafts?%s&limit=%d", o.query(), o.limit))
	if err != nil {
		return nil, err
	}
	drafts := asList(page["items"])
	if len(drafts) == 0 {
		return host.Obj{{Key: "state", Value: "idle"}}, nil
	}
	if _, err := syncCheckout(o.cfg); err != nil {
		return nil, err
	}
	branches, err := draftBranches()
	if err != nil {
		return nil, err
	}
	opened, failed := []any{}, host.Obj{}
	for _, raw := range drafts {
		d := asMap(raw)
		pr, err := pushDraft(o, d, branches)
		if err != nil {
			failed = append(failed, host.KV{Key: str(d["version_id"]), Value: failureCode(err)})
			continue
		}
		opened = append(opened, pr)
	}
	return host.Obj{{Key: "state", Value: "pushed"}, {Key: "pull_requests", Value: opened}, {Key: "failed", Value: failed}}, nil
}

// draftBranches maps each version id to the arkism/ branch already carrying it (its commit trailer),
// so a run that stopped after the push and before the record never pushes the version again.
func draftBranches() (map[string]string, error) {
	out, err := gitopsRun(gitopsCheckout(), nil, "git", "for-each-ref", "--format=%(refname)%1f%(contents)%1e", "refs/remotes/origin/arkism/")
	if err != nil {
		return nil, err
	}
	found := map[string]string{}
	for _, entry := range strings.Split(out, "\x1e") {
		ref, message, ok := strings.Cut(strings.TrimSpace(entry), "\x1f")
		if m := gitopsTrailer.FindStringSubmatch(message); ok && m != nil {
			found[m[1]] = strings.TrimPrefix(ref, "refs/remotes/origin/")
		}
	}
	return found, nil
}

func pushDraft(o gitopsOpts, d map[string]any, branches map[string]string) (host.Obj, error) {
	vid, sid := str(d["version_id"]), str(d["skill_id"])
	if !safeSkillPath(sid) || vid == "" {
		return nil, errors.New("unsafe skill id")
	}
	branch, ok := branches[vid]
	if !ok {
		files, err := draftFiles(o, vid)
		if err != nil {
			return nil, err
		}
		branch = "arkism/skill-" + draftBranchName(sid) + "-" + gitopsNow().Format("20060102T150405Z")
		if err := commitDraft(o.cfg, branch, sid, vid, files); err != nil {
			return nil, err
		}
	}
	prURL := ""
	if o.cfg.github {
		var err error
		if prURL, err = openDraftPR(o.cfg, branch, d); err != nil {
			return nil, err
		}
	}
	if _, err := syncPost(o.url, o.token, "/v1/skill-gitops/drafts/"+url.PathEscape(vid)+"/pr", map[string]any{"scope": o.scope, "url": prURL, "branch": branch}); err != nil {
		return nil, err
	}
	return host.Obj{{Key: "version_id", Value: vid}, {Key: "skill_id", Value: sid}, {Key: "branch", Value: branch}, {Key: "url", Value: prURL}}, nil
}

func draftBranchName(sid string) string {
	name := strings.Trim(gitopsNameRx.ReplaceAllString(sid, "-"), "-.")
	if len(name) > 120 {
		name = name[:120]
	}
	if name == "" {
		name = "draft"
	}
	return name
}

// safeSkillPath: a skill id is a relative folder path below the skills directory.
func safeSkillPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.Contains(p, ":") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." || part == ".git" {
			return false
		}
	}
	return true
}

// draftFiles are the version's SKILL.md and bundle files, from the server's skill zip.
func draftFiles(o gitopsOpts, vid string) (map[string][]byte, error) {
	res, err := gitopsGet(o.url, o.token, "/v1/skill_versions/"+url.PathEscape(vid)+"/zip?format=json&"+o.query())
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(str(res["content_base64"]))
	if err != nil {
		return nil, err
	}
	return draftZipFiles(data)
}

// draftZipFiles reads a skill zip (<name>/<path> entries). An entry that is absolute, climbs
// with "..", or would land outside the skill folder refuses the whole draft.
func draftZipFiles(data []byte) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rel, err := zipEntryRel(f.Name)
		if err != nil {
			return nil, err
		}
		if !safeSkillPath(rel) || rel == "OMITTED.txt" {
			continue
		}
		if files[rel], err = readZipFile(f); err != nil {
			return nil, err
		}
	}
	if files["SKILL.md"] == nil {
		return nil, errors.New("draft has no SKILL.md")
	}
	return files, nil
}

// zipEntryRel is the skill-folder path of a zip entry named <name>/<path>. An entry that is
// absolute or climbs with ".." is an error; one with no folder part gives "" (skipped).
func zipEntryRel(entry string) (string, error) {
	if strings.Contains(entry, "..") || strings.HasPrefix(entry, "/") || filepath.IsAbs(entry) || filepath.VolumeName(entry) != "" {
		return "", fmt.Errorf("draft zip entry %q is outside the skill folder", entry)
	}
	_, rel, _ := strings.Cut(entry, "/")
	if rel == "" {
		return "", nil
	}
	if _, err := containedPath("skill", rel); err != nil {
		return "", err
	}
	return rel, nil
}

// containedPath joins a slash path below base and refuses any result outside base.
func containedPath(base, rel string) (string, error) {
	p := filepath.Join(base, filepath.FromSlash(rel))
	back, err := filepath.Rel(base, p)
	if err != nil || back == "." || back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) || filepath.IsAbs(back) {
		return "", fmt.Errorf("path %q is outside %q", rel, base)
	}
	return p, nil
}

func readZipFile(f *zip.File) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, 4<<20))
}

// commitDraft writes the draft over its skill folder on a new branch from the configured branch and
// pushes that branch. It never force-pushes: an existing branch of the same name refuses the push.
func commitDraft(cfg gitopsConfig, branch, sid, vid string, files map[string][]byte) error {
	co := gitopsCheckout()
	if _, err := gitopsRun(co, nil, "git", "checkout", "--quiet", "--force", "--detach", "refs/remotes/origin/"+cfg.branch); err != nil {
		return err
	}
	if _, err := gitopsRun(co, nil, "git", "clean", "-ffdq"); err != nil {
		return err
	}
	rel := path.Join(cfg.dir, sid)
	target := filepath.Join(co, filepath.FromSlash(rel))
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	for name, body := range files {
		p, err := containedPath(target, name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			return err
		}
	}
	if _, err := gitopsRun(co, nil, "git", "add", "--all", "--", rel); err != nil {
		return err
	}
	message := fmt.Sprintf("skill(%s): Arkism draft\n\nArkism-Skill-Version: %s\n", sid, vid)
	if _, err := gitopsRun(co, gitopsIdentity, "git", "-c", "commit.gpgsign=false", "commit", "--quiet", "--allow-empty", "-m", message); err != nil {
		return err
	}
	_, err := gitopsRun(co, nil, "git", "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
	return err
}

// openDraftPR returns the pull request of the branch, opening it when there is none yet.
func openDraftPR(cfg gitopsConfig, branch string, d map[string]any) (string, error) {
	found, err := gitopsRun("", nil, "gh", "pr", "list", "--repo", cfg.repo, "--head", branch, "--state", "all", "--json", "url", "--jq", ".[0].url // \"\"")
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(found, "https://") {
		return found, nil
	}
	title := fmt.Sprintf("Skill draft: %s", str(d["skill_id"]))
	created, err := gitopsRun("", nil, "gh", "pr", "create", "--repo", cfg.repo, "--head", branch, "--base", cfg.branch, "--title", title, "--body", draftPRBody(d))
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(created, "https://") {
		return "", errors.New("gh pr create gave no URL")
	}
	return strings.Fields(created)[0], nil
}

// draftPRBody describes the draft's source and evidence by id; it never copies lesson text.
func draftPRBody(d map[string]any) string {
	var b strings.Builder
	b.WriteString("Arkism drafted this skill version from repeated lessons. Merging this pull request approves it: the next `arkism skill-gitops pull` makes it the active version (approver `git merge <sha>`), and it stays reversible by rollback.\n\n")
	b.WriteString("이 PR을 병합하면 승인으로 보고 다음 동기화에서 바로 활성화합니다.\n\n")
	fmt.Fprintf(&b, "- Skill: `%s`\n- Version: `%s` (%s)\n", str(d["skill_id"]), str(d["version_id"]), str(d["status"]))
	if base := str(d["base_version"]); base != "" {
		fmt.Fprintf(&b, "- Replaces: `%s`\n", base)
	}
	if g := asMap(d["generator"]); g != nil {
		fmt.Fprintf(&b, "- Source: model `%s`, prompt `%s`, pipeline `%s`\n", str(g["model"]), str(g["prompt_version"]), str(g["pipeline_version"]))
	}
	evidence := asList(d["evidence"])
	fmt.Fprintf(&b, "- Evidence: %d lesson relations, %d sources\n", len(evidence), len(asList(d["source_ids"])))
	for _, raw := range evidence {
		ref := asMap(raw)
		fmt.Fprintf(&b, "  - `%s/%s`\n", str(ref["collection"]), str(ref["id"]))
	}
	if p := str(d["problem"]); p != "" {
		fmt.Fprintf(&b, "\nProblem: %s\n", p)
	}
	fmt.Fprintf(&b, "\nDescription: %s\n", str(d["description"]))
	return b.String()
}
