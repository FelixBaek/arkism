package capture

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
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
	mcpRedial     = time.Second // the first wait before connecting again; doubles up to mcpRedialMax
	mcpRedialMax  = 30 * time.Second
	mcpRefusedGap = 5 * time.Minute  // the least time between two logins once the server refused one: a server may bar an address that fails often
	mcpHold       = 20 * time.Second // how long a request waits for the connection
	mcpGreetHold  = 50 * time.Second // initialize without a remembered answer: apps give up after 60 seconds
	mcpCacheHold  = 5 * time.Second  // how long initialize and tools/list wait when their last answer is remembered
	mcpQuiet      = 10 * time.Second // after this silence a call goes out only once the server answered a ping
	mcpPingWait   = 5 * time.Second  // a connection that does not answer that ping is dropped
	mcpLogin      = 30 * time.Second // a new connection on which the server says nothing for this long is dropped
	mcpDrain      = 30 * time.Second // after the app closed its side, how long to go on without a connection
)

const (
	mcpProbeID = `"arkism-relay-probe"`
	mcpToolsID = `"arkism-relay-tools"`
	mcpBatchID = "[" // no JSON id looks like this

	mcpUnreachable = "Arkism 서버에 연결되지 않아 실행하지 못했습니다. 자동으로 다시 연결하는 중이니 잠시 뒤 다시 시도하세요."
	mcpTurnedAway  = "Arkism 서버가 이 컴퓨터의 SSH 로그인을 거부했거나 서버의 호스트 키가 바뀌어 실행하지 못했습니다. 기다려도 풀리지 않습니다. 사용자가 Arkism 앱에서 서버에 다시 연결한 뒤 시도하세요."
	mcpLostAnswer  = "답을 받기 전에 Arkism 서버와의 연결이 끊겼습니다. 이미 실행됐을 수 있으니, 저장이나 실행을 반복하기 전에 결과를 먼저 확인하세요."
)

// mcpLink is one connection to a skill router that speaks one JSON message a line.
type mcpLink struct {
	send    chan []byte
	lines   chan []byte // closed when the connection ended
	exit    func() int  // its exit code; valid once lines is closed
	stop    func()
	refused func() bool // ssh said that it was turned away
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
	batch      []*mcpCall // the requests of a JSON-RPC batch, which the server answers with one line
	sent       bool
	cancelled  bool      // the app wants no answer, but the server still works on it
	until      time.Time // an unsent call is answered without the server after this
}

// mcpLine is a line on its way to the server, with the call it carries, if any.
type mcpLine struct {
	text []byte
	call *mcpCall
}

// mcpMemory is the last handshake and tool list of the server, so an app that starts before the
// network does still gets its tools. It holds no memory text and no token.
type mcpMemory struct {
	Protocol   string          `json:"protocol"` // what the app asked for when the answer was given
	Initialize json.RawMessage `json:"initialize,omitempty"`
	Tools      json.RawMessage `json:"tools,omitempty"`
}

// recallMCP reads path. What is no answer of a router, as in a damaged file, must not reach the app.
func recallMCP(path string) mcpMemory {
	var m mcpMemory
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &m) != nil {
		return mcpMemory{}
	}
	if !mcpIsHandshake(m.Initialize) {
		m.Initialize = nil
	}
	if !mcpHasTools(m.Tools) {
		m.Tools = nil
	}
	return m
}

func mcpIsHandshake(result json.RawMessage) bool {
	var m struct {
		Version string `json:"protocolVersion"`
	}
	return json.Unmarshal(result, &m) == nil && m.Version != ""
}

// mcpHasTools tells a tool list from the empty one a router gives while its API does not answer, as
// right after the server restarted.
func mcpHasTools(result json.RawMessage) bool {
	var m struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	return json.Unmarshal(result, &m) == nil && len(m.Tools) > 0
}

type mcpRelay struct {
	dial    func() (*mcpLink, error)
	out     io.Writer
	log     io.Writer
	memory  string // path of mcpMemory
	profile string // path of the app's connection settings, written again when the user connects there

	link       *mcpLink
	queue      []mcpLine // not yet taken by link
	begun      bool      // the server answered on this link and knows the session
	ready      bool      // calls may be sent now
	heard      time.Time // when the server last said something
	pingUntil  time.Time // when a silent link is given up; zero: never
	dropped    bool      // it was
	leaving    bool      // nothing more goes out on this link
	everReady  bool
	closed     bool      // the app closed its side
	code       int       // the exit code when the server's program gives none
	leaveBy    time.Time // when a closed relay without a connection ends
	refused    bool      // the last login was turned away
	profileAt  time.Time // when profile had been written at the last attempt
	greeting   []byte    // the app's initialize, once it was answered
	greeted    []byte    // the app's notifications/initialized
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
	r := &mcpRelay{out: stdout, log: stderr, memory: filepath.Join(winState, "mcp-"+origin+".json"), profile: winLocalConnPath(), dial: func() (*mcpLink, error) {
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

// The bracket tells ssh's own words from a program's on the server ("cat: motd: Permission denied").
var mcpRefusals = [][]byte{[]byte("Permission denied ("), []byte("Host key verification failed"), []byte("Too many authentication failures")}

func (f *mcpRefusal) Write(p []byte) (int, error) {
	for _, words := range mcpRefusals {
		if bytes.Contains(p, words) {
			f.seen.Store(true)
		}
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
	cmd.Stderr, cmd.WaitDelay = refusal, 2*time.Second // a child of ssh may still hold stderr when ssh is gone
	stop := func() { _ = cmd.Process.Kill() }
	if argv[0] == host.Executable() { // the built-in Arkism: its router may finish a call when the app ends this program
		err = cmd.Start()
	} else {
		stop, err = startContractProcess(cmd) // with the ssh a ProxyJump or ProxyCommand starts
	}
	if err != nil {
		return nil, err
	}
	stop = sync.OnceFunc(stop)
	l := newMCPLink(in, out, func() int {
		_ = cmd.Wait() // the exit code says it
		stop()
		return cmd.ProcessState.ExitCode()
	})
	l.stop, l.refused = stop, refusal.seen.Load
	return l, nil
}

// newMCPLink moves lines between a router's pipes and the relay; wait is called once out has ended.
func newMCPLink(in io.WriteCloser, out io.Reader, wait func() int) *mcpLink {
	code := 0
	l := &mcpLink{send: make(chan []byte), lines: make(chan []byte), exit: func() int { return code },
		stop: func() {}, refused: func() bool { return false }}
	ended := make(chan struct{})
	go func() { // a slow connection must not hold up the answers to the app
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
		mcpLines(out, l.lines, false) // an answer cut off with the connection is no message
		close(ended)
		code = wait()
		close(l.lines)
	}()
	return l
}

// mcpLines sends each non-empty line of r, however long, until r ends; rest: also what follows the last newline.
func mcpLines(r io.Reader, lines chan<- []byte, rest bool) {
	in := bufio.NewReader(r)
	for {
		line, err := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 && (err == nil || rest) {
			lines <- append(bytes.TrimRight(line, "\r\n"), '\n')
		}
		if err != nil {
			return
		}
	}
}

func (r *mcpRelay) run(stdin io.Reader) int {
	r.wait, r.known = mcpRedial, recallMCP(r.memory)
	if err := r.connect(); err != nil { // a setting is wrong; waiting does not mend it
		fmt.Fprintln(r.log, err)
		return 1
	}
	app := make(chan []byte)
	go func() { mcpLines(stdin, app, true); close(app) }()
	tick := time.NewTicker(min(mcpCacheHold, mcpHold) / 10)
	defer tick.Stop()
	for {
		// Nothing here waits for the server to take a line: it may be waiting for this loop to take its answer.
		var lines <-chan []byte
		var send chan<- []byte
		var next mcpLine
		if r.link != nil {
			lines = r.link.lines
			if len(r.queue) > 0 {
				send, next = r.link.send, r.queue[0]
			}
		}
		select {
		case line, ok := <-app:
			if !ok {
				app, r.closed, r.leaveBy = nil, true, time.Now().Add(mcpDrain)
				break
			}
			r.fromApp(line)
		case send <- next.text:
			r.queue = r.queue[1:]
		case line, ok := <-lines:
			if ok {
				r.fromServer(line)
				break
			}
			if code, end := r.lost(); end {
				return code
			}
		case <-r.redial:
			if err := r.connect(); err != nil {
				fmt.Fprintln(r.log, err)
				r.later()
			}
		case now := <-tick.C:
			r.expire(now)
			if r.overdue(now) {
				return r.abandon()
			}
		}
		if r.closed && r.left() {
			return r.code
		}
	}
}

// open says whether the app still waits for an answer.
func (r *mcpRelay) open() bool {
	return slices.ContainsFunc(r.calls, func(c *mcpCall) bool { return !c.cancelled })
}

// left runs when the app closed its side. Once every call is on its way the server is told too: its
// program answers what it has and ends, and the connection with it.
func (r *mcpRelay) left() bool {
	if r.link == nil {
		return !r.open()
	}
	waiting := slices.ContainsFunc(r.calls, func(c *mcpCall) bool { return !c.sent })
	if !waiting && len(r.queue) == 0 && !r.leaving {
		r.leaving = true
		close(r.link.send)
	}
	return false
}

// overdue says that the app is gone and no server is at work on what it left behind.
func (r *mcpRelay) overdue(now time.Time) bool {
	if r.begun && r.open() {
		r.leaveBy = now.Add(mcpDrain)
	}
	return r.closed && now.After(r.leaveBy)
}

func (r *mcpRelay) abandon() int {
	if r.link != nil {
		r.link.stop()
	}
	for _, c := range r.calls {
		if c.sent {
			r.fail(c, mcpLostAnswer)
		} else {
			r.fail(c, mcpUnreachable)
		}
	}
	return r.code
}

func (r *mcpRelay) connect() error {
	r.redial, r.lastDial, r.profileAt = nil, time.Now(), r.profileTime()
	link, err := r.dial()
	if err != nil {
		return err
	}
	r.link, r.queue, r.swallow, r.dropped, r.leaving = link, nil, map[string]bool{}, false, false
	r.ping(mcpLogin)
	return nil
}

// profileTime is when the app last wrote its connection settings.
func (r *mcpRelay) profileTime() time.Time {
	info, err := os.Stat(r.profile)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// ping holds the calls back until the server answers. What waits here was surely not run, so it can go
// out on the next connection, while a call lost on a dead one may have run and is not repeated.
func (r *mcpRelay) ping(wait time.Duration) {
	r.ready, r.pingUntil = false, time.Now().Add(wait)
	r.send([]byte(`{"jsonrpc":"2.0","id":`+mcpProbeID+`,"method":"ping"}`+"\n"), nil)
}

func (r *mcpRelay) send(line []byte, c *mcpCall) {
	if !r.leaving {
		r.queue = append(r.queue, mcpLine{line, c})
	}
}

// later plans the next attempt.
func (r *mcpRelay) later() {
	r.redial = time.After(r.wait)
	r.wait = min(2*r.wait, mcpRedialMax)
}

// turnedAway says that the login was refused and nothing is tried until someone calls again.
func (r *mcpRelay) turnedAway() bool { return r.refused && r.link == nil && r.redial == nil }

// lost handles the end of the connection; end is true when the relay is done too.
func (r *mcpRelay) lost() (code int, end bool) {
	const sshFailed = 255
	code = r.link.exit()
	r.refused = !r.begun && code == sshFailed && r.link.refused()
	r.link, r.begun, r.ready, r.pingUntil = nil, false, false, time.Time{}
	if !r.everReady && !r.dropped && (code != sshFailed || r.refused) {
		return code, true // the server's program or the sign-in does not work: the app should show that
	}
	r.keepUnrun()
	if r.closed && !r.open() {
		return cmp.Or(code, r.code), true
	}
	if !r.outageTold {
		r.outageTold = true
		fmt.Fprintln(r.log, "Arkism: 서버와의 연결이 끊겨 다시 연결합니다.")
	}
	if r.refused {
		fmt.Fprintln(r.log, "Arkism: 서버가 로그인을 거부했습니다. Arkism 앱에서 서버에 다시 연결하세요.")
	} else {
		r.later()
	}
	return 0, false
}

// keepUnrun leaves the calls that may go out on the next connection and answers the others.
func (r *mcpRelay) keepUnrun() {
	for _, l := range r.queue { // these never left
		if l.call != nil {
			l.call.sent, l.call.until = false, time.Now().Add(r.hold(l.call))
		}
	}
	r.queue = nil
	calls := r.calls
	r.calls = nil
	for _, c := range calls {
		switch {
		case c.cancelled:
			continue
		case !c.sent:
		case c.method == "initialize" || c.method == "tools/list" || c.method == "ping":
			c.sent, c.until = false, time.Now().Add(r.hold(c))
		default:
			r.fail(c, mcpLostAnswer)
			continue
		}
		r.calls = append(r.calls, c)
	}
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
	line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
	if !json.Valid(line) {
		r.reject(-32700, "parse error: each line must be one JSON-RPC message")
		return
	}
	var batch []json.RawMessage
	_ = json.Unmarshal(line, &batch)
	var m mcpMessage
	err := json.Unmarshal(line, &m)
	switch {
	case len(batch) > 0:
		if c := mcpBatch(line, batch); c != nil {
			r.ask(c)
			return
		}
	case err != nil && !r.begun:
		r.reject(-32600, "invalid request: send one JSON-RPC object, or a non-empty array of them")
		return
	case err == nil && m.Method != "" && m.ID != nil:
		r.ask(&mcpCall{id: mcpID(m.ID), method: m.Method, line: line})
		return
	case m.Method == "notifications/initialized":
		r.greeted = line
	case m.Method == "notifications/cancelled" && !r.cancel(m.Params):
		return // the server never saw that call
	}
	if r.begun { // without a connection there is nothing a notification or a late answer could reach
		r.send(line, nil)
	}
}

// ask takes a request of the app; it goes out as soon as the server answers.
func (r *mcpRelay) ask(c *mcpCall) {
	c.until = time.Now().Add(r.hold(c))
	r.calls = append(r.calls, c)
	pause := mcpRedial
	if r.refused && r.profileAt.Equal(r.profileTime()) {
		pause = mcpRefusedGap
	}
	if r.link == nil && time.Since(r.lastDial) > pause {
		r.redial = time.After(0) // someone is waiting: do not sit out the pause
	}
	r.flush()
}

// cancel marks the call the app gave up; it is false when the server need not know.
func (r *mcpRelay) cancel(params json.RawMessage) bool {
	var p struct {
		ID json.RawMessage `json:"requestId"`
	}
	_ = json.Unmarshal(params, &p)
	c := r.take(mcpID(p.ID))
	if c == nil {
		return true
	}
	if c.sent {
		c.cancelled = true
		r.calls = append(r.calls, c)
	}
	return c.sent
}

// mcpBatch is a JSON-RPC batch as one call, or nil when nothing in it wants an answer.
func mcpBatch(line []byte, entries []json.RawMessage) *mcpCall {
	b := &mcpCall{id: mcpBatchID, line: line}
	for _, entry := range entries {
		var m mcpMessage
		if err := json.Unmarshal(entry, &m); err != nil || m.ID != nil {
			b.batch = append(b.batch, &mcpCall{id: mcpID(m.ID), method: m.Method})
		}
	}
	if b.batch == nil {
		return nil
	}
	return b
}

// mcpID is an id in one spelling: the server may escape it in another way than the app did.
func mcpID(raw json.RawMessage) string {
	var id any
	in := json.NewDecoder(bytes.NewReader(raw))
	in.UseNumber()
	_ = in.Decode(&id)
	return string(mcpJSON(id))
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
		r.ping(mcpPingWait)
		return
	}
	r.release()
}

func (r *mcpRelay) release() {
	for _, c := range r.calls {
		if !c.sent {
			c.sent = true
			r.send(c.line, c)
		}
	}
}

func (r *mcpRelay) fromServer(line []byte) {
	r.heard = time.Now().Round(0) // the wall clock: the other one may stand still while the computer sleeps
	var m mcpMessage
	err := json.Unmarshal(line, &m)
	switch {
	case !json.Valid(line): // a login script on the server that prints something
		_, _ = r.log.Write(line)
		return
	case line[0] == '[':
		r.take(mcpBatchID)
	}
	if err != nil || m.Method != "" || m.ID == nil { // a batch, a notification or the server's own request
		r.write(line)
		return
	}
	id := mcpID(m.ID)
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
		if id == mcpToolsID && mcpHasTools(m.Result) && !bytes.Equal(m.Result, r.tools) {
			r.learn(m.Result)
			r.write([]byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` + "\n"))
		}
		return
	}
	c := r.take(id)
	if c != nil && c.method == "tools/list" && m.Result != nil && !mcpHasTools(m.Result) && r.known.Tools != nil {
		r.tools = r.known.Tools // the router says itself when it can read the list
		r.answer(c.id, "result", r.tools)
		return
	}
	if c != nil {
		r.note(c, m.Result)
	}
	r.write(line)
}

// note keeps what the next connection and the next start of the app need of an answer.
func (r *mcpRelay) note(c *mcpCall, result json.RawMessage) {
	switch {
	case c.method == "initialize" && mcpIsHandshake(result):
		r.greeting = c.line
		r.known.Protocol, r.known.Initialize = mcpProtocol(c.line), result
		r.remember()
	case c.method == "tools/list" && mcpHasTools(result):
		r.learn(result)
	case c.method == "tools/list" && result != nil:
		r.tools = result
	}
}

// learn keeps the tool list the app has from now on.
func (r *mcpRelay) learn(tools json.RawMessage) {
	r.tools, r.known.Tools = tools, tools
	r.remember()
}

// begin runs when the server first answers on a new link: the router there knows nothing of this
// session, so the handshake the app already had is repeated before anything else is sent.
func (r *mcpRelay) begin() {
	r.begun, r.everReady, r.refused, r.wait = true, true, false, mcpRedial
	if r.outageTold {
		r.outageTold = false
		fmt.Fprintln(r.log, "Arkism: 서버에 다시 연결했습니다.")
	}
	if r.greeting != nil {
		var m mcpMessage
		_ = json.Unmarshal(r.greeting, &m)
		r.swallow[mcpID(m.ID)] = true
		r.send(r.greeting, nil)
		if r.greeted != nil {
			r.send(r.greeted, nil)
		}
		if r.tools != nil { // the server may offer other tools than the app was told
			r.swallow[mcpToolsID] = true
			r.send([]byte(`{"jsonrpc":"2.0","id":`+mcpToolsID+`,"method":"tools/list"}`+"\n"), nil)
		}
	}
}

// expire drops a connection that stays silent and answers the calls that waited long enough for one.
func (r *mcpRelay) expire(now time.Time) {
	if !r.pingUntil.IsZero() && now.After(r.pingUntil) {
		r.pingUntil, r.dropped = time.Time{}, true
		r.link.stop()
	}
	text := mcpUnreachable
	if r.turnedAway() {
		text = mcpTurnedAway
	}
	calls := r.calls
	r.calls = nil
	for _, c := range calls {
		if c.sent || now.Before(c.until) && !r.turnedAway() {
			r.calls = append(r.calls, c)
			continue
		}
		known := r.remembered(c)
		switch {
		case known == nil:
			r.fail(c, text)
			continue
		case c.method == "initialize":
			r.greeting = c.line
		default:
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
	if c.cancelled {
		return
	}
	if r.closed {
		r.code = 1
	}
	if c.batch == nil {
		r.write(append(mcpFailure(c, text), '\n'))
		return
	}
	var answers [][]byte
	for _, one := range c.batch {
		answers = append(answers, mcpFailure(one, text))
	}
	r.write(slices.Concat([]byte("["), bytes.Join(answers, []byte(",")), []byte("]\n")))
}

func mcpFailure(c *mcpCall, text string) []byte {
	if c.method == "tools/call" {
		return mcpAnswer(c.id, "result", mcpJSON(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": true}))
	}
	return mcpAnswer(c.id, "error", mcpJSON(map[string]any{"code": -32000, "message": text}))
}

// reject answers a line that has no id to answer under.
func (r *mcpRelay) reject(code int, text string) {
	r.answer("null", "error", mcpJSON(map[string]any{"code": code, "message": text}))
}

func mcpJSON(v any) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // plain maps, strings and JSON the server sent
	return bytes.TrimSpace(b.Bytes())
}

func mcpAnswer(id, key string, value json.RawMessage) []byte {
	return []byte(`{"jsonrpc":"2.0","id":` + id + `,"` + key + `":` + string(value) + "}")
}

func (r *mcpRelay) answer(id, key string, value json.RawMessage) {
	r.write(append(mcpAnswer(id, key, value), '\n'))
}

func (r *mcpRelay) write(line []byte) { _, _ = r.out.Write(line) } // a closed stdout means the app left; stdin ends too

func (r *mcpRelay) remember() {
	if os.MkdirAll(filepath.Dir(r.memory), 0o700) == nil {
		_ = host.AtomicWrite(r.memory, string(mcpJSON(r.known))) // without it the next start only waits longer
	}
}
