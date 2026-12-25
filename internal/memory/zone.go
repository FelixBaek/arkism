package memory

import (
	"os"
	"strings"
	"time"
	_ "time/tzdata" // a space's zone must load on Windows, which has no zone database of its own
)

// serverZone is the calendar of a space that names no zone: the server's TZ, the computer's own time in the
// app's built-in server, else Korean time.
func serverZone() *time.Location {
	if z := namedZone(strings.TrimPrefix(os.Getenv("TZ"), ":")); z != nil {
		return z
	}
	if os.Getenv("MEMORY_LOCAL_STANDALONE") == "true" {
		return time.Local
	}
	return usageZone()
}

// namedZone loads an IANA zone; nil for an empty or unknown name, and for "Local", which every computer reads differently.
func namedZone(name string) *time.Location {
	if name == "" || name == "Local" {
		return nil
	}
	z, err := time.LoadLocation(name)
	if err != nil {
		return nil
	}
	return z
}

// zone is the reader's calendar: the request's time zone, else the space's.
func (in SearchInput) zone() *time.Location {
	if z := namedZone(in.Timezone); z != nil {
		return z
	}
	if in.space != nil {
		return in.space.zone()
	}
	return serverZone()
}

// occurredDays are the first and last day of a stated event span, in the calendar it was cut in (To is exclusive).
// A span stored before offsets were kept reads as UTC; Korean time cut it, unless it starts at a UTC midnight.
func occurredDays(o *RecallTimeWindow) (string, string) {
	from, last := o.From, o.To.Add(-time.Nanosecond)
	if _, offset := from.Zone(); offset == 0 && !from.Equal(from.Truncate(24*time.Hour)) {
		from, last = from.In(usageZone()), last.In(usageZone())
	}
	return from.Format(time.DateOnly), last.Format(time.DateOnly)
}
