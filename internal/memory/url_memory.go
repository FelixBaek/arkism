package memory

// A web page can be imported like an uploaded file: the server fetches it
// through the outbound guard (public addresses only, checked after DNS and on
// every redirect), keeps the page's main text, and proposes candidates from
// it under a source that records the URL. Importing the same URL again
// re-fetches it and updates that document.

import (
	"context"
	"errors"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/FelixBaek/arkism/internal/httpguard"
)

const (
	urlFetchTimeout   = 20 * time.Second
	urlFetchRedirects = 5
	urlMaxLength      = 2048
	urlMainTextMin    = 200
)

// errURLFetch: the page could not be fetched (refused address, network error, or a non-200 answer).
var errURLFetch = errors.New("url fetch failed")

// URLMemoriesInput imports one web page (POST /v1/files/memories/url).
type URLMemoriesInput struct {
	Scope     Scope      `json:"scope"`
	URL       string     `json:"url"`
	DryRun    bool       `json:"dry_run"`
	Context   string     `json:"context,omitempty"`
	Timestamp *time.Time `json:"timestamp,omitempty"`
	Tags      []string   `json:"tags,omitempty"`
	Strategy  string     `json:"strategy,omitempty"`
}

// htmlPageSkipped adds page furniture to the elements a page import leaves out.
var htmlPageSkipped = func() map[string]bool {
	m := map[string]bool{"nav": true, "header": true, "footer": true, "aside": true, "form": true, "button": true, "dialog": true}
	for k := range htmlSkipped {
		m[k] = true
	}
	return m
}()

// ExtractURLMemories fetches a page and proposes candidates from its main text.
func (s *Service) ExtractURLMemories(ctx context.Context, token string, in URLMemoriesInput) (FileMemoriesResult, error) {
	if err := checkFields(scopeRule(in.Scope)); err != nil {
		return FileMemoriesResult{}, err
	}
	target, err := importURL(in.URL)
	if err != nil {
		return FileMemoriesResult{}, err
	}
	opts := ExtractOptions{Context: in.Context, Timestamp: in.Timestamp, Tags: in.Tags, Strategy: in.Strategy}
	if !validExtractOptions(opts, time.Now()) {
		return FileMemoriesResult{}, ErrInvalid
	}
	d, settings, err := s.extractActor(ctx, token, "write:memory_candidates", in.Scope, roleHuman, roleAgent)
	if err != nil {
		return FileMemoriesResult{}, err
	}
	plan, err := s.extractPlan(settings, opts, nil)
	if err != nil {
		return FileMemoriesResult{}, err
	}
	title, text, err := s.fetchPage(ctx, target)
	if err != nil {
		return FileMemoriesResult{}, err
	}
	shown, label := connectorShownURL(target.String()), connectorTitle(connectorItem{Title: cmpOr(title, target.Host)})
	page := "# " + label + "\n\nSource: " + cmpOr(shown, target.Host) + "\n\n" + strings.TrimSpace(text)
	if err = s.defendItem(ctx, in.Scope, "write:memory_candidates", &plan.Options, &page); err != nil {
		return FileMemoriesResult{}, err
	}
	chunks, redacted, err := extractFileChunks([]string{page}, false, plan.Settings)
	if err != nil {
		return FileMemoriesResult{}, err
	}
	out := FileMemoriesResult{Skipped: extractRedactionNote(redacted)}
	if in.DryRun {
		out.Status = JobStatusDone
		return out, s.previewChunks(ctx, token, d, in.Scope, &plan, chunks, &out)
	}
	plan.Label, plan.sourceRef = label, "url:"+cmpOr(shown, target.Host)
	return s.extractStored(ctx, token, d, in.Scope, plan, "url:"+target.String(), "", chunks, out, fileExtractSyncChunks, false)
}

// importURL is an absolute http(s) URL without credentials or a secret; the fragment is dropped.
func importURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	switch {
	case len(raw) > urlMaxLength:
		return nil, invalidf("url: %d bytes, at most %d", len(raw), urlMaxLength)
	case err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http":
		return nil, invalidf("url: must be a full http or https address")
	case u.User != nil:
		return nil, invalidf("url: must not carry a user name or password")
	case containsSecret(raw):
		return nil, reasonError{ErrSecretDetected, "url: it carries a key or token; send the address without it"}
	}
	u.Fragment, u.RawFragment = "", ""
	return u, nil
}

func (s *Service) urlClient() *http.Client {
	guarded := httpguard.OutboundClient(s.URLAllowPrivate, urlFetchTimeout, func(error) error { return errURLFetch })
	guarded.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= urlFetchRedirects || (r.URL.Scheme != "https" && r.URL.Scheme != "http") || r.URL.User != nil {
			return errURLFetch
		}
		return nil
	}
	return guarded
}

// fetchPage reads the page and returns its title and main text.
func (s *Service) fetchPage(ctx context.Context, u *url.URL) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", "", ErrInvalid
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,text/markdown;q=0.9,application/pdf;q=0.8")
	req.Header.Set("User-Agent", "Arkism-URL-Import/1")
	res, err := s.urlClient().Do(req)
	if err != nil {
		return "", "", errURLFetch // the reason (refused address, DNS, timeout) is not shown
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return "", "", errURLFetch
	}
	limit := s.Files.maxBytes()
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return "", "", errURLFetch
	}
	if int64(len(raw)) > limit {
		return "", "", errBlobTooLarge
	}
	return pageText(res.Header.Get("Content-Type"), raw)
}

// pageText reads a fetched body by its type: HTML by its main content, plain text and Markdown as is, PDF with the built-in reader.
// Text is read in the charset the answer or the page declares.
func pageText(contentType string, raw []byte) (string, string, error) {
	kind, params, _ := mime.ParseMediaType(contentType)
	switch kind {
	case "text/html", "application/xhtml+xml":
		src, err := decodeText(raw, params["charset"])
		return htmlTitle(src), htmlMainText(src), err
	case "text/plain", "text/markdown":
		text, err := decodeText(raw, params["charset"])
		return "", text, err
	case "application/pdf":
		pages, _, err := builtinPages(".pdf", raw)
		return "", strings.Join(pages, "\n\n"), err
	}
	return "", "", errUnsupportedFormat
}

// htmlTitle is the page's <title>, as text.
func htmlTitle(src string) string {
	lower := asciiLower(src)
	start := strings.Index(lower, "<title")
	if start < 0 {
		return ""
	}
	open := strings.IndexByte(lower[start:], '>')
	end := strings.Index(lower[start:], "</title")
	if open < 0 || end < open {
		return ""
	}
	title := strings.Join(strings.Fields(html.UnescapeString(src[start+open+1:start+end])), " ")
	if utf8.RuneCountInString(title) > 200 {
		title = string([]rune(title)[:200])
	}
	return title
}

// htmlMainText is the text of the page's <article> or <main> (when it holds
// enough text), else of the whole page, without navigation, headers, footers,
// sidebars and forms.
func htmlMainText(src string) string {
	whole := htmlTextSkipping(src, htmlPageSkipped)
	lower := asciiLower(src)
	for _, tag := range []string{"article", "main"} {
		start, end := strings.Index(lower, "<"+tag), strings.LastIndex(lower, "</"+tag)
		if start < 0 || end <= start {
			continue
		}
		if text := htmlTextSkipping(src[start:end], htmlPageSkipped); utf8.RuneCountInString(text) >= urlMainTextMin {
			return text
		}
	}
	return whole
}

// asciiLower lowers ASCII letters only, so byte offsets match the source.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
