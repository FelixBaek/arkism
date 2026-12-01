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
	lines := make(chan string)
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
	lines <- request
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
	lines <- request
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
