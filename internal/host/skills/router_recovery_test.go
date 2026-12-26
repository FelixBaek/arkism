package skills

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type recoveryOutput chan string

func (out recoveryOutput) Write(data []byte) (int, error) {
	out <- string(data)
	return len(data), nil
}

func TestColdRouterNotifiesConnectedClient(t *testing.T) {
	stubSpaceTools(t, nil, errors.New("storage starting"))
	t.Setenv("ARKISM_MCP_TOOLS_ON_ERROR", "")
	lines := make(chan routerLine)
	out := make(recoveryOutput, 8)
	done := make(chan struct{})
	go func() { defer close(done); serveRouter(lines, out, 5*time.Millisecond) }()
	defer func() { close(lines); <-done }()
	next := func() string {
		t.Helper()
		select {
		case msg := <-out:
			return msg
		case <-time.After(3 * time.Second):
			t.Fatal("no session response")
			return ""
		}
	}
	request := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	lines <- routerLine{text: request}
	if msg := next(); !strings.Contains(msg, `"tools":[]`) {
		t.Fatalf("initial response = %s", msg)
	}
	spaceTools.mu.Lock()
	spaceToolsFetch = func() (spaceToolLists, error) { return spaceToolLists{Space: []string{"router_status"}}, nil }
	spaceTools.at = time.Time{}
	spaceTools.mu.Unlock()
	if msg := next(); strings.TrimSpace(msg) != `{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` {
		t.Fatalf("notification = %s", msg)
	}
	lines <- routerLine{text: request}
	var reply struct {
		Result struct{ Tools []struct{ Name string } }
	}
	if err := json.Unmarshal([]byte(next()), &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Result.Tools) != 1 || reply.Result.Tools[0].Name != "router_status" {
		t.Fatalf("tools = %v", reply.Result.Tools)
	}
}

// A client that listed the tools hears once when a later call finds the space's list changed.
func TestRouterTellsAConnectedClientItsToolsChanged(t *testing.T) {
	swapRouter(t)
	fakeRequest(t, `{"status":"ready"}`)
	stubSpaceTools(t, []string{"router_status", "recall"}, nil)
	const notice = `"method":"notifications/tools/list_changed"`
	run := func(lines ...string) string {
		in := make(chan routerLine, len(lines))
		for _, line := range lines {
			in <- routerLine{text: line}
		}
		close(in)
		var out strings.Builder
		serveRouter(in, &out, time.Minute)
		return out.String()
	}
	list, status := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"router_status"}}`
	if out := run(list, status, status); strings.Contains(out, notice) {
		t.Fatal("nothing changed", out)
	}
	reads := 0
	spaceToolsFetch = func() (spaceToolLists, error) {
		if reads++; reads == 1 {
			return spaceToolLists{Space: []string{"router_status", "recall"}}, nil
		}
		return spaceToolLists{Space: []string{"router_status", "remember"}}, nil
	}
	resetSpaceTools()
	t.Cleanup(resetSpaceTools)
	in, out := make(chan routerLine), make(recoveryOutput, 8)
	done := make(chan struct{})
	go func() { defer close(done); serveRouter(in, out, time.Minute) }()
	in <- routerLine{text: list}
	<-out
	spaceTools.mu.Lock()
	spaceTools.at = time.Now().Add(-2 * spaceToolsTTL)
	spaceTools.mu.Unlock()
	in <- routerLine{text: status}
	// The answer goes out before the lists are read again: a busy server must not hold it up.
	if msg, then := <-out, <-out; !strings.Contains(msg, `"id":2`) || strings.Contains(msg, notice) || strings.Count(then, notice) != 1 {
		t.Fatalf("want the answer, then one notice: %s %s", msg, then)
	}
	in <- routerLine{text: status}
	if msg := <-out; strings.Contains(msg, notice) {
		t.Fatal("told twice", msg)
	}
	close(in)
	<-done
	// The HTTP endpoint opens no stream, so it does not promise the notice.
	var remote strings.Builder
	handleRouterMessage(&remote, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, nil)
	if !strings.Contains(remote.String(), `"listChanged":false`) {
		t.Fatal(remote.String())
	}
}
