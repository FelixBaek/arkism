package memory

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

func skillGitopsRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("POST /v1/webhooks/git", s.gitWebhookHTTP)
	mux.HandleFunc("GET /v1/skill-gitops/status", func(w http.ResponseWriter, r *http.Request) {
		scope, err := parseSourceTraceQuery(r.URL.RawQuery)
		if err != nil {
			respond(w, nil, err)
			return
		}
		out, err := s.SkillGitopsStatus(r.Context(), bearer(r), scope)
		respond(w, out, err)
	})
	mux.HandleFunc("GET /v1/skill-gitops/drafts", func(w http.ResponseWriter, r *http.Request) {
		scope, limit, err := parseSkillGitDraftQuery(r.URL.RawQuery)
		if err != nil {
			respond(w, nil, err)
			return
		}
		out, err := s.ListSkillGitDrafts(r.Context(), bearer(r), scope, limit)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /v1/skill-gitops/drafts/{id}/pr", func(w http.ResponseWriter, r *http.Request) {
		var in SkillGitPRInput
		if !decode(w, r, &in) {
			return
		}
		out, err := s.RecordSkillGitPR(r.Context(), bearer(r), r.PathValue("id"), in)
		respond(w, out, err)
	})
	mux.HandleFunc("POST /v1/skill-gitops/apply", func(w http.ResponseWriter, r *http.Request) {
		var in SkillGitMergeInput
		if !decode(w, r, &in) {
			return
		}
		out, err := s.ApplySkillGitMerge(r.Context(), bearer(r), in)
		respond(w, out, err)
	})
}

func parseSkillGitDraftQuery(raw string) (Scope, int, error) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return Scope{}, 0, ErrInvalid
	}
	limit := 50
	if v := q.Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 200 || len(q["limit"]) != 1 {
			return Scope{}, 0, ErrInvalid
		}
	}
	q.Del("limit")
	scope, err := parseSourceTraceQuery(q.Encode())
	return scope, limit, err
}

const maxGitWebhookBytes = 1 << 20

// GitWebhookResult says whether a delivery queued a skills sync, and why not.
type GitWebhookResult struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
	Commit   string `json:"commit,omitempty"`
}

// gitWebhookHTTP takes a GitHub push delivery. It is a public route: the X-Hub-Signature-256 HMAC
// over the raw body with ARKISM_GIT_WEBHOOK_SECRET is the authentication. Only a push to the
// configured branch that touches the skills directory queues a sync; nothing else changes.
func (s *Service) gitWebhookHTTP(w http.ResponseWriter, r *http.Request) {
	cfg, ok := skillGitopsConfig()
	if !ok || cfg.secret == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "not_found"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxGitWebhookBytes+1))
	if err != nil || len(body) > maxGitWebhookBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"code": "request_too_large"})
		return
	}
	if !validGitHubSignature(cfg.secret, body, r.Header.Get("X-Hub-Signature-256")) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "invalid_signature"})
		return
	}
	out, status := s.acceptGitPush(cfg, r.Header.Get("X-GitHub-Event"), body)
	writeJSON(w, status, out)
}

// skillGitHubRepoRe is an owner/name repository; any other setting is a local path the webhook cannot name.
var skillGitHubRepoRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

var gitSignatureRe = regexp.MustCompile(`^sha256=[0-9a-f]{64}$`)

func validGitHubSignature(secret string, body []byte, header string) bool {
	if !gitSignatureRe.MatchString(header) {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(header))
}

type gitPushCommit struct {
	Added    []string `json:"added"`
	Modified []string `json:"modified"`
	Removed  []string `json:"removed"`
}

type gitPushEvent struct {
	Ref        string          `json:"ref"`
	After      string          `json:"after"`
	Deleted    bool            `json:"deleted"`
	Commits    []gitPushCommit `json:"commits"`
	HeadCommit *gitPushCommit  `json:"head_commit"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

// GitHub lists at most 20 commits in a push delivery; a longer push may touch files it does not show.
const gitPushCommitsShown = 20

func (s *Service) acceptGitPush(cfg SkillGitopsConfig, event string, body []byte) (GitWebhookResult, int) {
	switch event {
	case "ping":
		return GitWebhookResult{Reason: "ping"}, http.StatusOK
	case "push":
	default:
		return GitWebhookResult{Reason: "ignored_event"}, http.StatusAccepted
	}
	var push gitPushEvent
	if json.Unmarshal(body, &push) != nil || !push.Deleted && !fullGitSHA.MatchString(push.After) {
		return GitWebhookResult{Reason: "invalid_request"}, http.StatusBadRequest
	}
	if reason := cfg.pushIgnored(push); reason != "" {
		return GitWebhookResult{Reason: reason}, http.StatusAccepted
	}
	s.skillGitSyncs.add(push.After)
	return GitWebhookResult{Accepted: true, Commit: push.After}, http.StatusAccepted
}

// pushIgnored: why a push queues nothing ("" when it queues a sync).
func (c SkillGitopsConfig) pushIgnored(p gitPushEvent) string {
	switch {
	case p.Ref != "refs/heads/"+c.Branch:
		return "ignored_branch"
	case p.Deleted:
		return "ignored_branch_deleted"
	case skillGitHubRepoRe.MatchString(c.Repository) && !strings.EqualFold(p.Repository.FullName, c.Repository):
		return "ignored_repository"
	case !c.pushTouchesDir(p):
		return "ignored_paths"
	}
	return ""
}

func (c SkillGitopsConfig) pushTouchesDir(p gitPushEvent) bool {
	if len(p.Commits) >= gitPushCommitsShown {
		return true
	}
	commits := p.Commits
	if p.HeadCommit != nil {
		commits = append(commits, *p.HeadCommit)
	}
	for _, commit := range commits {
		for _, list := range [][]string{commit.Added, commit.Modified, commit.Removed} {
			for _, path := range list {
				if c.Dir == "" || path == c.Dir || strings.HasPrefix(path, c.Dir+"/") {
					return true
				}
			}
		}
	}
	return false
}
