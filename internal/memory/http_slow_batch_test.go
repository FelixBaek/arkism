//go:build linux || windows

package memory

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A batch whose first file is stored waits for a slot. When it gets none, the answer still tells of that file, and
// what was not read is named with the reason; a batch cut off at its first file is turned away as a whole.
func TestSlowBatchKeepsWhatItStored(t *testing.T) {
	const second = `name="file"; filename="b.txt"`
	files := map[string]string{"a.md": "첫 파일 본문", "b.txt": strings.Repeat("둘째 ", 150<<10)}
	meta := `{"scope":` + string(mustJSON(t, scopeA)) + `}`
	send := func(t *testing.T, order []string, free time.Duration) (*httptest.ResponseRecorder, *fakeWikiLLM) {
		t.Helper()
		f, llm := mediaFixture(t, extractAnswer(), extractAnswer())
		m := newAuthorizationMux(f.svc)
		registerFilesCoreHTTP(m, f.svc, nil)
		m.readLimit = 20 * time.Millisecond
		release := fillSlots(t, m.slow)
		if free > 0 {
			time.AfterFunc(free, release)
		} else {
			fillSlots(t, m.paused)
		}
		r := batchRequest(t, meta, files, order, f.human)
		raw, _ := io.ReadAll(r.Body)
		cut := bytes.Index(raw, []byte(second)) + 900<<10 // in the middle of b.txt
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw[:cut]), &slowPart{bytes.NewReader(raw[cut:]), 50 * time.Millisecond}))
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		return w, llm
	}
	for name, free := range map[string]time.Duration{"waits": 300 * time.Millisecond, "gets no slot": 0} {
		t.Run(name, func(t *testing.T) {
			w, _ := send(t, []string{"a.md", "b.txt"}, free)
			var out FileBatchOutput
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Files) < 2 || out.Files[0].Result == nil {
				t.Fatalf("%d %.300s", w.Code, w.Body)
			}
			got := out.Files[1]
			if free > 0 && got.Error == "too_many_large_requests" || free == 0 && (got.Error != "too_many_large_requests" || got.Filename != "b.txt" || got.Detail == "" || w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len())) {
				t.Fatalf("%+v", got)
			}
		})
	}
	w, llm := send(t, []string{"b.txt"}, 0)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || len(llm.prompts) != 0 {
		t.Fatalf("%d %.300s, model calls %d", w.Code, w.Body, len(llm.prompts))
	}
}
