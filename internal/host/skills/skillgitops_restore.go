package skills

import (
	"slices"

	"github.com/FelixBaek/arkism/internal/host"
)

// A skill whose folder was deleted is retired (deprecated) on the next pull.
// When the folder comes back, by a revert or with new content, the server will
// not import a version into a deprecated skill, so the pull first switches the
// skill back on, imports, and lets the apply activate the merged version. When
// the import is refused after all, the skill goes back to deprecated, and the
// folder is left out of the pull's record so the next pull tries it again
// instead of taking it for a retired skill that stays retired.

// readded says the folder of a skill the server has deprecated is in the
// branch again: it was not in the last pull, which retired it.
func readded(st gitopsState, sid string, current map[string]any) bool {
	return current["error"] == "skill_deprecated" && !slices.Contains(st.Skills, sid)
}

// setGitopsAvailability switches the whole skill on or off, keeping the
// runtime compatibility the skill already has.
func setGitopsAvailability(o gitopsOpts, sid, status string) error {
	skill, err := gitopsGet(o.url, o.token, "/v1/skills/"+pyQuote(sid)+"?"+o.query())
	if err != nil {
		return err
	}
	if skill["status"] == status {
		return nil
	}
	_, err = syncPost(o.url, o.token, "/v1/skills/"+pyQuote(sid)+"/availability", map[string]any{"scope": o.scope,
		"expected_revision": skill["revision"], "status": status, "compatibility": orMap(skill["skill_compatibility"])})
	return err
}

// retryLater refuses a re-added skill and keeps it out of the pull's record.
func (p *gitopsPlan) retryLater(sid string, code any) {
	p.refused = append(p.refused, host.KV{Key: sid, Value: code})
	p.retry = append(p.retry, sid)
}

// recorded is the skills this pull settled: every folder in the branch except
// a re-added one that was refused.
func (p *gitopsPlan) recorded() []string {
	return slices.DeleteFunc(slices.Clone(p.present), func(sid string) bool { return slices.Contains(p.retry, sid) })
}
