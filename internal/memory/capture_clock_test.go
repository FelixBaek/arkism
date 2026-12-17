package memory

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// A client clock a little fast still captures; one far ahead gets a detail naming the field and times.
func TestCaptureToleratesSmallClockSkew(t *testing.T) {
	f := newFixture(t)
	in := captureInput(scopeA, "evt-skew", explicit("Demo builds use the release profile."))
	ahead := time.Now().UTC().Add(2 * time.Minute)
	in.Event.OccurredAt = &ahead
	if items := f.capture(f.human, in); len(items) != 1 || items[0].Status == "rejected" {
		t.Fatalf("slightly future event refused: %+v", items)
	}
	far := time.Now().UTC().Add(time.Hour)
	in = captureInput(scopeA, "evt-far", explicit("Demo builds use the debug profile."))
	in.Event.OccurredAt = &far
	_, err := f.svc.Capture(testCtx, f.human, in)
	var why reasonError
	if !errors.Is(err, ErrInvalid) || !errors.As(err, &why) || !strings.Contains(why.detail, "event.occurred_at") || !strings.Contains(why.detail, "5m0s") {
		t.Fatalf("far future event: %v", err)
	}
}
