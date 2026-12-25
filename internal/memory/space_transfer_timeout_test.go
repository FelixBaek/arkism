//go:build linux || windows

package memory

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A bundle upload may outlast both the ordinary request limit and the server's own
// deadlines; an ordinary request may not.
func TestSpaceTransferOutlastsTheRequestLimit(t *testing.T) {
	f, _ := spaceHistoryFixture(t)
	bundle := exportBundle(t, f, scopeA, SpaceExportInput{})
	const limit = 300 * time.Millisecond
	server := httptest.NewUnstartedServer(handler(f.svc, limit))
	server.Config.ReadTimeout, server.Config.WriteTimeout = 2*limit, 2*limit
	server.Start()
	defer server.Close()

	send := func(contentType string) (int, error) {
		body, feed := io.Pipe()
		go func() {
			half := len(bundle) / 2
			_, _ = io.WriteString(feed, bundle[:half])
			time.Sleep(4 * limit)
			_, _ = io.WriteString(feed, bundle[half:])
			_ = feed.Close()
		}()
		req, err := http.NewRequest("POST", server.URL+"/v1/spaces/ws-a/proj-b/import?import_as=candidate", body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+f.human)
		req.Header.Set("Content-Type", contentType)
		resp, err := server.Client().Do(req)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		return resp.StatusCode, nil
	}
	if status, err := send("application/x-ndjson"); err != nil || status != http.StatusAccepted {
		t.Fatalf("slow bundle = %d %v", status, err)
	}
	if status, err := send("application/json"); err == nil && status < 400 {
		t.Fatalf("a slow ordinary request was accepted: %d", status)
	}
}

func TestLongSpaceTransferNamesOnlyBundleTraffic(t *testing.T) {
	const imports = "POST /v1/spaces/{workspace}/{project}/import"
	for _, c := range []struct {
		pattern, contentType string
		want                 bool
	}{
		{imports, "application/x-ndjson; charset=utf-8", true},
		{imports, "application/json", false},
		{"GET /v1/spaces/exports/{job}/download", "", true},
		{"POST /v1/spaces/{workspace}/{project}/rename", "application/json", true},
		{"POST /v1/spaces/{workspace}/{project}/export", "application/json", false},
		{"POST /v1/memories/search", "application/json", false},
	} {
		if _, known := httpRoutePolicies[c.pattern]; !known && c.want {
			t.Errorf("%s is not a route", c.pattern)
		}
		r := httptest.NewRequest("POST", "/", nil)
		r.Header.Set("Content-Type", c.contentType)
		if got := longSpaceTransfer(c.pattern, r); got != c.want {
			t.Errorf("%s %q = %v", c.pattern, c.contentType, got)
		}
	}
}
