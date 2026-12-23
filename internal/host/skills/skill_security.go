package skills

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// What a skill rated DO_NOT_INSTALL looks like to the server and to an agent. A new one waits for a person
// (internal/memory/skill_hold.go); one already in use keeps working and says what the check found.

const doNotInstall = "DO_NOT_INSTALL"

var errSkillHeld = errors.New("skill_held_for_review: the security check found something dangerous in this skill; it stays off for this agent until a person reads it and turns it on in the Arkism app")

// errServerCannotHold: a server from before the hold makes a new skill active at once, so the skill is not sent.
var errServerCannotHold = errors.New("security_check_unsupported: the security check rates this skill DO_NOT_INSTALL and this server is too old to hold it for a person, so it was not sent; update the server")

// refusesSecurityCheck: err is such a server refusing the field it does not know.
func refusesSecurityCheck(err error) bool {
	var refused *host.HTTPError
	var answer struct{ Detail string }
	return errors.As(err, &refused) && json.Unmarshal(refused.Body, &answer) == nil && strings.Contains(answer.Detail, `unknown field "security_check"`)
}

// topFindings are the first three distinct labels, worst first.
func topFindings(list []builtinFinding) []string {
	var top []string
	for _, f := range list {
		if l := f.label(); !containsStr(top, l) && len(top) < 3 {
			top = append(top, l)
		}
	}
	return top
}

// riskyFindings are the top findings of a skill rated DO_NOT_INSTALL, nil for any other.
func riskyFindings(list []builtinFinding) []string {
	if _, verdict := builtinVerdict(list); verdict != doNotInstall {
		return nil
	}
	return topFindings(list)
}

// importedSecurity is the security_check of an import, or nil when the folder is not rated DO_NOT_INSTALL.
func importedSecurity(skillMD string) map[string]any {
	top := riskyFindings(builtinSecurity(filepath.Dir(skillMD)))
	if top == nil {
		return nil
	}
	return map[string]any{"verdict": doNotInstall, "top_findings": stringsAny(top)}
}

// servedSecurity checks what load_skill hands over: the instructions and the stored companion files.
func servedSecurity(item map[string]any) host.Obj {
	rels, files := []string{"SKILL.md"}, map[string]string{"SKILL.md": str(item["instructions"])}
	for _, f := range bundleFiles(asMap(item["bundle"])) {
		path := str(f["path"])
		if text, ok := f["content"].(string); ok && files[path] == "" {
			rels, files[path] = append(rels, path), text
		}
	}
	top := riskyFindings(builtinScan(rels, func(rel string) []byte { return builtinText([]byte(files[rel])) }))
	if top == nil {
		return nil
	}
	return host.Obj{{Key: "verdict", Value: doNotInstall}, {Key: "top_findings", Value: stringsAny(top)},
		{Key: "note", Value: "스킬 검사에서 위험한 내용이 나왔습니다. 이 부분은 사용자에게 알리고 확인을 받은 뒤에만 실행하세요."}}
}
