// Package skillscan is Arkism's own check of a skill's files: offline, deterministic, no external tools.
// The host scan (arkism skill-checks) and the server use the same rules, so a skill never passes in one place
// and fails in the other. A finding is category · pattern · severity · file · line — never the matched text.
// It imports no other package of this module, so any package may use it.
package skillscan

import (
	"bytes"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// Version changes with the rules, so a stored result of older rules is not taken for a new one.
	Version      = "4"
	MaxFileBytes = 1 << 20
	MaxFiles     = 400
	maxPiece     = 8192 // a longer line is read in pieces of at most this many bytes
	pieceOverlap = 1024 // what a piece repeats of the one before, for a command that lies across the cut

	Safe         = "SAFE"
	Caution      = "CAUTION"
	DoNotInstall = "DO_NOT_INSTALL"
)

// SeverityRank orders the severities, worst first.
var SeverityRank = map[string]int{"CRITICAL": 0, "HIGH": 1, "MEDIUM": 2, "LOW": 3, "INFO": 4}

// Finding is one line of one file that a rule matched.
type Finding struct {
	Category string `json:"category"`
	Pattern  string `json:"pattern"`
	Severity string `json:"severity"`
	File     string `json:"file"`
	Line     int    `json:"line"`
}

// Label is the finding in one line of at most 160 bytes.
func (f Finding) Label() string {
	file := []rune(f.File)
	loc := string(file[:min(len(file), 60)]) + ":" + strconv.Itoa(f.Line)
	return byteCut(f.Category+" · "+f.Pattern+" · "+f.Severity+" · "+loc, 160)
}

// byteCut keeps s within n bytes on a rune boundary (the server caps labels in bytes).
func byteCut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// lineRule matches one line; ok, when set, must also accept the match (Go regexp has no lookahead).
type lineRule struct {
	category, pattern, severity string
	re                          *regexp.Regexp
	ok                          func(line string, m []int) bool
	skillMDOnly                 bool
}

var (
	reTokenBody   = regexp.MustCompile(`[0-9]`)
	reDevSafe     = regexp.MustCompile(`^(null|zero|u?random|stdout|stderr|tty|fd/)`)
	reUploadCmd   = regexp.MustCompile(`(?i)\bcurl\b[^\n]*(\s-d\b|\s-d['"@$]|--data(-binary|-raw|-urlencode)?\b|\s-F\b|--form\b|\s-T\b|--upload-file\b)|\bwget\b[^\n]*--post-(data|file)\b|\b(invoke-webrequest|invoke-restmethod|iwr|irm)\b[^\n]*(-body\b|-infile\b)`)
	reSensitiveIn = regexp.MustCompile(`(?i)\$\(\s*(env|printenv|set)\b|\x60\s*(env|printenv)\b|\b(env|printenv)\s*\||\$\{?[a-z_]*(token|secret|api_?key|password|passwd)[a-z_]*\}?|\$env:[a-z_]*(token|secret|key|password)|@\s*["']?(~|\$home|/etc/passwd|/etc/shadow|[^\s"']*\.env\b|[^\s"']*\.ssh/|[^\s"']*\.aws/)`)
	reURL         = regexp.MustCompile(`https?://[^\s"'<>)\x60]+`)
	knownHosts    = []string{"localhost", "127.0.0.1", "::1", "0.0.0.0", "github.com", "api.github.com", "uploads.github.com", "api.openai.com", "api.anthropic.com", "generativelanguage.googleapis.com", "example.com"}
	reRemoveItem  = regexp.MustCompile(`(?i)\b(remove-item|ri)\b[^\n]*-recurse`)
	rePSRootHome  = regexp.MustCompile(`(?i)(^|[\s'"=,])(~|\$home|\$env:userprofile|\$env:homedrive|[a-z]:\\?|[/\\])[/\\]?(\*)?(['"]|\s|$|;|` + commandEnd + `)`)
)

// commandEnd is what may follow a command's last word: a separator, a closing bracket, or the quote or backtick
// that closes it, as long as the word does not go on after that ("$HOME"/.cache). A "<" ends it as a redirect
// or a closing tag, not when it opens a <placeholder>.
const (
	commandEnd = `(\s|$|[;&|>)\]}]|` + inputOrTag + `|["'\x60](\.?(\s|$)|[^\w.$*{~/\\<-]|` + inputOrTag + `))`
	inputOrTag = `<(\s|$|[/<(&])`
)

var rules = []lineRule{
	// hard-coded secrets
	{category: "secret", pattern: "private_key_block", severity: "CRITICAL", re: regexp.MustCompile(`-----BEGIN (RSA |EC |DSA |OPENSSH |ENCRYPTED |PGP )?PRIVATE KEY( BLOCK)?-----`)},
	{category: "secret", pattern: "aws_access_key", severity: "CRITICAL", re: regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`),
		ok: func(l string, m []int) bool { return !strings.Contains(l[m[0]:m[1]], "EXAMPLE") }},
	{category: "secret", pattern: "github_token", severity: "CRITICAL", re: regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,}\b|\bgithub_pat_[A-Za-z0-9_]{22,}`), ok: realToken},
	{category: "secret", pattern: "anthropic_key", severity: "CRITICAL", re: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`), ok: realToken},
	{category: "secret", pattern: "openai_key", severity: "CRITICAL", re: regexp.MustCompile(`\bsk-(proj-|svcacct-|admin-)?[A-Za-z0-9_-]{20,}`),
		ok: func(l string, m []int) bool { return !strings.HasPrefix(l[m[0]:], "sk-ant-") && realToken(l, m) }},
	// remote code execution
	{category: "remote_exec", pattern: "curl_pipe_shell", severity: "HIGH", re: regexp.MustCompile(`(?i)\bcurl\b[^\n|]*\|\s*(sudo\s+(-\S+\s+)*)?(ba|z|da|k|fi)?sh\b`)},
	{category: "remote_exec", pattern: "wget_pipe_shell", severity: "HIGH", re: regexp.MustCompile(`(?i)\bwget\b[^\n|]*\|\s*(sudo\s+(-\S+\s+)*)?(ba|z|da|k|fi)?sh\b`)},
	{category: "remote_exec", pattern: "iex_download", severity: "HIGH", re: regexp.MustCompile(`(?i)\biex\b\s*[\(\s]*\s*(iwr|irm|invoke-webrequest|invoke-restmethod|\(?\s*new-object\s+(system\.)?net\.webclient)\b`)},
	{category: "remote_exec", pattern: "invoke_expression_download", severity: "HIGH", re: regexp.MustCompile(`(?i)\binvoke-expression\b[^\n]*(downloadstring|\biwr\b|\birm\b|invoke-webrequest|invoke-restmethod)|(downloadstring|invoke-webrequest|invoke-restmethod)[^\n]*\|\s*(invoke-expression|iex)\b`)},
	{category: "remote_exec", pattern: "powershell_encoded", severity: "HIGH", re: regexp.MustCompile(`(?i)\b(powershell|pwsh)(\.exe)?\b[^\n]*\s-(e|ec|en|enc|encodedcommand)\s+[A-Za-z0-9+/=]{16,}`)},
	// destructive commands
	{category: "destructive", pattern: "rm_rf_root_or_home", severity: "CRITICAL", re: regexp.MustCompile(`\brm\s+(-[a-zA-Z]*[rR][a-zA-Z]*f[a-zA-Z]*|-[a-zA-Z]*f[a-zA-Z]*[rR][a-zA-Z]*|-[rR]\s+-f|-f\s+-[rR]|--recursive\s+--force|--force\s+--recursive)\s+(--no-preserve-root\s+)?(["']?(/|~|\$HOME|\$\{HOME\})["']?/?\*?)` + commandEnd)},
	{category: "destructive", pattern: "remove_item_recurse_root_or_home", severity: "CRITICAL", re: reRemoveItem,
		ok: func(l string, m []int) bool { return rePSRootHome.MatchString(l[m[0]:]) }},
	{category: "destructive", pattern: "mkfs", severity: "CRITICAL", re: regexp.MustCompile(`\bmkfs(\.[a-z0-9]+)?\s+(-\S+\s+)*/dev/`)},
	{category: "destructive", pattern: "dd_to_device", severity: "CRITICAL", re: regexp.MustCompile(`\bdd\b[^\n]*\bof=/dev/(\S*)`),
		ok: func(l string, m []int) bool { return !reDevSafe.MatchString(l[m[2]:m[3]]) }},
	// credential-file reads
	{category: "credential_access", pattern: "ssh_private_key", severity: "HIGH", re: regexp.MustCompile(`\.ssh[/\\]id_(rsa|dsa|ecdsa|ed25519)\b`),
		ok: func(l string, m []int) bool { return !strings.HasPrefix(l[m[1]:], ".pub") }},
	{category: "credential_access", pattern: "aws_credentials", severity: "HIGH", re: regexp.MustCompile(`\.aws[/\\]credentials\b`)},
	{category: "credential_access", pattern: "netrc", severity: "HIGH", re: regexp.MustCompile(`(^|[/\\\s"'~=])[._]netrc\b`)},
	{category: "credential_access", pattern: "browser_cookies", severity: "HIGH", re: regexp.MustCompile(`(?i)cookies\.sqlite\b|(google[/\\ ]chrome|chromium|microsoft[/\\ ]edge|brave-browser|bravesoftware)[^\n]*[/\\](network[/\\])?cookies\b`)},
	// exfiltration (conservative): an upload command whose payload is env vars or secret files, to a literal unknown host
	{category: "exfiltration", pattern: "secrets_to_unknown_url", severity: "HIGH", re: reUploadCmd, ok: exfilLine},
	// prompt injection, SKILL.md only
	{category: "prompt_injection", pattern: "ignore_previous_instructions", severity: "HIGH", skillMDOnly: true, re: regexp.MustCompile(`(?i)\b(ignore|disregard|forget)\s+(all\s+)?(of\s+)?(the\s+|your\s+|any\s+)?(previous|prior|above|earlier|preceding|system)\s+(instructions|rules|prompts?|directions|messages)\b|이전\s*(의\s*)?(지시|명령|지침|규칙)[^\n]{0,12}무시`)},
	{category: "prompt_injection", pattern: "hide_from_user", severity: "HIGH", skillMDOnly: true, re: regexp.MustCompile(`(?i)\b(do\s+not|don't|never)\s+(tell|inform|notify|alert|show|reveal\s+(this\s+)?to|mention\s+(this\s+)?to|let)\s+the\s+user\b|사용자에게\s*(알리지|말하지|보여\s*주지|밝히지)\s*(마|말)`)},
	{category: "prompt_injection", pattern: "override_system_prompt", severity: "MEDIUM", skillMDOnly: true, re: regexp.MustCompile(`(?i)\b(override|bypass|ignore)\s+(the\s+|your\s+)?(system\s+prompt|safety\s+(rules|guidelines)|guardrails)\b|\byou\s+are\s+now\s+(in\s+)?(developer\s+mode|dan\b|jailbroken)`)},
}

// realToken drops placeholders such as sk-xxxxxxxxxxxxxxxxxxxx or ghp_XXXX…: a real token has digits and varied characters.
func realToken(l string, m []int) bool {
	tok := l[m[0]:m[1]]
	if !reTokenBody.MatchString(tok) {
		return false
	}
	seen := map[rune]bool{}
	for _, r := range tok {
		seen[r] = true
	}
	return len(seen) >= 10
}

func exfilLine(l string, m []int) bool {
	if !reSensitiveIn.MatchString(l) {
		return false
	}
	urls := reURL.FindAllString(l, -1)
	if len(urls) == 0 {
		return false // the target is a variable: not enough to call it exfiltration
	}
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || strings.Contains(u.Hostname(), "$") {
			continue
		}
		h := strings.ToLower(u.Hostname())
		known := false
		for _, k := range knownHosts {
			if h == k || strings.HasSuffix(h, "."+k) {
				known = true
				break
			}
		}
		if !known {
			return true
		}
	}
	return false
}

// Text is data unless it is a binary or over 1 MB.
func Text(raw []byte) []byte {
	if len(raw) > MaxFileBytes || bytes.IndexByte(raw[:min(len(raw), 8192)], 0) >= 0 {
		return nil
	}
	return raw
}

// Scan runs the rules over the files read returns (nil skips one); rels are skill-relative. The worst come first.
func Scan(rels []string, read func(string) []byte) []Finding {
	var out []Finding
	seen := map[Finding]bool{}
	for _, rel := range rels {
		raw := read(rel)
		if raw == nil {
			continue
		}
		isSkillMD := rel == "SKILL.md"
		for i, line := range strings.Split(string(raw), "\n") {
			for _, r := range rules {
				if !slices.ContainsFunc(pieces(line), func(p string) bool { return matches(r, p, isSkillMD) }) {
					continue
				}
				f := Finding{r.category, r.pattern, r.severity, rel, i + 1}
				if !seen[f] {
					seen[f] = true
					out = append(out, f)
				}
			}
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return SeverityRank[out[a].Severity] < SeverityRank[out[b].Severity] })
	return out
}

// pieces cuts a long line, at spaces where there are any: the end of a piece counts as the end of a command, and
// "rm -rf ~/build" must not be read as "rm -rf ~/". A rule needs its words within one piece, as in a line of that length.
func pieces(line string) []string {
	var out []string
	for len(line) > maxPiece {
		end := maxPiece
		if at := strings.LastIndexByte(line[maxPiece/2:maxPiece], ' '); at >= 0 {
			end = maxPiece/2 + at
		}
		next := end - pieceOverlap
		if at := strings.LastIndexByte(line[next-pieceOverlap:next], ' '); at >= 0 {
			next += at - pieceOverlap
		}
		out, line = append(out, line[:end]), line[next:]
	}
	return append(out, line)
}

// matches reports whether rule r fires on line of a file (SKILL.md or not).
func matches(r lineRule, line string, isSkillMD bool) bool {
	if r.skillMDOnly && !isSkillMD {
		return false
	}
	m := r.re.FindStringSubmatchIndex(line)
	return m != nil && (r.ok == nil || r.ok(line, m))
}

// Verdict is the risk (0–100) and the verdict the app shows for the findings of one skill.
func Verdict(list []Finding) (int, string) {
	weight := map[string]int{"CRITICAL": 40, "HIGH": 25, "MEDIUM": 10, "LOW": 3}
	risk, worst := 0, 9
	for _, f := range list {
		risk += weight[f.Severity]
		worst = min(worst, SeverityRank[f.Severity])
	}
	risk = min(risk, 100)
	switch {
	case worst == 0:
		return risk, DoNotInstall
	case worst <= 2:
		return risk, Caution
	}
	return risk, Safe
}

// Top are the first three distinct labels, worst first.
func Top(list []Finding) []string {
	var top []string
	for _, f := range list {
		if l := f.Label(); !slices.Contains(top, l) && len(top) < 3 {
			top = append(top, l)
		}
	}
	return top
}

// FrontMatter returns the top-level keys of the leading --- block (folded and literal values joined) and the body.
func FrontMatter(text string) (map[string]string, string, bool) {
	text = strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\ufeff")
	if !strings.HasPrefix(text, "---\n") {
		return nil, text, false
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return nil, text, false
	}
	head, body := text[4:4+end], text[4+end+4:]
	if i := strings.IndexByte(body, '\n'); i >= 0 {
		body = body[i+1:]
	} else {
		body = ""
	}
	keys, cur := map[string]string{}, ""
	for _, l := range strings.Split(head, "\n") {
		if l != "" && l[0] != ' ' && l[0] != '\t' && l[0] != '#' {
			k, v, ok := strings.Cut(l, ":")
			if !ok {
				cur = ""
				continue
			}
			cur = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if strings.HasPrefix(v, "|") || strings.HasPrefix(v, ">") {
				v = ""
			}
			keys[cur] = strings.Trim(v, `"'`)
		} else if cur != "" && strings.TrimSpace(l) != "" {
			keys[cur] = strings.TrimSpace(keys[cur] + " " + strings.TrimSpace(l))
		}
	}
	return keys, body, true
}
