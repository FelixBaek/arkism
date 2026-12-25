package memory

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const testArticle = `<!doctype html><html><head><title>Falcon &amp; release notes</title><style>p{}</style></head><body>
<header><nav><a href="/">Home</a> <a href="/blog">Blog</a></nav></header>
<aside>Subscribe to our newsletter for weekly updates!</aside>
<article><h1>Falcon 3 release</h1><p>Falcon 3 moves the export job to a nightly queue so large spaces no longer time out during the day.</p>
<p>The queue keeps at most four jobs per workspace and retries a failed export twice before it reports the error to the owner.</p>
<script>track()</script></article>
<footer>Copyright 2026</footer></body></html>`

func urlFixture(t *testing.T) (*fixture, *httptest.Server, *atomic.Int32) {
	t.Helper()
	f := newFixture(t)
	f.svc.URLAllowPrivate = true
	if _, err := f.svc.PutSpaceConfig(testCtx, f.human, scopeA, SpaceConfigInput{ExtractionMode: ptr(spaceExtractChunks)}, false); err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	body := testArticle
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/post":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(body))
			body = strings.Replace(body, "four jobs", "eight jobs", 1) // the next fetch sees an edit
		case "/notes.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("The staging key is AKIAIOSFODNN7EXAMPLE and the build runs nightly at two."))
		case "/hop":
			http.Redirect(w, r, "/hop", http.StatusFound)
		case "/bin":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte{0, 1, 2})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv, &hits
}

func TestURLImportKeepsMainTextAndRefetches(t *testing.T) {
	f, srv, _ := urlFixture(t)
	in := URLMemoriesInput{Scope: scopeA, URL: srv.URL + "/post?ref=feed#top"}
	out, err := f.svc.ExtractURLMemories(testCtx, f.human, in)
	if err != nil || len(out.SourceIDs) == 0 {
		t.Fatalf("import %+v %v", out, err)
	}
	src, err := f.repo.Get(testCtx, "sources", scopeA, out.SourceIDs[0])
	if err != nil || src.SourceRef != "url:"+srv.URL+"/post" {
		t.Fatalf("source ref %q %v", src.SourceRef, err)
	}
	text := src.Text
	for _, gone := range []string{"Subscribe", "Copyright", "Home", "track()"} {
		if strings.Contains(text, gone) {
			t.Fatalf("page furniture %q kept: %s", gone, text)
		}
	}
	if !strings.Contains(text, "# Falcon & release notes") || !strings.Contains(text, "four jobs per workspace") {
		t.Fatalf("main text missing: %s", text)
	}
	// Importing the same URL again re-fetches it and updates the same document.
	again, err := f.svc.ExtractURLMemories(testCtx, f.human, in)
	if err != nil || connectorCandidate(f, "eight jobs per workspace").ID == "" {
		t.Fatalf("refetch %+v %v", again, err)
	}
}

func TestURLImportGuardsAndSecrets(t *testing.T) {
	f, srv, hits := urlFixture(t)
	for bad, want := range map[string]error{
		"ftp://example.com/x": invalidf("url: must be a full http or https address"), "/relative": invalidf("url: must be a full http or https address"),
		"https://user:pw@example.com/":                              invalidf("url: must not carry a user name or password"),
		"https://example.com/?token=ghp_" + strings.Repeat("a", 36): reasonError{ErrSecretDetected, "url: it carries a key or token; send the address without it"},
	} {
		if _, err := f.svc.ExtractURLMemories(testCtx, f.human, URLMemoriesInput{Scope: scopeA, URL: bad}); err != want {
			t.Fatalf("%s: %v", bad, err)
		}
	}
	for path, want := range map[string]error{"/hop": errURLFetch, "/missing": errURLFetch, "/bin": errUnsupportedFormat} {
		if _, err := f.svc.ExtractURLMemories(testCtx, f.human, URLMemoriesInput{Scope: scopeA, URL: srv.URL + path}); !errors.Is(err, want) {
			t.Fatalf("%s: %v", path, err)
		}
	}
	// Without the development opt-in, a loopback address is refused before any request.
	f.svc.URLAllowPrivate = false
	before := hits.Load()
	if _, err := f.svc.ExtractURLMemories(testCtx, f.human, URLMemoriesInput{Scope: scopeA, URL: srv.URL + "/post"}); !errors.Is(err, errURLFetch) || hits.Load() != before {
		t.Fatalf("loopback fetched: %v", err)
	}
	if code, status := errorResponse(errURLFetch); code != "url_fetch_failed" || status != 502 {
		t.Fatalf("error %s %d", code, status)
	}
	f.svc.URLAllowPrivate = true
	out, err := f.svc.ExtractURLMemories(testCtx, f.human, URLMemoriesInput{Scope: scopeA, URL: srv.URL + "/notes.txt"})
	if err != nil || len(out.Skipped) == 0 || out.Skipped[len(out.Skipped)-1].Reason != "privacy_redacted:1" {
		t.Fatalf("secret %+v %v", out, err)
	}
	if connectorCandidate(f, "AKIAIOSFODNN7EXAMPLE").ID != "" {
		t.Fatal("a secret reached a candidate")
	}
	// A dry run fetches but stores nothing.
	n := len(f.repo.rows("sources"))
	if _, err = f.svc.ExtractURLMemories(testCtx, f.human, URLMemoriesInput{Scope: scopeA, URL: srv.URL + "/post", DryRun: true}); err != nil || len(f.repo.rows("sources")) != n {
		t.Fatalf("dry run stored: %v", err)
	}
}

func TestImageCaptionWithoutVision(t *testing.T) {
	f, _, _ := urlFixture(t)
	png := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n fake image bytes"))
	in := FileMemoriesInput{Scope: scopeA, Filename: "whiteboard.png", ContentBase64: png, Caption: "Whiteboard: the export queue keeps four jobs per workspace."}
	out, err := f.svc.ExtractFileMemories(testCtx, f.human, in)
	if err != nil || len(out.Skipped) == 0 || out.Skipped[0].Reason != "image_not_read" || connectorCandidate(f, "export queue keeps four jobs").ID == "" {
		t.Fatalf("caption only %+v %v", out, err)
	}
	// Without a caption and without the image model, an image is still refused.
	in.Caption = ""
	if _, err = f.svc.ExtractFileMemories(testCtx, f.human, in); !errors.Is(err, errUnsupportedFormat) {
		t.Fatalf("no caption %v", err)
	}
	// A caption is for images only.
	if _, err = f.svc.ExtractFileMemories(testCtx, f.human, FileMemoriesInput{Scope: scopeA, Filename: "a.txt", ContentBase64: base64.StdEncoding.EncodeToString([]byte("text")), Caption: "x"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("caption on text %v", err)
	}
	in.Caption = "Key AKIAIOSFODNN7EXAMPLE on the board."
	in.Filename = "board2.png"
	out, err = f.svc.ExtractFileMemories(testCtx, f.human, in)
	if err != nil || connectorCandidate(f, "AKIAIOSFODNN7EXAMPLE").ID != "" {
		t.Fatalf("caption secret %+v %v", out, err)
	}
}

// urlHTTPContractResponses imports a page through real HTTP routing for the OpenAPI response validator.
func urlHTTPContractResponses(t *testing.T) []apiContractCase {
	t.Helper()
	f, srv, _ := urlFixture(t)
	c := &contractHTTP{t: t, f: f, scope: scopeA, seen: map[string]bool{}}
	c.call("POST /v1/files/memories/url", "", URLMemoriesInput{Scope: scopeA, URL: srv.URL + "/post"}, nil)
	return c.cases
}
