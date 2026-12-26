package capture

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// A used-up limit at the endpoint holds extraction back unless the operator named a model to answer instead.
func TestEndpointExtractionFallsBackOnlyWhenNamed(t *testing.T) {
	answers := func(t *testing.T, limited bool) *[]string {
		t.Helper()
		var asked []string
		old := llm
		t.Cleanup(func() { llm = old })
		llm = func(_, _, model string, _ time.Duration, _, _ string) (any, error) {
			asked = append(asked, model)
			if limited && apiModel(model) {
				return nil, errReviewAPI("http_429")
			}
			return host.Obj{{Key: "claims", Value: []any{}}}, nil
		}
		return &asked
	}
	const model = reviewAPIPrefix + "some-model"
	for _, c := range []struct {
		name, set, model string
		limited          bool
		want             []string
		fails            bool
	}{
		{"named", "haiku", model, true, []string{model, "haiku"}, false},
		{"empty waits", "", model, true, []string{model}, true},
		{"not needed", "haiku", model, false, []string{model}, false},
		{"a CLI model keeps its own rule", "haiku", "sonnet", false, []string{"sonnet"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("ARKISM_REVIEW_FALLBACK_MODEL", c.set)
			oldState := capState
			capState = t.TempDir()
			t.Cleanup(func() { capState = oldState })
			asked := answers(t, c.limited)
			_, err := privateModel("s", "u", c.model, time.Second, "{}", "claims")
			if (err != nil) != c.fails || !slices.Equal(*asked, c.want) {
				t.Fatalf("err %v, asked %v, want %v", err, *asked, c.want)
			}
			logged, _ := os.ReadFile(metricsFile())
			if stood := strings.Contains(string(logged), `"model_stand_in"`); stood != (len(c.want) == 2) {
				t.Fatalf("stand-in logged: %v\n%s", stood, logged)
			}
			if c.fails && !captureOutage(err) {
				t.Fatalf("%v must wait without spending an attempt", err)
			}
		})
	}
}
