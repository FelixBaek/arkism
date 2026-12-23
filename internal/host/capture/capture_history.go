package capture

// What Arkism stayed out of, and when. A conversation is read later than it was typed (at the end of a turn,
// by the lessons run every few hours), and a pause can begin and end in between. So each run that finds the
// pause, the excluded folders or the agents changed notes it with its time, and everything typed is judged by
// what held when and where it was typed. The notes are capture-history.json beside the settings, and
// agents-history.json beside the list of agents.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// captureSpan is what held from At until the next span.
type captureSpan struct {
	At      time.Time `json:"at"`
	Paused  bool      `json:"paused,omitempty"`
	Exclude []string  `json:"exclude,omitempty"`
	Ignored []string  `json:"ignored,omitempty"` // folders met with an opt-out file
	Off     []string  `json:"off,omitempty"`     // agents taken off
}

type captureNotes struct {
	Changed time.Time     `json:"changed"`        // when the settings file was last written, as last seen
	Note    string        `json:"note,omitempty"` // hash of the user's extraction note, which explains such a write
	Spans   []captureSpan `json:"spans"`
}

// captureChange is one thing that changed: when, as far as a file tells, and what it does to the span before it.
type captureChange struct {
	at    time.Time
	apply func(*captureSpan)
}

// add notes changes in their order. One without a usable time counts from now.
func (n *captureNotes) add(now time.Time, changes []captureChange) {
	last := *n.last()
	for i, c := range changes {
		if !c.at.After(last.At) || c.at.After(now) {
			changes[i].at = now
		}
	}
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].at.Before(changes[j].at) })
	for _, c := range changes {
		c.apply(&last)
		last.At = c.at
		n.Spans = append(n.Spans, last)
	}
}

func (n captureNotes) last() *captureSpan { return &n.Spans[len(n.Spans)-1] }

// held are the spans something typed at that time falls in: one, none before the notes begin, or for a zero
// time every one since then.
func (n captureNotes) held(at, since time.Time) []captureSpan {
	for i := len(n.Spans) - 1; i >= 0; i-- {
		if at.IsZero() && !since.Before(n.Spans[i].At) {
			return n.Spans[i:]
		} else if !at.IsZero() && !at.Before(n.Spans[i].At) {
			return n.Spans[i : i+1]
		}
	}
	if at.IsZero() {
		return n.Spans
	}
	return nil
}

// keepNotes reads the notes at path, lets look compare them with what holds now, and saves them when it noted
// something. Notes that cannot be saved still hold for this run.
func keepNotes(path string, look func(n *captureNotes, seen time.Time) bool) captureNotes {
	read := func() (n captureNotes, seen time.Time) {
		if info, err := os.Stat(path); err == nil {
			seen = info.ModTime()
		}
		if raw, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(raw, &n)
		}
		return n, seen
	}
	n, seen := read()
	if !look(&n, seen) {
		return n
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return n
	}
	lock, err := lockFile(path+".lock", true)
	if err != nil {
		return n
	}
	defer lock.Close()
	n, seen = read() // another run may have noted it meanwhile
	if look(&n, seen) {
		raw, _ := json.Marshal(n)
		if err := atomicWrite(path, string(raw)); err != nil {
			metric(kv("event", "capture_history_failure"), kv("error", pyType(err)))
		}
	}
	return n
}

// promptLag: a prompt's record can be a little younger than the hook that announced it.
const promptLag = 5 * time.Second

func captureHistoryPath() string {
	return strings.TrimSuffix(captureSettingsPath(), ".json") + "-history.json"
}

// noteCaptureSettings brings the notes on the pause and the folders up to date. cwd is the folder a hook runs
// in, "" for none.
func noteCaptureSettings(cwd string, now time.Time) captureNotes {
	path := captureHistoryPath()
	s, changed := readCaptureSettings(), time.Time{}
	if info, err := os.Stat(captureSettingsPath()); err == nil {
		changed = info.ModTime()
	}
	note := sha256Hex([]byte(s.Instructions))[:16]
	set := func(span *captureSpan) { span.Paused, span.Exclude = s.Paused, s.Exclude }
	notes := keepNotes(path, func(n *captureNotes, seen time.Time) bool {
		first := len(n.Spans) == 0
		if first { // what held before the settings file was last written is not known
			n.Spans = []captureSpan{{At: earlier(changed, now), Paused: s.Paused, Exclude: s.Exclude}}
			n.Changed, n.Note = changed, note
		}
		ignored := len(n.last().Ignored)
		changes := n.meet(cwd)
		if last := n.last(); last.Paused != s.Paused || !slices.Equal(last.Exclude, s.Exclude) {
			changes = append(changes, captureChange{changed, set})
		} else if start := later(seen.Add(promptLag), last.At.Add(1)); !changed.Equal(n.Changed) && note == n.Note && start.Before(changed) && !changed.After(now) {
			// Written since the last look, and nothing in it differs: a pause may have begun and ended in between.
			changes = append(changes, captureChange{start, func(span *captureSpan) { span.Paused = true }}, captureChange{changed, set})
		}
		noted := first || len(changes) > 0 || len(n.last().Ignored) != ignored || !changed.Equal(n.Changed) || note != n.Note
		n.add(now, changes)
		n.Changed, n.Note = changed, note
		return noted
	})
	_ = os.Chtimes(path, now, now) // the time of the last look
	return notes
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// meet compares the folders known to carry an opt-out file, and the one cwd is in, with the disk.
func (n *captureNotes) meet(cwd string) (changes []captureChange) {
	last := n.last()
	for _, dir := range last.Ignored {
		if !exists(filepath.Join(dir, captureIgnoreFile)) {
			var at time.Time
			if info, err := os.Stat(dir); err == nil {
				at = info.ModTime() // removing the file changed its folder
			}
			changes = append(changes, captureChange{at, func(span *captureSpan) {
				span.Ignored = slices.DeleteFunc(slices.Clone(span.Ignored), func(d string) bool { return d == dir })
			}})
		}
	}
	dir, since := ignoredFolder(cwd)
	if dir == "" || slices.Contains(last.Ignored, dir) {
		return changes
	}
	add := func(span *captureSpan) { span.Ignored = append(slices.Clone(span.Ignored), dir) }
	if !since.After(last.At) { // the file was already there when that span began
		add(last)
		return changes
	}
	return append(changes, captureChange{since, add})
}

// ignoredFolder is the folder whose opt-out file keeps Arkism out of dir, and when that file was written.
func ignoredFolder(dir string) (folder string, since time.Time) {
	if dir == "" || windowsCapturePath(dir) && runtime.GOOS != "windows" {
		return "", since
	}
	resolved, err := resolveCapturePath(filepath.Clean(dir))
	if err != nil {
		return "", since
	}
	for _, at := range []string{resolved, filepath.Clean(dir)} {
		for {
			if info, err := os.Lstat(filepath.Join(at, captureIgnoreFile)); err == nil && !info.IsDir() {
				return at, info.ModTime()
			}
			parent := filepath.Dir(at)
			if parent == at {
				break
			}
			at = parent
		}
	}
	return "", since
}

// noteAgents brings the notes on the agents that were taken off up to date.
func noteAgents(now time.Time) captureNotes {
	var off []string
	for origin := range captureOrigins {
		if capAgentOff(origin) {
			off = append(off, origin)
		}
	}
	slices.Sort(off)
	path := filepath.Join(host.AgentsState, "agents-history.json")
	if off == nil && !exists(path) {
		return captureNotes{Spans: []captureSpan{{}}} // no agent was ever off: nothing to keep
	}
	var changed time.Time
	if info, err := os.Stat(filepath.Join(host.AgentsState, "agents.json")); err == nil {
		changed = info.ModTime()
	}
	return keepNotes(path, func(n *captureNotes, _ time.Time) bool {
		first := len(n.Spans) == 0
		if first {
			n.Spans = []captureSpan{{}}
		}
		if slices.Equal(n.last().Off, off) {
			return first
		}
		n.add(now, []captureChange{{changed, func(span *captureSpan) { span.Off = off }}})
		return true
	})
}

// captureRules judges what was typed to one agent by the settings of its own time and folder.
type captureRules struct {
	settings, agents captureNotes
	origin           string
	since            time.Time // text without a time was typed after this
	loose            bool      // take what was typed before the notes begin
	known            map[string]bool
}

// rulesFor notes what changed and gives the rules for an agent's conversations.
func rulesFor(origin, cwd string, now time.Time) *captureRules {
	return &captureRules{settings: noteCaptureSettings(cwd, now), agents: noteAgents(now), origin: origin, known: map[string]bool{}}
}

// noteCapture is for a run that reads no conversation: the more often the settings are looked at, the shorter a
// pause can be and still be noticed.
func noteCapture() { rulesFor("", "", clock()) }

// out reports that Arkism stayed out of a folder at that time (zero when the log has none).
func (r *captureRules) out(cwd string, at time.Time) bool {
	held := r.settings.held(at, r.since)
	return len(held) == 0 && !r.loose || r.folderOutAt(cwd, at) ||
		slices.ContainsFunc(held, func(s captureSpan) bool { return s.Paused }) ||
		slices.ContainsFunc(r.agents.held(at, r.since), func(s captureSpan) bool { return slices.Contains(s.Off, r.origin) })
}

// outNow reports that Arkism is paused, or this agent is off.
func (r *captureRules) outNow() bool {
	return r.settings.last().Paused || slices.Contains(r.agents.last().Off, r.origin)
}

// folderOutAt reports a folder Arkism left alone at that time.
func (r *captureRules) folderOutAt(cwd string, at time.Time) bool {
	held := r.settings.held(at, r.since)
	if len(held) == 0 {
		held = r.settings.Spans[:1]
	}
	return slices.ContainsFunc(held, func(s captureSpan) bool { return r.folderOut(cwd, s) })
}

// folderOut reports a folder that span or an opt-out file still there leaves alone.
func (r *captureRules) folderOut(cwd string, span captureSpan) bool {
	if cwd == "" {
		return false
	}
	key := strings.Join(span.Exclude, "\x00") + "\x01" + strings.Join(span.Ignored, "\x00") + "\x01" + cwd
	skipped, has := r.known[key]
	if !has {
		skipped = captureSkippedWithSettings(cwd, captureSettings{Exclude: slices.Concat(span.Exclude, span.Ignored)})
		r.known[key] = skipped
	}
	return skipped
}

// recordFilter leaves out of a transcript what was typed where or while Arkism stayed out, and what the agent
// answered to it. One record it cannot check is left out alone.
type recordFilter struct {
	rules   *captureRules
	current bool     // folders excluded by now are left out as well
	cwd     string   // where the conversation works
	folders []string // other folders the whole conversation names
	out     bool     // the last thing typed was left out, or the agent read from an excluded folder since
	left    bool     // something was left out
	typed   string   // cwd of the last typed text that stayed in
}

func (f *recordFilter) folder(path string, at time.Time) bool {
	return f.rules.folderOutAt(path, at) || f.current && f.rules.folderOut(path, *f.rules.settings.last())
}

// leave reports whether to leave out record d: typed is something the person typed, anything else is the agent's.
func (f *recordFilter) leave(d any, typed bool, at time.Time) bool {
	if f == nil {
		return false
	}
	out := f.judge(d, typed, at)
	f.left = f.left || out
	return out
}

// leaveClaude is leave for a Claude Code record, which carries its own time and folder. A tool's result comes
// as a user record too.
func (f *recordFilter) leaveClaude(d map[string]any) bool {
	if f == nil {
		return false
	}
	f.cwd = or(sstr(d["cwd"]), f.cwd).(string)
	content, _ := dget(or(d["message"], map[string]any{}), "content")
	typed := humanTyped(d) && !slices.ContainsFunc(dicts(anyList(content)), func(b map[string]any) bool { return b["type"] == "tool_result" })
	return f.leave(d, typed, recordTime(d["timestamp"]))
}

func (f *recordFilter) judge(d any, typed bool, at time.Time) bool {
	if typed {
		f.out = f.rules.out("", at) || f.folder(f.cwd, at) || slices.ContainsFunc(f.folders, func(dir string) bool { return f.folder(dir, at) })
		if !f.out {
			f.typed = f.cwd
		}
		return f.out
	}
	policy := newArchivePolicy()
	if err := policy.walk(d, 0); err != nil {
		return true
	}
	for path := range policy.paths {
		if f.folder(path, at) {
			f.out = true
		}
	}
	return f.out || f.rules.out("", at)
}

// clock is timeNow as a time.
func clock() time.Time { return time.UnixMicro(int64(timeNow() * 1e6)) }

// recordTime is a transcript record's own time, zero when it has none.
func recordTime(v any) time.Time {
	at, _ := time.Parse(time.RFC3339Nano, sstr(v))
	return at
}
