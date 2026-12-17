package memory

import "time"

// captureClockSkew is how far ahead of the server clock a capture event's occurred_at may be: a
// client clock a little fast still captures, as if the event happened now.
const captureClockSkew = 5 * time.Minute

// checkCaptureClock takes an occurred_at within captureClockSkew ahead of now as now, and refuses one
// further ahead with a detail naming both times.
func checkCaptureClock(in *CaptureInput, now time.Time) error {
	at := in.Event.OccurredAt
	if at == nil || !at.After(now) {
		return nil
	}
	if at.After(now.Add(captureClockSkew)) {
		return invalidf("event.occurred_at: %s is %s ahead of the server clock (%s); at most %s ahead is accepted",
			at.UTC().Format(time.RFC3339), at.Sub(now).Round(time.Second), now.UTC().Format(time.RFC3339), captureClockSkew)
	}
	clamped := now
	in.Event.OccurredAt = &clamped
	return nil
}
