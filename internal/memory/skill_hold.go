package memory

import "slices"

const skillDoNotInstall = "DO_NOT_INSTALL"

// SkillSecurityCheck is the importer's scan of a skill folder. A version it judged DO_NOT_INSTALL is stored,
// but waits for a person: routing does not offer it to an agent and load_skill refuses it until someone turns
// the skill on for that agent (SetSkillAvailability) or approves the version. Skills imported before keep working.
type SkillSecurityCheck struct {
	Verdict string `json:"verdict" bson:"verdict"`
	// TopFindings name category, pattern, severity and place, never the matched text.
	TopFindings []string `json:"top_findings,omitempty" bson:"top_findings,omitempty"`
}

func validSkillSecurityCheck(c *SkillSecurityCheck) bool {
	return c == nil || slices.Contains(skillVerdicts, c.Verdict) && len(c.TopFindings) <= 3 &&
		!slices.ContainsFunc(c.TopFindings, func(f string) bool { return f == "" || len(f) > 160 || containsSecret(f) })
}

// riskyImport: no person has judged what the scan of this version found, whatever its status: a version
// that waits, or that a later one replaced, can still be named as id@N.
func riskyImport(version Record) bool {
	return version.SkillSecurityCheck != nil && version.SkillSecurityCheck.Verdict == skillDoNotInstall &&
		version.ValidationID == "" && version.SkillGitMerge == ""
}

// enabledAfterImport is EnabledAfterScan for a risky import, nil for any other skill.
func enabledAfterImport(version, skill Record) *[]string {
	if !riskyImport(version) {
		return nil
	}
	return enabledAgents(skill.SkillCompatibility)
}

// enabledAgents are the agents a person turned a risky skill on for.
func enabledAgents(owner map[string]string) *[]string {
	enabled := []string{}
	for agent, status := range owner {
		if status == "supported" {
			enabled = append(enabled, agent)
		}
	}
	slices.Sort(enabled)
	return &enabled
}
