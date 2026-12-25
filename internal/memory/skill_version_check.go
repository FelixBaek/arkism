package memory

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/FelixBaek/arkism/internal/skillscan"
)

// Arkism's automatic check of one stored skill version: the rules of the host check (internal/skillscan) over
// the SKILL.md and the companion files the server keeps. It reads only and names places, never matched text.

const (
	skillReviewMaxBytes  = 64000 // arkism skill-review refuses the same size
	skillCheckKeepFinds  = 50
	skillProblemHeader   = "front_matter_missing"
	skillProblemSize     = "too_large"
	skillProblemSecret   = "secret_like_text"
	skillProblemModified = "content_changed"
)

// SkillVersionCheck is what the check of a version says.
type SkillVersionCheck struct {
	Authority string `json:"authority"`
	SkillID   string `json:"skill_id"`
	VersionID string `json:"version_id"`
	Revision  int64  `json:"revision"`
	Status    string `json:"status"`
	// Problems stop an approval: no name or description, too large, a text that looks like a secret, a changed body.
	Problems []string `json:"problems"`
	// Verdict (SAFE, CAUTION, DO_NOT_INSTALL) and Findings, worst first and at most 50 of FindingsTotal, are what
	// a person should know before agents use the version.
	Verdict       string              `json:"verdict"`
	RiskScore     int                 `json:"risk_score"`
	Findings      []skillscan.Finding `json:"findings"`
	FindingsTotal int                 `json:"findings_total"`
	// UnreadFiles are kept by their hash only, so nobody can say what is in them.
	UnreadFiles []SkillUnreadFile `json:"unread_files"`
	// SHA256 names exactly this result: an approval quotes it, so nobody approves what he has not seen.
	SHA256 string `json:"sha256"`
}

// SkillUnreadFile is a companion the server keeps no text of; Reason is binary, too_large, limit or secret.
type SkillUnreadFile struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// CheckSkillVersion runs the automatic check over one stored version. Like the zip export it needs
// read:skill_versions and read:sources.
func (s *Service) CheckSkillVersion(ctx context.Context, token string, scope Scope, id string) (SkillVersionCheck, error) {
	version, err := s.Get(ctx, token, colSkillVersions, scope, id)
	if err != nil {
		return SkillVersionCheck{}, err
	}
	if unavailableSkillVersion(version, version.SkillID) {
		return SkillVersionCheck{}, ErrNotFound
	}
	source, err := s.Get(ctx, token, "sources", scope, version.Sources[0].SourceID)
	if err != nil {
		return SkillVersionCheck{}, err
	}
	if staleSkillSource(source, version) || mismatchedSkillBundle(source, version) {
		return SkillVersionCheck{}, ErrConflict
	}
	return checkSkillFiles(version, source), nil
}

// checkSkillFiles is the check itself; source is the version's SKILL.md with its companions.
func checkSkillFiles(version, source Record) SkillVersionCheck {
	out := SkillVersionCheck{Authority: AuthorityDataOnly, SkillID: version.SkillID, VersionID: version.ID, Revision: version.Revision,
		Status: version.Status, Problems: skillProblems(version, source.Text), UnreadFiles: []SkillUnreadFile{}}
	paths, files := []string{"SKILL.md"}, map[string]string{"SKILL.md": source.Text}
	if source.SkillBundle != nil {
		for _, f := range source.SkillBundle.Files {
			if f.Omitted != "" {
				out.UnreadFiles = append(out.UnreadFiles, SkillUnreadFile{Path: f.Path, Reason: f.Omitted})
			} else if _, twice := files[f.Path]; !twice {
				paths, files[f.Path] = append(paths, f.Path), f.Content
			}
		}
	}
	all := skillscan.Scan(paths, func(path string) []byte { return skillscan.Text([]byte(files[path])) })
	all = append(importedSkillFindings(version.SkillSecurityCheck, all), all...)
	slices.SortStableFunc(all, func(a, b skillscan.Finding) int {
		return skillscan.SeverityRank[a.Severity] - skillscan.SeverityRank[b.Severity]
	})
	out.RiskScore, out.Verdict = skillscan.Verdict(all)
	if c := version.SkillSecurityCheck; c != nil && c.Verdict == skillDoNotInstall {
		out.Verdict = skillDoNotInstall // the importer also read the files the server keeps no text of
	}
	out.Findings, out.FindingsTotal = append([]skillscan.Finding{}, all[:min(len(all), skillCheckKeepFinds)]...), len(all)
	out.SHA256 = ContentHash(structuredText(struct {
		Rules, Version, Content, Bundle, Verdict string
		Problems                                 []string
		Findings                                 []skillscan.Finding
		Unread                                   []SkillUnreadFile
	}{skillscan.Version, version.ID, ContentHash(source.Text), version.SkillBundleSHA256, out.Verdict, out.Problems, all, out.UnreadFiles}))
	return out
}

// skillProblems are the reasons a version cannot be approved at all.
func skillProblems(version Record, text string) []string {
	problems := []string{}
	if keys, _, ok := skillscan.FrontMatter(text); !ok || keys["name"] == "" || keys["description"] == "" {
		problems = append(problems, skillProblemHeader)
	}
	if len(text) > skillReviewMaxBytes {
		problems = append(problems, skillProblemSize)
	}
	if containsSecret(text) {
		problems = append(problems, skillProblemSecret)
	}
	if version.Analysis == nil || version.Analysis.ContentHash != ContentHash(text) {
		problems = append(problems, skillProblemModified)
	}
	return problems
}

// importedSkillFindings are the importer's labels ("category · pattern · severity · file:line") this check has not
// made itself: they can lie in a file the server keeps only by its hash.
func importedSkillFindings(check *SkillSecurityCheck, own []skillscan.Finding) []skillscan.Finding {
	if check == nil {
		return nil
	}
	var out []skillscan.Finding
	for _, label := range check.TopFindings {
		if slices.ContainsFunc(own, func(f skillscan.Finding) bool { return f.Label() == label }) {
			continue
		}
		part := strings.Split(label, " · ")
		if len(part) != 4 {
			continue
		}
		if _, known := skillscan.SeverityRank[part[2]]; !known {
			continue
		}
		colon := max(strings.LastIndex(part[3], ":"), 0)
		line, _ := strconv.Atoi(part[3][min(colon+1, len(part[3])):]) // 0: the label was cut before its line
		out = append(out, skillscan.Finding{Category: part[0], Pattern: part[1], Severity: part[2], File: part[3][:colon], Line: line})
	}
	return out
}

func (s *Service) coreHTTPGetV1SkillVersionsIdCheck(w http.ResponseWriter, r *http.Request) {
	scope, err := parseSourceTraceQuery(r.URL.RawQuery)
	if err != nil {
		respond(w, nil, err)
		return
	}
	v, e := s.CheckSkillVersion(r.Context(), bearer(r), scope, r.PathValue("id"))
	respond(w, v, e)
}
