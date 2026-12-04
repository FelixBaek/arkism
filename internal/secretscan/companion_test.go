package secretscan

import (
	"strings"
	"testing"
)

func BenchmarkRepeatedCompanion(b *testing.B) {
	body := strings.Repeat("Example guidance for a local tool.\n", 5600)
	Companion("references/guide.md", body)
	for b.Loop() {
		Companion("references/guide.md", body)
	}
}

func TestCompanionDecisionUsesActualBytesAndPath(t *testing.T) {
	for range 3 {
		for _, tt := range []struct {
			path, body      string
			name, protected bool
		}{
			{"guide.md", "safe", false, false},
			{"guide.md", "password=" + "synthetic-example", false, true},
			{"password=" + "synthetic.md", "safe", true, true},
			{"guide.md", "safe", false, false},
		} {
			name, protected := Companion(tt.path, tt.body)
			if name != tt.name || protected != tt.protected {
				t.Fatal("unexpected companion classification")
			}
		}
	}
}
