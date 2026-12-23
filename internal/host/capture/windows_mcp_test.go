package capture

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// relayServer is a skill router the test can cut off at any moment.
type relayServer struct {
	t     *testing.T
	seen  chan string // "method" or "method:name" of what arrived on the current connection
	out   *io.PipeWriter
	tools string
	hold  string // a method that gets no answer
}

func (s *relayServer) link(code int) *mcpLink {
	in, appSide := io.Pipe()
	serverSide, out := io.Pipe()
	s.out = out
	go func() {
		defer out.Close()
		lines := bufio.NewScanner(in)
		for lines.Scan() {
			var m struct {
				ID     json.RawMessage
				Method string
				Params struct{ Name string }
			}
			if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
				s.t.Error(err)
			}
			if m.Method == "ping" {
				_, _ = io.WriteString(out, `{"jsonrpc":"2.0","id":`+string(m.ID)+`,"result":{}}`+"\n")
				continue
			}
			s.seen <- strings.TrimSuffix(m.Method+":"+m.Params.Name, ":")
			result := `{"ok":true}`
			switch m.Method {
			case "initialize":
				result = `{"protocolVersion":"2025-03-26","capabilities":{"tools":{"listChanged":true}}}`
			case "tools/list":
				result = s.tools
			}
			if m.ID != nil && m.Method != s.hold {
				_, _ = io.WriteString(out, `{"jsonrpc":"2.0","id":`+string(m.ID)+`,"result":`+result+"}\n")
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
	in, appIn := io.Pipe()
	appOut, out := io.Pipe()
	a := &relayApp{t: t, in: appIn, out: make(chan string, 32), end: make(chan int, 1)}
	r := &mcpRelay{dial: dial, out: out, log: io.Discard, memory: memory}
	go func() { a.end <- r.run(in); out.Close() }()
	go func() {
		lines := bufio.NewScanner(appOut)
		for lines.Scan() {
			a.out <- lines.Text()
		}
	}()
	t.Cleanup(func() { appIn.Close() })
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
		&mcpGreetHold: 5 * time.Second, &mcpCacheHold: 100 * time.Millisecond, &mcpQuiet: 0, &mcpPingWait: 200 * time.Millisecond} {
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
	s.hold = "tools/call"
	a.say(relayCall("3", "remember"))
	s.saw("tools/call:remember")
	s.hold, s.tools = "", `{"tools":[{"name":"recall"},{"name":"remember"}]}`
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
		in, out := io.Pipe()
		_ = in.Close()
		return newMCPLink(out, strings.NewReader(""), func() int { return 255 }), nil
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
}
