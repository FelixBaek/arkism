package capture

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// relayServer is a skill router the test can cut off at any moment.
type relayServer struct {
	t     *testing.T
	seen  chan string // "method" or "method:name" of what arrived on the current connection
	out   *io.PipeWriter
	mu    sync.Mutex // over tools and hold: a ping may arrive while the test changes them
	tools string
	hold  string                   // a method that gets no answer
	busy  map[string]chan struct{} // what is answered, like all that follows it, only once its channel is closed
}

func (s *relayServer) set(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
}

func (s *relayServer) link(code int) *mcpLink {
	in, appSide := io.Pipe()
	serverSide, out := io.Pipe()
	s.out = out
	go func() {
		defer out.Close()
		lines := bufio.NewScanner(in)
		for lines.Scan() {
			// The test may change s once it saw the line, so everything is read before.
			var m struct {
				ID     json.RawMessage
				Method string
				Params struct{ Name string }
			}
			answer := ""
			if lines.Bytes()[0] == '[' {
				m.Method, answer = "batch", `[{"jsonrpc":"2.0","id":10,"result":{}}]`
			} else if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
				s.t.Error(err)
			}
			var tools, hold string
			s.set(func() { tools, hold = s.tools, s.hold })
			result := `{"ok":true}`
			switch m.Method {
			case "initialize":
				result = `{"protocolVersion":"2025-03-26","capabilities":{"tools":{"listChanged":true}}}`
			case "tools/list":
				result = tools
			}
			if m.ID != nil {
				answer = `{"jsonrpc":"2.0","id":` + string(m.ID) + `,"result":` + result + "}"
			}
			if m.Method == hold {
				answer = ""
			}
			what := strings.TrimSuffix(m.Method+":"+m.Params.Name, ":")
			busy := s.busy[what]
			if m.Method != "ping" {
				s.seen <- what
			}
			if busy != nil {
				<-busy
			}
			if answer != "" {
				_, _ = io.WriteString(out, answer+"\n")
			}
		}
	}()
	return newMCPLink(appSide, serverSide, func() int { return code })
}

type relayApp struct {
	t   *testing.T
	in  *io.PipeWriter
	out chan string
	end chan int
}

func startRelay(t *testing.T, memory string, dial func() (*mcpLink, error)) *relayApp {
	t.Helper()
	return startRelayWith(t, &mcpRelay{dial: dial, memory: memory})
}

func startRelayWith(t *testing.T, r *mcpRelay) *relayApp {
	t.Helper()
	in, appIn := io.Pipe()
	appOut, out := io.Pipe()
	a := &relayApp{t: t, in: appIn, out: make(chan string, 32), end: make(chan int, 1)}
	r.out = out
	if r.log == nil {
		r.log = io.Discard
	}
	go func() { a.end <- r.run(in); out.Close() }()
	go func() {
		defer close(a.out)
		lines := bufio.NewScanner(appOut)
		for lines.Scan() {
			a.out <- lines.Text()
		}
	}()
	t.Cleanup(func() { // the next test changes what this relay reads
		appIn.Close()
		for range a.out {
		}
	})
	return a
}

func (a *relayApp) say(line string) {
	a.t.Helper()
	if _, err := io.WriteString(a.in, line+"\n"); err != nil {
		a.t.Fatal(err)
	}
}

func (a *relayApp) hear(want ...string) {
	a.t.Helper()
	select {
	case line := <-a.out:
		for _, w := range want {
			if !strings.Contains(line, w) {
				a.t.Fatalf("got %s, want it to contain %s", line, w)
			}
		}
	case <-time.After(10 * time.Second):
		a.t.Fatalf("no answer, want %v", want)
	}
}

func (s *relayServer) saw(want ...string) {
	s.t.Helper()
	for _, w := range want {
		select {
		case got := <-s.seen:
			if got != w {
				s.t.Fatalf("the server got %s, want %s", got, w)
			}
		case <-time.After(10 * time.Second):
			s.t.Fatalf("the server did not get %s", w)
		}
	}
}

func fastRelay(t *testing.T) {
	for v, d := range map[*time.Duration]time.Duration{&mcpRedial: 10 * time.Millisecond, &mcpRedialMax: 20 * time.Millisecond, &mcpHold: 400 * time.Millisecond,
		&mcpGreetHold: 5 * time.Second, &mcpCacheHold: 100 * time.Millisecond, &mcpQuiet: 0, &mcpPingWait: 200 * time.Millisecond, &mcpLogin: 5 * time.Second, &mcpDrain: 200 * time.Millisecond} {
		old := *v
		*v = d
		t.Cleanup(func() { *v = old })
	}
}

const (
	relayInit  = `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`
	relayReady = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	relayList  = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
)

func relayCall(id, name string) string {
	return `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"` + name + `"}}`
}

// The app must not notice that the connection under its session was replaced.
func TestMCPRelayGoesOnAfterTheConnectionEnds(t *testing.T) {
	fastRelay(t)
	s := &relayServer{t: t, seen: make(chan string, 32), tools: `{"tools":[{"name":"recall"}]}`}
	a := startRelay(t, filepath.Join(t.TempDir(), "mcp.json"), func() (*mcpLink, error) { return s.link(255), nil })
	a.say(relayInit)
	a.hear(`"id":0`, `"protocolVersion"`)
	a.say(relayReady)
	a.say(relayList)
	a.hear(`"id":1`, `"recall"`)
	s.saw("initialize", "notifications/initialized", "tools/list")

	s.out.Close()
	a.say(relayCall("2", "recall"))
	a.hear(`"id":2`, `"ok":true`)
	s.saw("initialize", "notifications/initialized", "tools/list", "tools/call:recall")

	// A call the server took but never answered may have run: it is reported, not repeated.
	s.set(func() { s.hold = "tools/call" })
	a.say(relayCall("3", "remember"))
	s.saw("tools/call:remember")
	s.set(func() { s.hold, s.tools = "", `{"tools":[{"name":"recall"},{"name":"remember"}]}` })
	s.out.Close()
	a.hear(`"id":3`, `"isError":true`, mcpLostAnswer)
	s.saw("initialize", "notifications/initialized", "tools/list")
	a.hear("notifications/tools/list_changed") // the server came back with other tools
	a.say(relayCall("4", "recall"))
	a.hear(`"id":4`, `"ok":true`)
	s.saw("tools/call:recall")

	a.in.Close()
	if code := <-a.end; code != 255 {
		t.Fatal("exit code", code)
	}
}

// After a sleep the old connection can look alive while nothing comes back: the call goes out on a new one.
func TestMCPRelayDropsASilentConnection(t *testing.T) {
	fastRelay(t)
	s := &relayServer{t: t, seen: make(chan string, 32), tools: `{"tools":[]}`}
	dials := 0
	a := startRelay(t, filepath.Join(t.TempDir(), "mcp.json"), func() (*mcpLink, error) {
		dials++
		if dials > 1 {
			return s.link(255), nil
		}
		out, silent := io.Pipe() // answers the first ping and the first call, and nothing after them
		in, appSide := io.Pipe()
		go func() {
			lines := bufio.NewScanner(in)
			for _, id := range []string{mcpProbeID, "1"} {
				lines.Scan()
				_, _ = io.WriteString(silent, `{"jsonrpc":"2.0","id":`+id+`,"result":{"first":true}}`+"\n")
			}
			for lines.Scan() {
			}
		}()
		l := newMCPLink(appSide, out, func() int { return -1 })
		l.stop = func() { silent.Close() }
		return l, nil
	})
	a.say(relayCall("1", "remember"))
	a.hear(`"id":1`, `"first":true`)
	a.say(relayCall("2", "remember"))
	a.hear(`"id":2`, `"ok":true`)
	s.saw("tools/call:remember")

	// The connection ends while the relay waits for the ping, and the next attempt is later than that wait.
	mcpRedial, mcpRedialMax = 2*mcpPingWait, 2*mcpPingWait
	time.Sleep(10 * time.Millisecond)
	s.out.Close()
	a.say(relayCall("3", "remember"))
	a.hear(`"id":3`)
}

// After sign-in an app starts before the network does: it still gets its tools, and they work once the server answers.
func TestMCPRelayStartsBeforeTheNetwork(t *testing.T) {
	fastRelay(t)
	memory := filepath.Join(t.TempDir(), "state", "mcp.json")
	s := &relayServer{t: t, seen: make(chan string, 32), tools: `{"tools":[{"name":"recall"}]}`}
	up := make(chan bool, 1)
	up <- false
	dial := func() (*mcpLink, error) {
		online := <-up
		up <- online
		if online {
			return s.link(0), nil
		}
		return offlineLink(), nil
	}

	first := startRelay(t, memory, dial)
	first.say(relayInit)
	time.Sleep(3 * mcpCacheHold)
	select {
	case line := <-first.out:
		t.Fatal("answered without a server and without a remembered answer:", line)
	default:
	}
	<-up
	up <- true
	first.hear(`"id":0`, `"protocolVersion"`)
	first.say(relayList)
	first.hear(`"id":1`, `"recall"`)
	first.in.Close()
	if code := <-first.end; code != 0 {
		t.Fatal("exit code", code)
	}
	s.saw("initialize", "tools/list")

	<-up
	up <- false
	second := startRelay(t, memory, dial)
	second.say(relayInit)
	second.hear(`"id":0`, `"protocolVersion"`)
	second.say(relayReady)
	second.say(relayList)
	second.hear(`"id":1`, `"recall"`)
	second.say(relayCall("2", "recall"))
	second.hear(`"id":2`, `"isError":true`, mcpUnreachable)
	<-up
	up <- true
	second.say(relayCall("3", "recall"))
	second.hear(`"id":3`, `"ok":true`)
	s.saw("initialize", "notifications/initialized", "tools/list", "tools/call:recall")
}

// A server without the program, a refused key or a wrong setting does not mend by waiting: the app must show it.
func TestMCPRelayEndsOnWhatWaitingCannotMend(t *testing.T) {
	fastRelay(t)
	broken := func(code int, refused bool) func() (*mcpLink, error) {
		return func() (*mcpLink, error) {
			_, out := io.Pipe()
			l := newMCPLink(out, strings.NewReader(""), func() int { return code })
			l.refused = func() bool { return refused }
			return l, nil
		}
	}
	for name, c := range map[string]struct {
		dial func() (*mcpLink, error)
		code int
	}{
		"no program":    {broken(127, false), 127},
		"refused":       {broken(255, true), 255},
		"wrong setting": {func() (*mcpLink, error) { return nil, errors.New("invalid SSH host") }, 1},
	} {
		a := startRelay(t, filepath.Join(t.TempDir(), "mcp.json"), c.dial)
		select {
		case code := <-a.end:
			if code != c.code {
				t.Errorf("%s: exit code %d, want %d", name, code, c.code)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: still running", name)
		}
	}
	var refusal mcpRefusal
	refusal.w = io.Discard
	_, _ = refusal.Write([]byte("user@host: Permission denied (publickey).\r\n"))
	if !refusal.seen.Load() {
		t.Error("a refused key was not noticed")
	}
	other := mcpRefusal{w: io.Discard}
	_, _ = other.Write([]byte("cat: /etc/motd.local: Permission denied\n"))
	if other.seen.Load() {
		t.Error("a program's error on the server was taken for a refused key")
	}
}

// A login refused after the session was up is not repeated by itself, which could get this computer
// barred, and the answer says that waiting does not help. Connecting again in the app ends it.
func TestMCPRelayStopsAfterARefusedLogin(t *testing.T) {
	fastRelay(t)
	dir := t.TempDir()
	profile := filepath.Join(dir, "agents.json")
	s := &relayServer{t: t, seen: make(chan string, 32), tools: `{"tools":[{"name":"recall"}]}`}
	var refuse atomic.Bool
	var dials atomic.Int32
	a := startRelayWith(t, &mcpRelay{memory: filepath.Join(dir, "mcp.json"), profile: profile, dial: func() (*mcpLink, error) {
		dials.Add(1)
		if refuse.Load() {
			l := offlineLink()
			l.refused = func() bool { return true }
			return l, nil
		}
		l := s.link(255)
		l.refused = func() bool { return true } // a word of a program on the server; the login worked
		return l, nil
	}})
	a.say(relayList)
	a.hear(`"id":1`, `"recall"`)
	s.out.Close()
	a.say(relayCall("2", "recall"))
	a.hear(`"id":2`, `"ok":true`)

	refuse.Store(true)
	s.out.Close()
	a.say(relayCall("3", "recall"))
	a.hear(`"id":3`, `"isError":true`, mcpTurnedAway)
	time.Sleep(5 * mcpRedialMax)
	a.say(relayCall("4", "recall"))
	a.hear(`"id":4`, `"isError":true`, mcpTurnedAway)
	a.say(relayList)
	a.hear(`"id":1`, `"recall"`)
	if n := dials.Load(); n != 3 {
		t.Fatalf("%d logins, want 3", n)
	}
	refuse.Store(false)
	if err := os.WriteFile(profile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.say(relayCall("5", "recall"))
	a.hear(`"id":5`, `"ok":true`)
}

// The remembered answers belong to this user alone and hold nothing but the handshake and the tool list.
func TestMCPRelayMemoryIsPrivate(t *testing.T) {
	fastRelay(t)
	memory := filepath.Join(t.TempDir(), "mcp.json")
	s := &relayServer{t: t, seen: make(chan string, 32), tools: `{"tools":[{"name":"a<b"}]}`}
	a := startRelay(t, memory, func() (*mcpLink, error) { return s.link(0), nil })
	a.say(relayInit)
	a.hear(`"id":0`)
	a.say(relayList)
	a.hear(`"id":1`)
	a.say(relayCall("2", "recall"))
	a.hear(`"id":2`)
	raw, err := os.ReadFile(memory)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"protocol":"2025-06-18","initialize":{"protocolVersion":"2025-03-26","capabilities":{"tools":{"listChanged":true}}},"tools":{"tools":[{"name":"a<b"}]}}`; string(raw) != want {
		t.Fatalf("remembered %s", raw)
	}
	if info, err := os.Stat(memory); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode(), err)
	}
}

// After a restart the server's program answers before its API does, with no tools: the app keeps those it has.
func TestMCPRelayKeepsItsToolsWhileTheServerStarts(t *testing.T) {
	fastRelay(t)
	memory := filepath.Join(t.TempDir(), "mcp.json")
	s := &relayServer{t: t, seen: make(chan string, 32), tools: `{"tools":[{"name":"recall"}]}`}
	a := startRelay(t, memory, func() (*mcpLink, error) { return s.link(255), nil })
	a.say(relayInit)
	a.hear(`"id":0`)
	a.say(relayList)
	a.hear(`"id":1`, `"recall"`)
	before, _ := os.ReadFile(memory)

	s.set(func() { s.tools = `{"tools":[]}` })
	s.out.Close()
	a.say(relayCall("2", "recall"))
	a.hear(`"id":2`, `"ok":true`) // and no list_changed before it
	a.say(relayList)
	a.hear(`"id":1`, `"recall"`)
	if after, _ := os.ReadFile(memory); string(after) != string(before) {
		t.Fatalf("remembered %s", after)
	}
}

// What a session without tools/list, or a damaged file, leaves behind is not an answer.
func TestMCPRelayDoesNotAnswerWithWhatItDoesNotKnow(t *testing.T) {
	fastRelay(t)
	mcpGreetHold = 2 * mcpHold
	memory := filepath.Join(t.TempDir(), "mcp.json")
	s := &relayServer{t: t, seen: make(chan string, 32)}
	a := startRelay(t, memory, func() (*mcpLink, error) { return s.link(0), nil })
	a.say(relayInit)
	a.hear(`"id":0`, `"protocolVersion"`)
	a.in.Close()
	<-a.end
	offline := func() (*mcpLink, error) { return offlineLink(), nil }
	a = startRelay(t, memory, offline)
	a.say(relayInit)
	a.hear(`"id":0`, `"result":{"protocolVersion"`)
	a.say(relayList)
	a.hear(`"id":1`, `"error"`, mcpUnreachable)

	if err := os.WriteFile(memory, []byte(`{"protocol":"2025-06-18","initialize":"text","tools":7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a = startRelay(t, memory, offline)
	a.say(relayList)
	a.hear(`"id":1`, `"error"`, mcpUnreachable)
	a.say(relayInit)
	a.hear(`"id":0`, `"error"`, mcpUnreachable)
}

// The connection can end in the middle of an answer; the app must get whole messages only.
func TestMCPRelayDropsHalfAnAnswer(t *testing.T) {
	fastRelay(t)
	s := &relayServer{t: t, seen: make(chan string, 32), hold: "tools/call"}
	var log strings.Builder
	a := startRelayWith(t, &mcpRelay{log: &log, dial: func() (*mcpLink, error) { return s.link(255), nil }})
	a.say(relayCall("1", "recall"))
	s.saw("tools/call:recall")
	_, _ = io.WriteString(s.out, "Welcome to the server\n"+`{"jsonrpc":"2.0","id":1,"result":{"content":[{"ty`)
	s.out.Close()
	a.hear(`"id":1`, `"isError":true`, mcpLostAnswer)
	a.in.Close()
	<-a.end
	if !strings.Contains(log.String(), "Welcome") || strings.Contains(log.String(), "content") {
		t.Fatal(log.String())
	}
}

// The server reads its next line only after its answer was taken, so the relay must take answers
// however many lines wait to go out.
func TestMCPRelayTakesManyCallsAtOnce(t *testing.T) {
	fastRelay(t)
	awake := make(chan struct{})
	s := &relayServer{t: t, seen: make(chan string, 512), busy: map[string]chan struct{}{"ping": awake}}
	mcpHold = 10 * time.Second
	a := startRelay(t, filepath.Join(t.TempDir(), "mcp.json"), func() (*mcpLink, error) { return s.link(0), nil })
	const calls = 200
	for range calls {
		a.say(relayCall("7", "recall"))
	}
	close(awake)
	for range calls {
		a.hear(`"id":7`, `"ok":true`)
	}
}

// Closing stdin does not cut off a call the server works on, but a lost one ends the client with an error.
func TestMCPRelayFinishesWhatTheAppLeft(t *testing.T) {
	fastRelay(t)
	done := make(chan struct{})
	s := &relayServer{t: t, seen: make(chan string, 32), busy: map[string]chan struct{}{"tools/call:slow": done}}
	dial := func() (*mcpLink, error) { return s.link(0), nil }
	a := startRelay(t, filepath.Join(t.TempDir(), "mcp.json"), dial)
	a.say(relayCall("1", "recall"))
	a.hear(`"id":1`, `"ok":true`)
	a.say(relayCall("2", "slow"))
	a.in.Close()
	time.Sleep(3 * mcpDrain)
	close(done)
	a.hear(`"id":2`, `"ok":true`)
	if code := <-a.end; code != 0 {
		t.Fatal("exit code", code)
	}

	s.set(func() { s.hold = "tools/call" })
	a = startRelay(t, filepath.Join(t.TempDir(), "mcp.json"), dial)
	a.say(relayCall("3", "remember"))
	a.in.Close()
	a.hear(`"id":3`, `"isError":true`, mcpLostAnswer)
	if code := <-a.end; code == 0 {
		t.Fatal("a lost call ended with exit code 0")
	}

	a = startRelay(t, filepath.Join(t.TempDir(), "mcp.json"), func() (*mcpLink, error) { return silentLink(), nil })
	a.say(relayCall("4", "remember"))
	a.in.Close()
	a.hear(`"id":4`, `"isError":true`, mcpUnreachable)
	if code := <-a.end; code == 0 {
		t.Fatal("a call that never left ended with exit code 0")
	}
}

// offlineLink is what ssh gives while the server cannot be reached.
func offlineLink() *mcpLink {
	in, out := io.Pipe()
	_ = in.Close()
	return newMCPLink(out, strings.NewReader(""), func() int { return 255 })
}

// silentLink is a connection that opens and then says nothing.
func silentLink() *mcpLink {
	in, appSide := io.Pipe()
	out, silent := io.Pipe()
	go func() { _, _ = io.Copy(io.Discard, in) }()
	l := newMCPLink(appSide, out, func() int { return -1 })
	l.stop = func() { silent.Close() }
	return l
}

func TestMCPRelayLeavesAConnectionThatNeverAnswers(t *testing.T) {
	fastRelay(t)
	mcpLogin, mcpHold = 100*time.Millisecond, 5*time.Second
	s := &relayServer{t: t, seen: make(chan string, 32)}
	dials := 0
	a := startRelay(t, filepath.Join(t.TempDir(), "mcp.json"), func() (*mcpLink, error) {
		if dials++; dials%2 == 1 { // the first one too
			return silentLink(), nil
		}
		return s.link(255), nil
	})
	a.say(relayCall("1", "recall"))
	a.hear(`"id":1`, `"ok":true`)
	s.out.Close()
	a.say(relayCall("2", "recall"))
	a.hear(`"id":2`, `"ok":true`)
}

// The server still works on a call the app cancelled, so its silence says nothing about the connection.
func TestMCPRelayWaitsBehindACancelledCall(t *testing.T) {
	fastRelay(t)
	done := make(chan struct{})
	s := &relayServer{t: t, seen: make(chan string, 32), busy: map[string]chan struct{}{"tools/call:slow": done}}
	var dials atomic.Int32
	a := startRelay(t, filepath.Join(t.TempDir(), "mcp.json"), func() (*mcpLink, error) { dials.Add(1); return s.link(255), nil })
	a.say(relayCall("1", "recall"))
	a.hear(`"id":1`, `"ok":true`)
	a.say(relayCall("2", "slow"))
	s.saw("tools/call:recall", "tools/call:slow")
	a.say(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`)
	a.say(relayCall("3", "recall"))
	time.Sleep(3 * mcpPingWait)
	close(done)
	a.hear(`"id":2`)
	a.hear(`"id":3`, `"ok":true`)
	if n := dials.Load(); n != 1 {
		t.Fatalf("%d connections", n)
	}
	s.saw("notifications/cancelled", "tools/call:recall")
	for method, call := range map[string]string{"tools/call:remember": relayCall("4", "remember"), "tools/list": relayList} {
		// A cancelled call that is lost is neither answered nor sent again.
		s.set(func() { s.hold, _, _ = strings.Cut(method, ":") })
		a.say(call)
		s.saw(method)
		a.say(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":4}}`)
		a.say(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
		s.saw("notifications/cancelled", "notifications/cancelled")
		s.set(func() { s.hold = "" })
		s.out.Close()
		time.Sleep(50 * time.Millisecond)
		a.say(relayCall("5", "recall"))
		a.hear(`"id":5`, `"ok":true`)
		s.saw("tools/call:recall")
	}
}

// Every line that wants an answer gets one, also without a connection.
func TestMCPRelayAnswersBatchesAndBrokenLines(t *testing.T) {
	fastRelay(t)
	s := &relayServer{t: t, seen: make(chan string, 32)}
	var down atomic.Bool
	a := startRelay(t, filepath.Join(t.TempDir(), "mcp.json"), func() (*mcpLink, error) {
		if down.Load() {
			return offlineLink(), nil
		}
		return s.link(255), nil
	})
	a.say(relayCall("1", "recall"))
	a.hear(`"id":1`)
	s.saw("tools/call:recall")
	batch := `[{"jsonrpc":"2.0","id":10,"method":"ping"},{"jsonrpc":"2.0","id":11,"method":"tools/call"},{"jsonrpc":"2.0","method":"notifications/x"}]`
	down.Store(true)
	s.out.Close()
	time.Sleep(50 * time.Millisecond)
	a.say(`{"id":7,`)
	a.hear(`"id":null`, `-32700`)
	a.say(`5`)
	a.hear(`"id":null`, `-32600`)
	a.say(batch)
	down.Store(false)
	a.hear(`[{"jsonrpc":"2.0","id":10,"result":{}}]`)
	s.saw("batch")

	s.set(func() { s.hold = "batch" })
	a.say(batch)
	s.saw("batch")
	s.out.Close()
	a.hear(`[{"jsonrpc":"2.0","id":10,"error":`, mcpLostAnswer, `{"jsonrpc":"2.0","id":11,"result":`, `"isError":true`, `}]`)
}

func TestMCPIDHasOneSpelling(t *testing.T) {
	if a, b := mcpID([]byte(`"\u003c\u00e9"`)), mcpID([]byte(`"<é"`)); a != b {
		t.Fatal(a, b)
	}
	if a, b := mcpID([]byte(`12345678901234567890`)), mcpID([]byte(`12345678901234567891`)); a == b {
		t.Fatal("two ids became one:", a)
	}
}

// ssh starts another program for a ProxyJump or ProxyCommand, and that one holds ssh's error output.
func TestMCPLinkEndsWithWhatItStarted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	ended := func(l *mcpLink) {
		t.Helper()
		select {
		case _, ok := <-l.lines:
			if ok {
				t.Fatal("unexpected line")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the connection did not end")
		}
	}
	l, err := startMCPLink([]string{"sh", "-c", "sleep 60 >/dev/null & exit 7"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ended(l)
	if code := l.exit(); code != 7 {
		t.Fatal("exit code", code)
	}

	late := filepath.Join(t.TempDir(), "late")
	l, err = startMCPLink([]string{"sh", "-c", `(sleep 2; echo >"$0") >/dev/null & echo up; exec cat`, late}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	<-l.lines
	l.stop()
	ended(l)
	time.Sleep(2500 * time.Millisecond)
	if exists(late) {
		t.Fatal("a program ssh had started went on")
	}
}
