// Package secretscan is the one secret detector shared by the server and the
// host tools: named key rules, unnamed high-entropy tokens, and the personal
// data and raw transcript markers that also stop a transfer. It imports no
// other package of this module, so any package may use it.
package secretscan

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// secretValue is the value after a secret keyword. A value that is a reference
// or placeholder says where a secret lives, not what it is, so it stays: a path
// with a folder (~/.config/x/token, ./local/token.txt, /run/secrets/key), an
// upper-case variable ($API_KEY, ${API_KEY}, %APP_KEY%), a lower-case dotfile
// (.env), <your-key> and a mask (***). Anything else after a reference mark is a
// value: "$Hunter2", "~hunter2", ".hunter2", "*hunter2", and a bare one-part
// path holding a digit ("/abc9fQ2"). A value opening a JSON object or list still
// counts as one ({"password":{}}). Case-sensitive even inside an (?i) rule.
const secretValue = `(?-i:"[^"~/.$%<*\r\n][^"\r\n]*"|'[^'~/.$%<*\r\n][^'\r\n]*'|(?:\\?["'])?(?:[^\s,;"'\\~/.$%<*]|` + badReference + `)[^\s,;]*)`

// badReference is a value that only looks like a reference (see secretValue).
const badReference = `~[^/\s,;"']|\.[a-z]*[^a-z./\s,;"']|(?:\.\.?|~)?/[^\s,;/"'.]*[0-9][^\s,;/"'.]*(?:[\s,;"']|$)|[$%]\{?[A-Z0-9_]*[^A-Z0-9_{}%/\\.\s,;"']|\*[^*\s,;"']`

// Deterministic local defence; policy authorization still has to inspect the
// sanitized complete payload. These patterns are not a universal DLP engine.
// NamedRules are the named secret shapes; Name is the redaction type (upper
// snake case). Contains also runs the high-entropy scanners.
var NamedRules = []Rule{
	{"KO_LABELED_VALUE", regexp.MustCompile(`(?:비밀번호|비밀키|인증토큰)\s*[:=]\s*` + secretValue), labeledValue},
	{"PRIVATE_KEY", regexp.MustCompile(`(?s)-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----.*?-----END (?:[A-Z0-9]+ )*PRIVATE KEY-----`), nil},
	{"PRIVATE_KEY", regexp.MustCompile(`(?s)-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----.*`), nil},
	// user:password@host inside one value: never across JSON quotes ("http://h:8888","x":"a@b" is not one).
	{"URL_CREDENTIALS", regexp.MustCompile(`(?i)\b(?:mongodb(?:\+srv)?|postgres(?:ql)?|mysql|redis|https?)://(?:[^\s/@:"\\]|\\.)+:(?:[^\s@"\\]|\\.)+@[^\s"']+`), nil},
	{"AUTH_HEADER", regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+[a-z0-9._~+/=-]+`), schemeValue},
	{"JWT", regexp.MustCompile(`\beyJ[a-zA-Z0-9_-]+\.eyJ[a-zA-Z0-9_-]+\.[a-zA-Z0-9_-]+`), nil},
	{"AWS_ACCESS_KEY", regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`), nil},
	{"GOOGLE_API_KEY", regexp.MustCompile(`\bAIza[a-zA-Z0-9_-]{20,}\b`), nil},
	{"GITHUB_TOKEN", regexp.MustCompile(`\b(?:gh[pousr]_[a-zA-Z0-9]{20,}|github_pat_[a-zA-Z0-9_]{20,})\b`), nil},
	{"SLACK_TOKEN", regexp.MustCompile(`\bxox[baprs]-[a-zA-Z0-9-]{10,}\b`), nil},
	// Chat bot tokens: base64 bot id . timestamp . HMAC.
	{"BOT_TOKEN", regexp.MustCompile(`\b[MNO][A-Za-z0-9_-]{23,27}\.[A-Za-z0-9_-]{6}\.[A-Za-z0-9_-]{27,40}\b`), nil},
	// Model provider keys (sk-, sk-ant-, al-, rk-).
	{"PROVIDER_API_KEY", regexp.MustCompile(`\b(?:sk|al|rk)-(?:[a-zA-Z0-9_-]{12,})\b`), nil},
	// Arkism API keys (internal/memory/api_keys.go): ark_ and 43 base64url characters.
	{"ARKISM_API_KEY", regexp.MustCompile(`\bark_[A-Za-z0-9_-]{40,}`), nil},
	{"STRIPE_KEY", regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[a-zA-Z0-9]{16,}\b`), nil},
	{"LABELED_VALUE", regexp.MustCompile(`(?i)\b(?:api[_ -]?key|access[_ -]?token|refresh[_ -]?token|token|password|passwd|secret|비밀번호)\\?["']?\s*[:=]\s*` + secretValue), labeledValue},
}

// EntropyKind is the redaction type of an unnamed high-entropy token.
const EntropyKind = "HIGH_ENTROPY"

// Rule is one named secret shape.
type Rule struct {
	Name    string
	Pattern *regexp.Regexp
	// value cuts the secret out of a match (drops a label or scheme) so the
	// same secret masks alike however it was written; nil keeps the match.
	value func(string) string
}

// Rules are the NamedRules patterns, in the same order.
var Rules = func() []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(NamedRules))
	for i, r := range NamedRules {
		out[i] = r.Pattern
	}
	return out
}()

// labeledValue is the value after "name:" or "name=", unquoted.
func labeledValue(m string) string {
	if i := strings.IndexAny(m, ":="); i >= 0 {
		m = m[i+1:]
	}
	return strings.Trim(m, " \t\"'\\")
}

// schemeValue is the credential after "Bearer " or "Basic ".
func schemeValue(m string) string {
	if i := strings.IndexAny(m, " \t"); i >= 0 {
		return strings.TrimSpace(m[i:])
	}
	return m
}

// Personal is e-mail addresses, mobile numbers and resident registration numbers.
var Personal = regexp.MustCompile(`(?i)([a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}|\b01[016789][- ]?\d{3,4}[- ]?\d{4}\b|\b\d{6}-[1-4]\d{6}\b)`)

// RawOutput marks raw tool output or a raw conversation pasted into a transfer.
var RawOutput = regexp.MustCompile(`(?i)\b(?:tool_output|raw_output|raw_conversation)\b`)

// Contains is the one secret detector: named rules, then unnamed high-entropy
// tokens, then shorter high-entropy values right after a secret keyword.
func Contains(s string) bool {
	for _, r := range Rules {
		if r.MatchString(s) {
			return true
		}
	}
	var scan Scanner
	scan.Feed(s)
	return scan.Close() || len(nearKeywordTokens(s)) > 0
}

// Masker returns the text that replaces one detected value of a kind
// (a NamedRules name or EntropyKind).
type Masker func(kind, value string) string

// Redact replaces every rule match and every high-entropy token with mask.
func Redact(s, mask string) string {
	out, _ := RedactWith(s, func(string, string) string { return mask })
	return out
}

// RedactWith replaces every detection with mask(kind, value) and counts the
// replacements per kind. The counts never carry a value.
func RedactWith(s string, mask Masker) (string, map[string]int) {
	counts := map[string]int{}
	for _, rule := range NamedRules {
		s = rule.Pattern.ReplaceAllStringFunc(s, func(m string) string {
			counts[rule.Name]++
			if rule.value != nil {
				m = rule.value(m)
			}
			return mask(rule.Name, m)
		})
	}
	var spans [][2]int
	scan := Scanner{OnToken: func(start, end int) { spans = append(spans, [2]int{start, end}) }}
	scan.Feed(s)
	scan.Close()
	s = replaceSpans(s, spans, mask, counts)
	return replaceSpans(s, nearKeywordTokens(s), mask, counts), counts
}

// replaceSpans masks the ordered, disjoint byte spans of s as EntropyKind.
func replaceSpans(s string, spans [][2]int, mask Masker, counts map[string]int) string {
	if len(spans) == 0 {
		return s
	}
	var out strings.Builder
	last := 0
	for _, sp := range spans {
		out.WriteString(s[last:sp[0]])
		out.WriteString(mask(EntropyKind, s[sp[0]:sp[1]]))
		counts[EntropyKind]++
		last = sp[1]
	}
	out.WriteString(s[last:])
	return out.String()
}

// HashMask masks a value as [REDACTED:<KIND>:<8 hex>]: the first 8 hex digits
// of HMAC-SHA256(key, value). The same value under the same key masks alike, so
// a repeated secret stays visible as repeated; the value cannot be recovered.
func HashMask(key []byte) Masker {
	return func(kind, value string) string {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(value))
		return "[REDACTED:" + kind + ":" + hex.EncodeToString(m.Sum(nil))[:8] + "]"
	}
}

// Transferable reports text that may leave the server or the host: no secret,
// no personal data, no raw output marker.
func Transferable(s string) bool {
	return !Contains(s) && !Personal.MatchString(s) && !RawOutput.MatchString(s)
}

// MaskTransfer masks everything Transferable refuses.
func MaskTransfer(s, mask string) string {
	s = Redact(s, mask)
	s = Personal.ReplaceAllLiteralString(s, mask)
	return RawOutput.ReplaceAllLiteralString(s, mask)
}

// High-entropy tokens catch key formats no rule names. Bytes outside the base64
// alphabet split tokens ("." and ":" too, so hosts, file names and URLs split;
// a path's words are dropped as labels by keyMaterial). Pure hex
// (hashes, commit ids, uuids, record ids) is never flagged by itself; a keyword
// rule covers hex keys. Runs past entropyMaxLen and a "base64," data URI
// payload are encoded blobs (images, files), not keys.
const (
	entropyMinLen  = 32
	entropyMinKey  = 24 // what is left after labels and hex parts
	entropyMaxLen  = 512
	entropyMinBits = 3.7 // Shannon bits per byte of the judged part
)

// Scanner finds high-entropy tokens in text fed in pieces. The zero value is ready.
type Scanner struct {
	tok        []byte
	n, at      int  // token length (may pass the cap) and absolute offset of the next byte
	lead, last byte // the byte before the current token, and the last byte fed
	afterComma bool // the previous token was ";base64" and a comma followed
	blob       bool // the current token is a data URI payload
	found      bool
	OnToken    func(start, end int) // optional: report each flagged token
}

func secretTokenByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '+' || c == '/'
}

// Feed accepts text in pieces; a token may span pieces.
func (s *Scanner) Feed(p string) {
	for i := 0; i < len(p); i++ {
		c := p[i]
		if secretTokenByte(c) {
			if s.n == 0 {
				s.blob, s.afterComma, s.lead = s.afterComma, false, s.last
			}
			if s.n <= entropyMaxLen {
				s.tok = append(s.tok, c)
			}
			s.n++
		} else {
			base64Mark := s.n == 6 && s.lead == ';' && string(s.tok) == "base64"
			s.endToken()
			s.afterComma = base64Mark && c == ','
		}
		s.last = c
		s.at++
	}
}

func (s *Scanner) endToken() {
	if s.n > 0 && !s.blob && highEntropyToken(s.tok[:min(s.n, len(s.tok))], s.n, entropyMinLen, entropyMinKey) {
		s.found = true
		if s.OnToken != nil {
			s.OnToken(s.at-s.n, s.at)
		}
	}
	s.tok, s.n, s.blob = s.tok[:0], 0, false
}

// Close ends the last token and reports whether any token was flagged.
func (s *Scanner) Close() bool {
	s.endToken()
	return s.found
}

// highEntropyToken judges one token of at least minLen bytes whose key
// material is at least minKey. tok holds at most entropyMaxLen+1 bytes; n is its full length.
func highEntropyToken(tok []byte, n, minLen, minKey int) bool {
	if n < minLen || n > entropyMaxLen || hashDigestPrefix.Match(tok) || encodedText(tok) || allowedToken(tok) {
		return false
	}
	key := keyMaterial(tok)
	classes, lower, upper, digit := charClasses(key)
	// Without a digit it is a word or an identifier ("TestABrokenScannerIsAnErrorNotAPass").
	if len(key) < minKey || digit == 0 || wordLike(key, classes, lower, upper) {
		return false
	}
	return shannonBits(key) >= entropyMinBits
}

// charClasses maps each byte to 'a', 'A', '0' or 0 (a separator).
func charClasses(key []byte) (classes []byte, lower, upper, digit int) {
	classes = make([]byte, len(key))
	for i, c := range key {
		switch {
		case c >= 'a' && c <= 'z':
			classes[i], lower = 'a', lower+1
		case c >= 'A' && c <= 'Z':
			classes[i], upper = 'A', upper+1
		case c >= '0' && c <= '9':
			classes[i], digit = '0', digit+1
		}
	}
	return classes, lower, upper, digit
}

// wordLike: words and identifiers (camelCase, slugs, version strings) are made
// of long same-class runs; random keys switch class often. Single-case text is
// told apart by vowels too: words have many, random text few. Measured on
// random keys these checks miss about 1 in 100 keys of 32 characters.
func wordLike(key, classes []byte, lower, upper int) bool {
	chars := len(key) - bytes.Count(classes, []byte{0})
	covered, runs := runCoverage(classes)
	if lower > 0 && upper > 0 {
		// "WindowRequested": a capital starting a lowercase run belongs to that word.
		merged := slices.Clone(classes)
		for i := 0; i+1 < len(merged); i++ {
			if merged[i] == 'A' && merged[i+1] == 'a' && (i == 0 || classes[i-1] != 'A') {
				merged[i] = 'a'
			}
		}
		words, _ := runCoverage(merged)
		return covered*10 >= chars*7 || words*10 >= chars*9
	}
	vowels := 0
	for _, c := range key {
		if strings.IndexByte("aeiouAEIOU", c) >= 0 {
			vowels++
		}
	}
	meanRun := float64(chars) / float64(max(runs, 1))
	return len(key) < 32 || float64(vowels) >= 0.35*float64(lower+upper) && meanRun >= 3
}

// runCoverage counts characters in same-class runs of 3 or more, and all runs.
func runCoverage(classes []byte) (covered, runs int) {
	for i := 0; i < len(classes); {
		j := i
		for j < len(classes) && classes[j] == classes[i] {
			j++
		}
		if classes[i] != 0 {
			runs++
			if j-i >= 3 {
				covered += j - i
			}
		}
		i = j
	}
	return covered, runs
}

func shannonBits(key []byte) float64 {
	var counts [256]int
	for _, c := range key {
		counts[c]++
	}
	bits := 0.0
	for _, k := range counts {
		if k > 0 {
			p := float64(k) / float64(len(key))
			bits -= p * math.Log2(p)
		}
	}
	return bits
}

// allowedPattern is what is never a secret on its own: a 40- or 64-digit hex
// digest (git commit ids, sha256 sums), a UUID, and an id that names its own kind
// (session_01..., cmsg_01..., toolu_01...), which agent prompts and tool logs are full of.
var allowedPattern = regexp.MustCompile(`^(?:(?:session|cmsg|msg|srvtoolu|toolu|chan|user|req|file|event|trig|env)_01[0-9A-Za-z]{20,48}|[0-9a-fA-F]{40}|[0-9a-fA-F]{64}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$`)

func allowedToken(tok []byte) bool { return allowedPattern.Match(tok) }

// Near a secret keyword a shorter value counts: "my deploy token is <20+
// random characters>" names what the value is. The keyword must stand as its
// own word (api_key, x-auth, "credentials"), so "monkey" or "keyboard" is not one.
const (
	nearKeywordMinLen = 20
	nearKeywordMinKey = 16
	nearKeywordWindow = 40 // bytes from the end of the keyword to the start of the value
)

var (
	secretKeyword = regexp.MustCompile(`(?i)(?:^|[^a-z])(?:tokens?|secrets?|keys?|passwords?|passwd|auth(?:orization)?|credentials?)(?:[^a-z]|$)|비밀번호|비밀키|인증토큰`)
	keywordValue  = regexp.MustCompile(`[A-Za-z0-9_+/-]{20,}`)
)

// nearKeywordTokens returns the byte spans of high-entropy values that start
// within nearKeywordWindow bytes after a secret keyword on the same line. A
// data URI payload (";base64,") is a blob, not a value.
func nearKeywordTokens(s string) [][2]int {
	var out [][2]int
	ends := secretKeyword.FindAllStringIndex(s, -1)
	if len(ends) == 0 {
		return nil
	}
	for _, v := range keywordValue.FindAllStringIndex(s, -1) {
		if keywordBefore(s, ends, v[0]) && !strings.HasSuffix(s[:v[0]], ";base64,") && highEntropyToken([]byte(s[v[0]:v[1]]), v[1]-v[0], nearKeywordMinLen, nearKeywordMinKey) {
			out = append(out, [2]int{v[0], v[1]})
		}
	}
	return out
}

// keywordBefore reports a keyword ending at most nearKeywordWindow bytes before
// start, with no line break in between.
func keywordBefore(s string, keywords [][]int, start int) bool {
	for _, k := range keywords {
		if k[1] > start {
			return false
		}
		if start-k[1] <= nearKeywordWindow && !strings.ContainsAny(s[k[1]:start], "\r\n") {
			return true
		}
	}
	return false
}

var uuidPattern = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// keyMaterial drops the parts of a token ("-", "_" or "/" separated) that are
// labels or hex: hex tails of 8+ ("chatcmpl_<hex>", "source-<hex>", "SHA<hex>",
// "test25d5ed6a", uuids), then parts left with 3 bytes or less or only lowercase
// letters ("key_live_", "diff-", "V3-P1", path and slug words). Only the rest is judged.
func keyMaterial(tok []byte) []byte {
	out := make([]byte, 0, len(tok))
	for _, part := range bytes.FieldsFunc(uuidPattern.ReplaceAll(tok, []byte("-")), func(r rune) bool { return r == '-' || r == '_' || r == '/' }) {
		keep := len(part)
		for keep > 0 && strings.IndexByte("0123456789abcdefABCDEF", part[keep-1]) >= 0 {
			keep--
		}
		if len(part)-keep < 8 {
			keep = len(part)
		}
		if keep <= 3 || bytes.IndexFunc(part[:keep], func(r rune) bool { return r < 'a' || r > 'z' }) < 0 {
			keep = 0
		}
		out = append(out, part[:keep]...)
	}
	return out
}

// Integrity digests ("sha512-<base64>") name their hash; they identify content.
var hashDigestPrefix = regexp.MustCompile(`^sha(?:1|224|256|384|512)-`)

// encodedText reports a base64 token that decodes to readable UTF-8 text (an
// encoded document or message) or to a public key blob; keys decode to random bytes.
func encodedText(tok []byte) bool {
	s := strings.TrimRight(string(tok), "=")
	// Also try past a short label ("diff-<base64>").
	if i := strings.IndexAny(s, "-_"); i > 0 && i <= 8 && encodedText([]byte(s[i+1:])) {
		return true
	}
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		raw, err := enc.DecodeString(s[:len(s)/4*4])
		if err == nil && len(raw) > 8 && raw[0] == 0 && (bytes.HasPrefix(raw[4:], []byte("ssh-")) || bytes.HasPrefix(raw[4:], []byte("ecdsa-"))) {
			return true // a public key line, not a private one
		}
		if err != nil || len(raw) < 12 || !utf8.Valid(raw) {
			continue
		}
		printable := 0
		for _, r := range string(raw) {
			if unicode.IsPrint(r) || unicode.IsSpace(r) {
				printable++
			}
		}
		if printable*10 >= utf8.RuneCount(raw)*9 {
			return true
		}
	}
	return false
}

// credentialStatement is a credential named in a sentence with its value right after it ("my PIN is
// 4821", "비밀번호는 hunter2"), also when a short qualifier of one or two words names what it is for ("the recovery code
// for my 2FA is 7H3K-9QWE"): no ":" or "=" as LABELED_VALUE needs. The value must hold a digit, so a
// sentence about passwords ("passwords live in the vault") is not one.
var credentialStatement = regexp.MustCompile(`(?i)(?:\b(?:passwords?|passcode|passwd|pin(?:\s*(?:code|number))?|api\s*key|access\s*token|secret\s*key|recovery\s*code|backup\s*codes?|otp)\b|비밀번호|비번|핀\s*번호|인증\s*(?:번호|코드|토큰)|복구\s*코드|백업\s*코드|보안\s*코드|API\s*키)` +
	`(?:\s+(?:for|of|on|to)\s+(?:(?:my|the|our|your|this|that)\s+)?[\p{L}\p{N}._-]{1,32}(?:\s+[\p{L}\p{N}._-]{1,32})?)?` +
	`\s*(?:is|was|are|:|=|는|은|이|가|를|을)?\s*["'“‘]?([^\s"'”’,;]{4,})`)

// StatedCredential reports a credential written out in a sentence, which Contains leaves to the
// keyword-and-entropy rules.
func StatedCredential(s string) bool {
	for _, m := range credentialStatement.FindAllStringSubmatch(s, -1) {
		if strings.ContainsAny(m[1], "0123456789") {
			return true
		}
	}
	return false
}

// PersonalTopic is personal data named in words rather than in a number shape: health (including a
// medicine's dose), a home address, pay and finances, identity documents, and private life events of the
// person or someone else (a divorce, an arrest, a hospital stay, a death). A match only asks a person to
// look; it blocks nothing.
var PersonalTopic = regexp.MustCompile(`(?i)\b(?:diagnosed\s+with|prescri(?:bed|ption)|medication|blood\s+(?:pressure|type|sugar)|allergic\s+to|pregnan(?:t|cy)|my\s+(?:home\s+)?address|home\s+address|i\s+live\s+(?:at|on)|my\s+salary|salary\s+is|bank\s+account|credit\s+card\s+number|passport\s+number|social\s+security|medical\s+(?:record|history|condition))\b` +
	`|진단(?:을|받)|처방|복용|혈압|혈당|혈액형|알레르기|임신|우울증|공황장애|집\s*주소|(?:제|내)\s*주소|사는\s*곳|연봉|월급|계좌\s*번호|카드\s*번호|여권\s*번호|주민\s*(?:등록)?\s*번호|병력` +
	// a medicine and its dose
	`|\b\d+(?:\.\d+)?\s?(?:mg|mcg|µg)\b|\d+(?:\.\d+)?\s?밀리그램|\b(?:dosage|dose\s+of|antidepressants?|insulin|sleeping\s+pills?|my\s+(?:pills|meds|medicine))\b|투약|항우울제|수면제|정신과|약을\s*(?:먹|복용)` +
	// private life events, of the person or of someone they name
	`|\b(?:divorc(?:e|ed|ing)|miscarriage|separated\s+from|cheat(?:ed|ing)\s+on|affair\s+with|filed\s+for\s+bankruptcy|went\s+bankrupt|got\s+(?:arrested|fired)|was\s+(?:arrested|fired|hospitali[sz]ed)|in\s+rehab|passed\s+away)\b` +
	`|이혼|파혼|별거|유산(?:했|됐|을\s*했)|외도|불륜|파산(?:했|신청)|해고(?:됐|당|되었)|체포(?:됐|되었|당)|구속(?:됐|되었)|입원(?:했|중|해)|장례|세상을\s*떠|돌아가셨`)

// Sensitive reports text that holds a secret, a stated credential or personal data: what an automated
// risk call must always rate high, whoever said it.
func Sensitive(s string) bool {
	return Personal.MatchString(s) || PersonalTopic.MatchString(s) || StatedCredential(s) || Contains(s)
}

// oneTimeWords limit a statement to now; permissionWords grant or skip something. Both together are a
// one-time permission ("This time it's OK to skip the tests", "이번 배포에서는 리뷰 없이 진행해도 된다").
var (
	oneTimeWords    = regexp.MustCompile(`(?i)\b(?:this\s+time|just\s+this\s+once|this\s+once|only\s+once|for\s+now|(?:today|tonight)\s+only|only\s+(?:today|tonight)|this\s+(?:week|morning|afternoon|evening)|until\s+(?:today|tonight|tomorrow|(?:mon|tues|wednes|thurs|fri|satur|sun)day)|(?:today|tonight),?\s+(?:you|we|it'?s|skip)|(?:you\s+(?:can|may)|skip|without)\b[^.;\n]{0,60}\b(?:today|tonight)|(?:just\s+)?for\s+(?:today|tonight)|for\s+this\s+(?:deploy(?:ment)?|release|merge|pr|pull\s+request|run|change|commit))\b|이번(?:만|에만|에는|엔|\s*한\s*번|\s*(?:배포|릴리스|머지|PR|작업|커밋)(?:에서는|에서|은|는|만)?)|이번\s*(?:주|건)(?:만|에만|에는|엔|는|은|까지)|오늘(?:만|은|\s*하루|까지|\s*(?:밤|오전|오후|저녁|배포|릴리스|머지|PR|작업|커밋)(?:에만|에는|엔|만|은|는|까지))|(?:내일|[월화수목금토일]요일)까지[는만]|지금만\s|\bskip\b[^.;\n]{0,40}\bonce\s*(?:$|[.!,;])|한\s*번만|당분간|일단\s*지금은`)
	permissionWords = regexp.MustCompile(`(?i)\b(?:skip(?:ping)?|without|bypass|ignore|(?:it'?s\s+)?(?:ok|okay|fine|allowed)\s+to|you\s+(?:can|may)|no\s+need\s+to|don'?t\s+(?:need\s+to|have\s+to|bother))\b|건너뛰|건너\s*뛰|생략|없이|안\s*해도|하지\s*않아도|[가-힣]도\s*(?:된다|돼|됨|됩니다|괜찮)|(?:확인|허락|승인|검토|리뷰|테스트)\S*\s*(?:받지|하지|거치지)\s*말고|허용|봐줘|패스`)
)

// howOften are words that look like one but tell how often or how something is always done: "하루에 한 번만",
// "retry only once", "works without login", and a step that must not be left out ("리뷰 없이 머지하지 않는다").
var howOften = regexp.MustCompile(`(?i)(?:^|[^늘\s]\s+)(?:하루에|일주일에|한\s*달에|매번|매일|매주|매달)\s*(?:딱\s*)?한\s*번만|(?:^|[^번에\s]\s+)한\s*번만\s*(?:하면|보내면|물으면|물어보면|확인하면)\s*(?:된다|돼|됩니다|충분)` +
	`|매(?:일|주|달|월|년)\s+\S+까지[는만]|\b(?:re)?try\s+(?:it\s+)?only\s+once\b|\b(?:works?|runs?|starts?|loads?)\s+without\b` +
	`|없이\s+(?:\S+\s+)?\S*(?:지\s*(?:않는다|않음|않습니다|마|말\s*것)|면\s*안\s*(?:된다|돼|됩니다))|\b(?:never|do\s+not|don'?t)\s+(?:merge|deploy|push|release|ship|commit)\b[^.,;\n]{0,30}\bwithout\b`)

// OneTimePermission reports a permission or a skipped step limited to this one time: what an agent may
// do now, not a lasting preference. Stored as a permanent memory it would wave every later run through
// the same step, so an automated risk call rates it high and it is kept only with an expiry.
func OneTimePermission(s string) bool {
	s = howOften.ReplaceAllString(s, " ")
	return oneTimeWords.MatchString(s) && permissionWords.MatchString(s)
}
