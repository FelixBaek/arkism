package skills

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// remember and router_status say how many memories wait for a person in all, only when the server tells this token,
// and never wait long or fail for it.
func TestRememberSaysHowManyWaitForReview(t *testing.T) {
	status, stats := "candidate", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"pending_candidates":200}`)) }
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/stats":
			if asked++; r.URL.Query().Get("project_id") != "proj-a" {
				t.Error(r.URL)
			}
			stats(w, r)
		case "/v1/capture":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{map[string]any{"status": status, "memory_id": "m-1"}}})
		default:
			_, _ = w.Write([]byte(`{"status":"ready"}`))
		}
	}))
	defer srv.Close()
	offlineRouter(t, srv.URL)
	wait := reviewCountWait
	reviewCountWait = 200 * time.Millisecond
	t.Cleanup(func() { reviewCountWait = wait })
	call := func(tool string, args map[string]any) (map[string]any, string) {
		t.Helper()
		out, err := callTool(tool, args)
		if err != nil {
			t.Fatal(err)
		}
		got := structuredMap(t, out)
		return got, str(got["note"])
	}
	text := map[string]any{"text": "Release notes are written in Korean"}
	if got, note := call("remember", text); canon(t, got["waiting_for_review"]) != "200" || !strings.HasSuffix(note, "모두 200건입니다.") || !strings.HasPrefix(note, "검토를 기다리는 후보로") {
		t.Fatal(got)
	}
	if got, _ := call("router_status", nil); got["ready"] != true || canon(t, got["waiting_for_review"]) != "200" {
		t.Fatal(got)
	}
	// Saved at once: nobody has to review it, so nothing is counted.
	status, asked = "accepted", 0
	if got, note := call("remember", text); asked != 0 || got["waiting_for_review"] != nil || strings.Contains(note, "모두") {
		t.Fatal(asked, got)
	}
	status = "candidate"
	for name, answer := range map[string]http.HandlerFunc{
		"not for this token": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) },
		"too slow": func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		},
	} {
		stats = answer
		begin := time.Now()
		got, note := call("remember", text)
		if _, has := got["waiting_for_review"]; has || strings.Contains(note, "모두") || note == "" || time.Since(begin) > 3*time.Second {
			t.Errorf("%s: %v after %s", name, got, time.Since(begin))
		}
		if got, _ := call("router_status", nil); got["ready"] != true || got["waiting_for_review"] != nil {
			t.Errorf("%s: %v", name, got)
		}
	}
}
