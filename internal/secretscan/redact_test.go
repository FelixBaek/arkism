package secretscan

import (
	"math/rand/v2"
	"strings"
	"testing"
)

const (
	alnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	upnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	hexes = "0123456789abcdef"
)

// Values are generated per run, so no key-shaped literal is committed.
func gen(r *rand.Rand, alphabet string, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = alphabet[r.IntN(len(alphabet))]
	}
	return string(b)
}

// ruleSamples is one text per rule name and the secret part it holds.
func ruleSamples(r *rand.Rand) map[string][2]string {
	pem := gen(r, alnum, 48)
	jwt := "eyJ" + gen(r, alnum, 20) + ".eyJ" + gen(r, alnum, 24) + "." + gen(r, alnum, 32)
	out := map[string][2]string{
		"KO_LABELED_VALUE": {"DB 비밀번호: " + "Hunter2value", "Hunter2value"},
		"PRIVATE_KEY":      {"-----BEGIN " + "RSA PRIVATE KEY-----\n" + pem + "\n-----END RSA PRIVATE KEY-----", pem},
		"URL_CREDENTIALS":  {"dsn postgres://app:" + "pw" + gen(r, alnum, 10) + "@db.local/app", "@db.local/app"},
		"AUTH_HEADER":      {"Authorization: Bearer " + gen(r, alnum, 18), ""},
		"JWT":              {"cookie " + jwt + " expired", jwt},
		"AWS_ACCESS_KEY":   {"id " + "AKIA" + gen(r, upnum, 16), ""},
		"GOOGLE_API_KEY":   {"maps " + "AIza" + gen(r, alnum, 30), ""},
		"GITHUB_TOKEN":     {"push with " + "ghp_" + gen(r, alnum, 36), ""},
		"SLACK_TOKEN":      {"bot " + "xoxb-" + gen(r, alnum, 24), ""},
		"BOT_TOKEN":        {"bot " + "M" + gen(r, alnum, 25) + "." + gen(r, alnum, 6) + "." + gen(r, alnum, 30), ""},
		"PROVIDER_API_KEY": {"model " + "sk-" + "ant-" + gen(r, alnum, 40), ""},
		"STRIPE_KEY":       {"billing " + "sk_" + "live_" + gen(r, alnum, 24), ""},
		"ARKISM_API_KEY":   {"assistant " + "ark_" + gen(r, alnum, 43), ""},
		"LABELED_VALUE":    {"api_key=" + "plainvalue123", "plainvalue123"},
	}
	for name, v := range out {
		if v[1] == "" { // the value is the last word
			v[1] = v[0][strings.LastIndexAny(v[0], " ")+1:]
			out[name] = v
		}
	}
	return out
}

func TestEveryRuleIsFoundAndMaskedByName(t *testing.T) {
	samples := ruleSamples(rand.New(rand.NewPCG(7, 8)))
	mask := HashMask([]byte("space-key"))
	for _, rule := range NamedRules {
		v, ok := samples[rule.Name]
		if !ok {
			t.Fatalf("no sample for rule %s", rule.Name)
		}
		if !Contains(v[0]) {
			t.Errorf("%s: not found in %q", rule.Name, v[0])
			continue
		}
		out, counts := RedactWith(v[0], mask)
		if counts[rule.Name] == 0 || strings.Contains(out, v[1]) || !strings.Contains(out, "[REDACTED:"+rule.Name+":") || Contains(out) {
			t.Errorf("%s: %q -> %q %v", rule.Name, v[0], out, counts)
		}
	}
}

func TestMaskNamesAreNotSecrets(t *testing.T) {
	for _, rule := range append(NamedRules, Rule{Name: EntropyKind}) {
		if text := "see [REDACTED:" + rule.Name + ":0a1b2c3d] here"; Contains(text) {
			t.Errorf("a mask is a secret: %q", text)
		}
	}
}

func TestHashMaskIsDeterministicPerKey(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 10))
	tok := gen(r, alnum, 40)
	a, b := HashMask([]byte("space-a")), HashMask([]byte("space-b"))
	first, _ := RedactWith("deploy "+tok, a)
	again, _ := RedactWith("again "+tok+" later", a)
	other, _ := RedactWith("deploy "+tok, b)
	m := strings.TrimPrefix(first, "deploy ")
	if len(m) != len("[REDACTED:HIGH_ENTROPY:01234567]") || !strings.Contains(again, m) || strings.Contains(other, m) {
		t.Fatalf("masks: %q %q %q", first, again, other)
	}
	// One secret written two ways masks alike: the label is not hashed.
	colon, _ := RedactWith("password: Hunter2value", a)
	equals, _ := RedactWith(`password="Hunter2value"`, a)
	if colon != equals || strings.Contains(colon, "Hunter2") {
		t.Fatalf("labeled: %q %q", colon, equals)
	}
	if Redact("key "+tok, "[REDACTED]") != "key [REDACTED]" {
		t.Fatal("the fixed mask changed")
	}
}

func TestShortValuesCountOnlyNearAKeyword(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 12))
	missed := 0
	for range 500 {
		tok := gen(r, alnum, 24)
		if !Contains("my deploy token is " + tok) {
			missed++
		}
		if Contains("build step "+tok+" finished") && !Contains(tok) {
			t.Fatalf("a 24-character value far from a keyword: %q", tok)
		}
	}
	if missed > 25 {
		t.Fatalf("near a keyword: missed %d of 500", missed)
	}
	if Contains("the monkey ran " + gen(r, alnum, 24)) {
		t.Fatal("monkey is not a keyword")
	}
}

// Real-looking code and notes near secret keywords: none is a secret.
func TestEntropyAllowlistKeepsCodeAndIds(t *testing.T) {
	r := rand.New(rand.NewPCG(13, 14))
	sha := gen(r, hexes, 40)
	sum := gen(r, hexes, 64)
	safe := []string{
		"commit " + sha + " moved the token check",
		"git cherry-pick " + sha + " # fixes auth refresh",
		"token cache key: " + sha,
		"secret rotation landed in " + sum,
		"sha256sum: " + sum + "  arkism-windows-amd64.zip",
		"api key id 550e8400-e29b-41d4-a716-446655440000",
		"auth session " + strings.ToUpper("550e8400-e29b-41d4-a716-446655440000"),
		"key icon: data:image/png;base64," + gen(r, alnum, 120),
		"func validateAuthTokenRefreshWindowSeconds(ctx context.Context) error",
		"credentials loader TestLoadCredentialsFromEnvironmentVariables2 passes",
		"password policy: internal/memory/inspection_entropy_test.go:142",
		"the auth middleware wraps http.HandlerFunc and calls s.authorize(ctx, token, scope)",
		"secret_scan_v2 keyMaterial highEntropyToken nearKeywordTokens",
		"token budget 2026-12-17T09:30:00Z rollout-2026-11-01T19-27-58",
		`<cited id="cmsg_01` + gen(r, alnum, 44) + `" session="session_01` + gen(r, alnum, 22) + `">`,
		"auth check of toolu_01" + gen(r, alnum, 22) + " and user_01" + gen(r, alnum, 22),
	}
	for _, text := range safe {
		if Contains(text) {
			t.Errorf("false positive: %q", text)
		}
	}
}
