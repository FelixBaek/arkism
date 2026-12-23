package capture

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
)

// An agent app starts `arkism windows mcp` once and keeps it for the whole session. The SSH
// connection under it ends whenever this computer sleeps or changes network, or the server
// restarts, and right after sign-in the network is often not there yet. An app does not start a
// tool server again after it ended, so the relay stays: it connects again, repeats the handshake
// and answers the requests that got no answer.

// Tests shorten these.
var (
	mcpRedial    = time.Second      // the first wait before connecting again; doubles up to mcpRedialMax
	mcpRedialMax = 30 * time.Second // also the pause between attempts while ssh is refused
	mcpHold      = 20 * time.Second // how long a request waits for the connection
	mcpGreetHold = 50 * time.Second // initialize without a remembered answer: apps give up after 60 seconds
	mcpCacheHold = 5 * time.Second  // how long initialize and tools/list wait when their last answer is remembered
	mcpQuiet     = 10 * time.Second // after this silence a call goes out only once the server answered a ping
	mcpPingWait  = 5 * time.Second  // a connection that does not answer that ping is dropped
	mcpDrain     = 30 * time.Second // after the app closed its side, how long started requests may finish
)

const (
	mcpProbeID = `"arkism-relay-probe"`
	mcpToolsID = `"arkism-relay-tools"`

	mcpUnreachable = "Arkism 서버에 연결되지 않아 실행하지 못했습니다. 자동으로 다시 연결하는 중이니 잠시 뒤 다시 시도하세요."
	mcpLostAnswer  = "답을 받기 전에 Arkism 서버와의 연결이 끊겼습니다. 이미 실행됐을 수 있으니, 저장이나 실행을 반복하기 전에 결과를 먼저 확인하세요."
)

// mcpLink is one connection to a skill router that speaks one JSON message a line.
type mcpLink struct {
	send    chan []byte
	gone    chan struct{} // closed when nothing reads send any more
	lines   chan []byte   // closed when the connection ended
	exit    func() int    // its exit code; valid once lines is closed
	stop    func()
	refused func() bool // ssh was turned away: trying again at once only repeats that
}

type mcpMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
}

// mcpCall is a request of the app that has no answer yet.
type mcpCall struct {
	id, method string
	line       []byte
	sent       bool
	until      time.Time // an unsent call is answered without the server after this
}

// mcpMemory is the last handshake and tool list of the server, so an app that starts before the
// network does still gets its tools. It holds no memory text and no token.
type mcpMemory struct {
	Protocol   string          `json:"protocol"` // what the app asked for when the answer was given
	Initialize json.RawMessage `json:"initialize"`
	Tools      json.RawMessage `json:"tools"`
}

type mcpRelay struct {
	dial   func() (*mcpLink, error)
	out    io.Writer
	log    io.Writer
	memory string // path of mcpMemory

	link       *mcpLink
	begun      bool      // the server answered on this link and knows the session
	ready      bool      // calls may be sent now
	heard      time.Time // when the server last said something
	pingUntil  time.Time // when a silent link is given up; zero: never
	everReady  bool
	leaving    bool   // the app closed its side and has every answer
	refused    bool   // the last attempt was turned away
	greeting   []byte // the app's initialize, once it was answered
	greeted    []byte // the app's notifications/initialized
	tools      json.RawMessage
	calls      []*mcpCall
	swallow    map[string]bool // answers on this link that the app did not ask for
	wait       time.Duration
	lastDial   time.Time
	redial     <-chan time.Time
	known      mcpMemory
	outageTold bool
}

// winMCPMain keeps the app's MCP stdio session on the server's skill router and returns its exit code.
func winMCPMain(origin string, stdin io.Reader, stdout, stderr io.Writer) int {
	r := &mcpRelay{out: stdout, log: stderr, memory: filepath.Join(winState, "mcp-"+origin+".json"), dial: func() (*mcpLink, error) {
		argv, err := winSSHCommand(origin, "mcp") // read again each time: the app may have moved to another server
		if err != nil {
			return nil, err
		}
		return startMCPLink(argv, stderr)
	}}
	return r.run(stdin)
}

// mcpRefusal watches ssh's error output for a refusal that another attempt cannot change.
type mcpRefusal struct {
	w    io.Writer
	seen atomic.Bool
}

func (f *mcpRefusal) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("Permission denied")) || bytes.Contains(p, []byte("Host key verification failed")) {
		f.seen.Store(true)
	}
	return f.w.Write(p)
}

func startMCPLink(argv []string, stderr io.Writer) (*mcpLink, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	refusal := &mcpRefusal{w: stderr}
	cmd.Stderr = refusal
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	l := newMCPLink(in, out, func() int {
		err := cmd.Wait()
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return exit.ExitCode()
		}
		if err != nil {
			return 1
		}
		return 0
	})
	l.stop, l.refused = func() { _ = cmd.Process.Kill() }, refusal.seen.Load
	return l, nil
}

// newMCPLink moves lines between a router's pipes and the relay; wait is called once out has ended.
func newMCPLink(in io.WriteCloser, out io.Reader, wait func() int) *mcpLink {
	code := 0
	l := &mcpLink{send: make(chan []byte, 64), gone: make(chan struct{}), lines: make(chan []byte), exit: func() int { return code },
		stop: func() {}, refused: func() bool { return false }}
	ended := make(chan struct{})
	go func() { // a slow connection must not hold up the answers to the app
		defer close(l.gone)
		defer in.Close()
		for {
			select {
			case line, ok := <-l.send:
				if !ok {
					return
				}
				if _, err := in.Write(line); err != nil {
					return // the reader below sees the end of the connection
				}
			case <-ended:
				return
			}
		}
	}()
	go func() {
		mcpLines(out, l.lines)
		close(ended)
		code = wait()
		close(l.lines)
	}()
	return l
}

// mcpLines sends each non-empty line of r, however long, until r ends.
func mcpLines(r io.Reader, lines chan<- []byte) {
	in := bufio.NewReader(r)
	for {
		line, err := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			lines <- append(bytes.TrimRight(line, "\r\n"), '\n')
		}
		if err != nil {
			return
		}
	}
}

func (r *mcpRelay) run(stdin io.Reader) int {
	r.wait, r.swallow = mcpRedial, map[string]bool{}
	if raw, err := os.ReadFile(r.memory); err != nil || json.Unmarshal(raw, &r.known) != nil {
		r.known = mcpMemory{}
	}
	if err := r.connect(); err != nil { // a setting is wrong; waiting does not mend it
		fmt.Fprintln(r.log, err)
		return 1
	}
	app := make(chan []byte)
	go func() { mcpLines(stdin, app); close(app) }()
	tick := time.NewTicker(min(mcpCacheHold, mcpHold) / 10)
	defer tick.Stop()
	var closing <-chan time.Time
	for {
		var lines <-chan []byte
		if r.link != nil {
			lines = r.link.lines
		}
		select {
		case line, ok := <-app:
			if !ok {
				app, closing = nil, time.After(mcpDrain)
				break
			}
			r.fromApp(line)
		case line, ok := <-lines:
			if ok {
				r.fromServer(line)
				break
			}
			if code, end := r.lost(app == nil); end {
				return code
			}
		case <-r.redial:
			if err := r.connect(); err != nil {
				fmt.Fprintln(r.log, err)
				r.later()
			}
		case <-tick.C:
			r.expire(time.Now())
		case <-closing:
			if r.link != nil {
				r.link.stop()
			}
			return 0
		}
		if app == nil && r.left() {
			return 0
		}
	}
}

// left runs when the app closed its side: once it has every answer the connection may end.
func (r *mcpRelay) left() bool {
	if len(r.calls) == 0 && r.link != nil && !r.leaving {
		r.leaving = true
		close(r.link.send)
	}
	return len(r.calls) == 0 && r.link == nil
}

func (r *mcpRelay) connect() error {
	r.redial, r.lastDial = nil, time.Now()
	link, err := r.dial()
	if err != nil {
		return err
	}
	r.link, r.swallow = link, map[string]bool{}
	r.ping()
	return nil
}

// ping holds the calls back until the server answers. What waits here was surely not run, so it can go
// out on the next connection, while a call lost on a dead one may have run and is not repeated.
func (r *mcpRelay) ping() {
	r.ready = false
	r.send([]byte(`{"jsonrpc":"2.0","id":` + mcpProbeID + `,"method":"ping"}` + "\n"))
}

func (r *mcpRelay) send(line []byte) {
	select {
	case r.link.send <- line:
	case <-r.link.gone: // lost follows
	}
}

// later plans the next attempt.
func (r *mcpRelay) later() {
	r.redial = time.After(r.wait)
	r.wait = min(2*r.wait, mcpRedialMax)
}

// lost handles the end of the connection; end is true when the relay is done too.
func (r *mcpRelay) lost(closing bool) (code int, end bool) {
	link, code := r.link, r.link.exit()
	r.link, r.begun, r.ready, r.pingUntil, r.refused = nil, false, false, time.Time{}, link.refused()
	if closing && len(r.calls) == 0 {
		return code, true
	}
	const sshFailed = 255
	if !r.everReady && (code != sshFailed || r.refused) {
		return code, true // the server's program or the sign-in does not work: the app should show that
	}
	if !r.outageTold {
		r.outageTold = true
		fmt.Fprintln(r.log, "Arkism: 서버와의 연결이 끊겨 다시 연결합니다.")
	}
	kept := r.calls[:0]
	for _, c := range r.calls {
		switch {
		case !c.sent:
		case c.method == "initialize" || c.method == "tools/list" || c.method == "ping":
			c.sent, c.until = false, time.Now().Add(r.hold(c))
		default:
			r.fail(c, mcpLostAnswer)
			continue
		}
		kept = append(kept, c)
	}
	r.calls = kept
	if r.refused {
		r.wait = mcpRedialMax
	}
	r.later()
	return 0, false
}

// remembered is the answer the server gave to the same handshake or list before, if any.
func (r *mcpRelay) remembered(c *mcpCall) json.RawMessage {
	switch {
	case c.method == "initialize" && r.known.Protocol == mcpProtocol(c.line):
		return r.known.Initialize
	case c.method == "tools/list":
		return r.known.Tools
	}
	return nil
}

func (r *mcpRelay) hold(c *mcpCall) time.Duration {
	switch {
	case r.remembered(c) != nil:
		return mcpCacheHold
	case c.method == "initialize":
		return mcpGreetHold
	}
	return mcpHold
}

func (r *mcpRelay) fromApp(line []byte) {
	var m mcpMessage
	parsed := json.Unmarshal(line, &m) == nil
	switch {
	case parsed && m.Method != "" && m.ID != nil:
		c := &mcpCall{id: string(m.ID), method: m.Method, line: line}
		c.until = time.Now().Add(r.hold(c))
		r.calls = append(r.calls, c)
		if r.link == nil && !r.refused && time.Since(r.lastDial) > mcpRedial {
			r.redial = time.After(0) // someone is waiting: do not sit out the pause
		}
		r.flush()
		return
	case parsed && m.Method == "notifications/initialized":
		r.greeted = line
	case parsed && m.Method == "notifications/cancelled":
		var p struct {
			ID json.RawMessage `json:"requestId"`
		}
		_ = json.Unmarshal(m.Params, &p)
		r.take(string(p.ID))
	}
	if r.begun { // without a connection there is nothing a notification or a late answer could reach
		r.send(line)
	}
}

// take removes the open call with this id and returns it.
func (r *mcpRelay) take(id string) *mcpCall {
	for i, c := range r.calls {
		if c.id == id {
			r.calls = append(r.calls[:i], r.calls[i+1:]...)
			return c
		}
	}
	return nil
}

func (r *mcpRelay) flush() {
	if !r.ready {
		return
	}
	open, unsent := false, false
	for _, c := range r.calls {
		open, unsent = open || c.sent, unsent || !c.sent
	}
	// This computer may have slept since the last answer. A server at work on a call is not asked: it
	// answers in order.
	if unsent && !open && time.Since(r.heard) > mcpQuiet {
		r.pingUntil = time.Now().Add(mcpPingWait)
		r.ping()
		return
	}
	r.release()
}

func (r *mcpRelay) release() {
	for _, c := range r.calls {
		if !c.sent {
			c.sent = true
			r.send(c.line)
		}
	}
}

func (r *mcpRelay) fromServer(line []byte) {
	r.heard = time.Now()
	var m mcpMessage
	if json.Unmarshal(line, &m) != nil || m.Method != "" || m.ID == nil { // a batch, a notification or the server's own request
		r.write(line)
		return
	}
	id := string(m.ID)
	if id == mcpProbeID && !r.ready {
		r.ready, r.pingUntil = true, time.Time{}
		if !r.begun {
			r.begin()
		}
		r.release()
		return
	}
	if r.swallow[id] {
		delete(r.swallow, id)
		if id == mcpToolsID && m.Result != nil && !bytes.Equal(m.Result, r.tools) {
			r.tools, r.known.Tools = m.Result, m.Result
			r.remember()
			r.write([]byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` + "\n"))
		}
		return
	}
	if c := r.take(id); c != nil && m.Result != nil {
		switch c.method {
		case "initialize":
			r.greeting = c.line
			r.known.Protocol, r.known.Initialize = mcpProtocol(c.line), m.Result
			r.remember()
		case "tools/list":
			r.tools, r.known.Tools = m.Result, m.Result
			r.remember()
		}
	}
	r.write(line)
}

// begin runs when the server first answers on a new link: the router there knows nothing of this
// session, so the handshake the app already had is repeated before anything else is sent.
func (r *mcpRelay) begin() {
	r.begun, r.everReady, r.wait = true, true, mcpRedial
	if r.outageTold {
		r.outageTold = false
		fmt.Fprintln(r.log, "Arkism: 서버에 다시 연결했습니다.")
	}
	if r.greeting != nil && !r.leaving {
		var m mcpMessage
		_ = json.Unmarshal(r.greeting, &m)
		r.swallow[string(m.ID)] = true
		r.send(r.greeting)
		if r.greeted != nil {
			r.send(r.greeted)
		}
		if r.tools != nil { // the server may offer other tools than the app was told
			r.swallow[mcpToolsID] = true
			r.send([]byte(`{"jsonrpc":"2.0","id":` + mcpToolsID + `,"method":"tools/list"}` + "\n"))
		}
	}
}

// expire drops a connection that stays silent and answers the calls that waited long enough for one.
func (r *mcpRelay) expire(now time.Time) {
	if !r.pingUntil.IsZero() && now.After(r.pingUntil) {
		r.pingUntil = time.Time{}
		r.link.stop()
	}
	var due []*mcpCall
	kept := r.calls[:0]
	for _, c := range r.calls {
		if c.sent || now.Before(c.until) {
			kept = append(kept, c)
		} else {
			due = append(due, c)
		}
	}
	r.calls = kept
	for _, c := range due {
		known := r.remembered(c)
		if known == nil {
			r.fail(c, mcpUnreachable)
			continue
		}
		if c.method == "initialize" {
			r.greeting = c.line
		} else {
			r.tools = known
		}
		r.answer(c.id, "result", known)
	}
}

func mcpProtocol(line []byte) string {
	var m struct {
		Params struct {
			Version string `json:"protocolVersion"`
		} `json:"params"`
	}
	_ = json.Unmarshal(line, &m)
	return m.Params.Version
}

// fail answers a call with text the model reads (a tool call) or the app shows (anything else).
func (r *mcpRelay) fail(c *mcpCall, text string) {
	if c.method == "tools/call" {
		r.answer(c.id, "result", mcpJSON(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": true}))
		return
	}
	r.answer(c.id, "error", mcpJSON(map[string]any{"code": -32000, "message": text}))
}

func mcpJSON(v any) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // plain maps, strings and JSON the server sent
	return bytes.TrimSpace(b.Bytes())
}

func (r *mcpRelay) answer(id, key string, value json.RawMessage) {
	r.write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"` + key + `":` + string(value) + "}\n"))
}

func (r *mcpRelay) write(line []byte) { _, _ = r.out.Write(line) } // a closed stdout means the app left; stdin ends too

func (r *mcpRelay) remember() {
	if os.MkdirAll(filepath.Dir(r.memory), 0o700) == nil {
		_ = host.AtomicWrite(r.memory, string(mcpJSON(r.known))) // without it the next start only waits longer
	}
}
