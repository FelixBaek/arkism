package memory

// One connector sync: read the provider's changes since the stored cursor,
// store every changed item as an extraction document (the privacy filter, the
// space's defense rules and the secret gate run on each item as for any
// upload), delete the documents of items the provider lost, then save the new
// cursor. A dry run reads the same changes and reports what a run would do,
// storing nothing and keeping the cursor.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// connectorPagesMax and connectorRunItems bound one run; the cursor resumes the rest next run.
	connectorPagesMax   = 20
	connectorRunItems   = 200
	connectorCallsMax   = 600
	connectorBodyMax    = 10 << 20
	connectorItemText   = fileExtractMaxText
	connectorPreviewMax = 50
	connectorSkipsMax   = 20
	connectorDueMax     = 100
	// connectorSourceDeleted: a person deleted this text here, so a sync does not store it again.
	connectorSourceDeleted = "source_deleted"
)

var (
	errConnectorAuth      = errors.New("connector_auth")
	errConnectorRateLimit = errors.New("connector_rate_limited")
	errConnectorProvider  = errors.New("connector_provider_error")
	errConnectorBusy      = errors.New("connector_call_budget")
)

// connectorRateLimit is a provider's 429 (or rate-limit 403): the run stops and resumes after Wait.
type connectorRateLimit struct{ Wait time.Duration }

func (e *connectorRateLimit) Error() string { return errConnectorRateLimit.Error() }
func (e *connectorRateLimit) Unwrap() error { return errConnectorRateLimit }

// connectorItem is one changed provider item, already read as text.
type connectorItem struct {
	ID       string
	Title    string
	URL      string
	Text     string
	Modified time.Time
}

// connectorPage is one page of changes. More says another page waits under Cursor.
type connectorPage struct {
	Items   []connectorItem
	Removed []string
	Cursor  string
	More    bool
}

// connectorCall makes a provider's API calls: bearer token, rate gap, call budget, bounded bodies.
type connectorCall struct {
	client  *http.Client
	base    string
	token   string
	headers map[string]string
	gap     time.Duration
	last    time.Time
	calls   int
}

func (s *Service) newConnectorCall(p *connectorProvider, access string) *connectorCall {
	return &connectorCall{client: s.connectorClient(), base: s.connectorURL(p.name+":api", p.api), token: access, headers: p.headers, gap: p.gap}
}

// wait keeps the provider's rate: at least gap between two calls.
func (c *connectorCall) wait(ctx context.Context) error {
	if c.calls >= connectorCallsMax {
		return errConnectorBusy
	}
	c.calls++
	if d := c.gap - time.Since(c.last); c.gap > 0 && !c.last.IsZero() && d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ErrUnavailable
		case <-t.C:
		}
	}
	c.last = time.Now()
	return nil
}

// do sends one request and returns the body of a 2xx answer.
func (c *connectorCall) do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	if err := c.wait(ctx); err != nil {
		return nil, err
	}
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, ErrInvalid
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, ErrInvalid
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	res, err := c.client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, connectorBodyMax+1))
	if err != nil {
		return nil, ErrUnavailable
	}
	return raw, connectorStatus(res, raw)
}

// connectorStatus maps a provider answer to an error: 401 needs a new grant, 429 and a
// rate-limit 403 wait, other failures stop the run.
func connectorStatus(res *http.Response, raw []byte) error {
	switch {
	case len(raw) > connectorBodyMax:
		return errBlobTooLarge
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return nil
	case res.StatusCode == http.StatusUnauthorized:
		return errConnectorAuth
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode == 529 ||
		res.StatusCode == http.StatusForbidden && bytes.Contains(bytes.ToLower(raw), []byte("ratelimitexceeded")):
		return &connectorRateLimit{Wait: connectorRetryAfter(res.Header)}
	case res.StatusCode == http.StatusNotFound:
		return ErrNotFound
	}
	return errConnectorProvider
}

func (c *connectorCall) getJSON(ctx context.Context, path string, query url.Values, out any) error {
	raw, err := c.do(ctx, http.MethodGet, path, query, nil)
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, out) != nil {
		return errConnectorProvider
	}
	return nil
}

func (c *connectorCall) postJSON(ctx context.Context, path string, body, out any) error {
	raw, err := c.do(ctx, http.MethodPost, path, nil, body)
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, out) != nil {
		return errConnectorProvider
	}
	return nil
}

// ConnectorSyncInput runs a connector now; DryRun stores nothing.
type ConnectorSyncInput struct {
	Scope  Scope `json:"scope"`
	DryRun bool  `json:"dry_run,omitempty"`
}

// ConnectorPreview is one item a dry run would import, update or remove.
type ConnectorPreview struct {
	Action string `json:"action"`
	Title  string `json:"title,omitempty"`
	URL    string `json:"url,omitempty"`
	Bytes  int    `json:"bytes,omitempty"`
}

// ConnectorSyncResult is what one run did (or a dry run would do).
type ConnectorSyncResult struct {
	Provider string             `json:"provider"`
	DryRun   bool               `json:"dry_run"`
	Stats    ConnectorStats     `json:"stats"`
	More     bool               `json:"more"`
	Skipped  []ExtractSkip      `json:"skipped"`
	Preview  []ConnectorPreview `json:"preview,omitempty"`
	State    string             `json:"state"`
	Error    string             `json:"error,omitempty"`
}

// SyncConnector runs the space's connector now, as its owner.
func (s *Service) SyncConnector(ctx context.Context, token, provider string, in ConnectorSyncInput) (ConnectorSyncResult, error) {
	d, p, err := s.connectorOwner(ctx, token, in.Scope, provider)
	if err != nil {
		return ConnectorSyncResult{}, err
	}
	return s.runConnector(ctx, token, d, in.Scope, p, in.DryRun)
}

// connectorRun is one run's working state.
type connectorRun struct {
	p        *connectorProvider
	scope    Scope
	rec      Record
	c        Connector
	grant    connectorGrant
	resealed bool
	// retry: an item failed for a reason that may pass (the model, a budget), so the cursor stays.
	retry bool
	out   ConnectorSyncResult
}

// skip counts an item the run left out and keeps its name and reason for the card.
func (run *connectorRun) skip(title, reason string) {
	run.out.Stats.Skipped++
	run.out.Skipped = append(run.out.Skipped, ExtractSkip{Locator: title, Reason: reason})
	if len(run.c.Skipped) < connectorSkipsMax {
		run.c.Skipped = append(run.c.Skipped, ExtractSkip{Locator: title, Reason: reason})
	}
}

// runConnector reads, applies and saves one run. A failure is recorded on the
// connector (state and last error) and also returned.
func (s *Service) runConnector(ctx context.Context, token string, d Decision, scope Scope, p *connectorProvider, dryRun bool) (ConnectorSyncResult, error) {
	run, err := s.startConnectorRun(ctx, scope, p, dryRun)
	if err != nil {
		return ConnectorSyncResult{}, err
	}
	pages, readErr := s.readConnectorPages(ctx, run)
	if dryRun {
		previewConnector(run, pages)
		if readErr != nil {
			run.out.Error, _ = errorResponse(readErr)
		}
		return run.out, readErr
	}
	for _, page := range pages {
		s.applyConnectorPage(ctx, token, d, run, page)
	}
	s.retryPendingDeletes(ctx, token, run)
	return run.out, s.finishConnectorRun(ctx, run, d.PrincipalID, pages, readErr)
}

func (s *Service) startConnectorRun(ctx context.Context, scope Scope, p *connectorProvider, dryRun bool) (*connectorRun, error) {
	if !s.connectorReady(p) {
		return nil, errConnectorNotConfigured
	}
	rec, err := connectorDoc(ctx, s.Repo, scope, p.name)
	if errors.Is(err, ErrNotFound) || err == nil && (rec.Connector == nil || rec.Connector.SealedToken == "") {
		return nil, errConnectorNotConnected
	}
	if err != nil {
		return nil, err
	}
	grant, err := s.openGrant(scope, p.name, rec.Connector.SealedToken)
	if err != nil {
		return nil, err
	}
	run := &connectorRun{p: p, scope: scope, rec: rec, c: *rec.Connector, grant: grant,
		out: ConnectorSyncResult{Provider: p.name, DryRun: dryRun, Skipped: []ExtractSkip{}}}
	run.c.Skipped = nil
	if run.c.Items == nil {
		run.c.Items = map[string]ConnectorItem{}
	}
	return run, nil
}

// readConnectorPages reads changes page by page from the stored cursor. An
// expired grant is refreshed once and the page read again.
func (s *Service) readConnectorPages(ctx context.Context, run *connectorRun) ([]connectorPage, error) {
	grant, changed, err := s.freshGrant(ctx, run.p, run.grant, false)
	if err != nil {
		return nil, err
	}
	run.grant, run.resealed = grant, changed
	call := s.newConnectorCall(run.p, grant.Access)
	pages, cursor, items := []connectorPage{}, run.c.Cursor, 0
	for len(pages) < connectorPagesMax && items < connectorRunItems {
		page, err := run.p.list(ctx, call, run.c.Config, cursor)
		if errors.Is(err, errConnectorAuth) && !run.resealed {
			if grant, _, err = s.freshGrant(ctx, run.p, run.grant, true); err != nil {
				return pages, err
			}
			run.grant, run.resealed, call.token = grant, true, grant.Access
			continue
		}
		if err != nil {
			return pages, err
		}
		pages, cursor, items = append(pages, page), page.Cursor, items+len(page.Items)
		if !page.More {
			return pages, nil
		}
	}
	run.out.More = true
	return pages, nil
}

func previewConnector(run *connectorRun, pages []connectorPage) {
	for _, page := range pages {
		for _, it := range page.Items {
			action := "import"
			if old, ok := run.c.Items[it.ID]; ok {
				action = "update"
				if old.Hash == connectorHash(it) {
					action = "unchanged"
				}
			}
			countConnector(&run.out.Stats, action)
			if len(run.out.Preview) < connectorPreviewMax {
				run.out.Preview = append(run.out.Preview, ConnectorPreview{Action: action, Title: connectorTitle(it), URL: connectorShownURL(it.URL), Bytes: len(it.Text)})
			}
		}
		for _, id := range page.Removed {
			if _, ok := run.c.Items[id]; ok {
				run.out.Stats.Removed++
				run.out.Preview = append(run.out.Preview, ConnectorPreview{Action: "remove"})
			}
		}
	}
	run.out.State = run.c.State
}

func countConnector(st *ConnectorStats, action string) {
	switch action {
	case "import":
		st.Imported++
	case "update":
		st.Updated++
	case "unchanged":
		st.Unchanged++
	}
}

func connectorHash(it connectorItem) string {
	return ContentHash(it.Title + "\x00" + it.URL + "\x00" + it.Text)
}

// connectorTitle is the item's title, or a neutral label when it is empty or holds a secret.
func connectorTitle(it connectorItem) string {
	t := strings.TrimSpace(runeCutString(strings.Join(strings.Fields(it.Title), " "), 200))
	if t == "" || containsSecret(t) {
		return "untitled"
	}
	return t
}

// connectorShownURL is the item's link without its query, and nothing when it holds a secret.
func connectorShownURL(raw string) string {
	u, err := url.Parse(raw)
	if raw == "" || err != nil || u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	u.RawQuery, u.Fragment, u.User = "", "", nil
	if containsSecret(u.String()) {
		return ""
	}
	return u.String()
}

// connectorText is the stored text: a title line, the link, then the body.
func connectorText(it connectorItem) string {
	var b strings.Builder
	b.WriteString("# " + connectorTitle(it) + "\n\n")
	if link := connectorShownURL(it.URL); link != "" {
		b.WriteString("Source: " + link + "\n\n")
	}
	b.WriteString(strings.TrimSpace(it.Text))
	return runeCutString(b.String(), connectorItemText)
}

// applyConnectorPage stores the page's changed items and deletes its removed ones.
func (s *Service) applyConnectorPage(ctx context.Context, token string, d Decision, run *connectorRun, page connectorPage) {
	for _, it := range page.Items {
		s.applyConnectorItem(ctx, token, d, run, it)
	}
	for _, id := range page.Removed {
		if _, ok := run.c.Items[id]; ok {
			s.removeConnectorItem(ctx, token, run, id)
		}
	}
}

func (s *Service) applyConnectorItem(ctx context.Context, token string, d Decision, run *connectorRun, it connectorItem) {
	hash := connectorHash(it)
	run.c.Pending = removeString(run.c.Pending, it.ID) // it is back: nothing to delete any more
	old, known := run.c.Items[it.ID]
	if known && old.Hash == hash {
		run.out.Stats.Unchanged++
		return
	}
	if !known && len(run.c.Items) >= connectorItemsMax {
		run.skip(connectorTitle(it), "connector_item_limit")
		return
	}
	res, err := s.connectorIngest(ctx, token, d, run, it)
	if err != nil {
		run.retry = run.retry || errors.Is(err, ErrUnavailable) || errors.Is(err, ErrModelBudget) || errors.Is(err, ErrModelNotConfigured)
		run.skip(connectorTitle(it), connectorErrorCode(err))
		return
	}
	for _, note := range res.Skipped {
		run.out.Skipped = append(run.out.Skipped, ExtractSkip{Locator: connectorTitle(it), Reason: note.Reason})
	}
	run.c.Items[it.ID] = ConnectorItem{Document: res.DocumentID, Hash: hash, Modified: it.Modified}
	if known {
		run.out.Stats.Updated++
	} else {
		run.out.Stats.Imported++
	}
}

// connectorIngest stores one item as the owner's extraction document connector:<provider>:<item id>.
func (s *Service) connectorIngest(ctx context.Context, token string, d Decision, run *connectorRun, it connectorItem) (FileMemoriesResult, error) {
	settings, err := s.spaceSettings(ctx, run.scope)
	if err != nil {
		return FileMemoriesResult{}, err
	}
	if !settings.ExtractionEnabled {
		return FileMemoriesResult{}, ErrExtractionDisabled
	}
	opts := ExtractOptions{Metadata: map[string]string{"connector": run.p.name}}
	if !it.Modified.IsZero() && it.Modified.Before(time.Now()) {
		at := it.Modified.UTC()
		opts.Timestamp = &at
	}
	plan, err := s.extractPlan(settings, opts, nil)
	if err != nil {
		return FileMemoriesResult{}, err
	}
	text := connectorText(it)
	if err = s.defendItem(ctx, run.scope, "write:memory_candidates", &plan.Options, &text); err != nil {
		return FileMemoriesResult{}, err
	}
	chunks, redacted, err := extractFileChunks([]string{text}, false, plan.Settings)
	if err != nil {
		return FileMemoriesResult{}, err
	}
	plan.Label, plan.docOwner = connectorTitle(it), run.c.Owner
	plan.sourceRef = run.p.name + ":" + cmpOr(connectorShownURL(it.URL), "item")
	docRef := "connector:" + run.p.name + ":" + it.ID
	return s.extractStored(ctx, token, d, run.scope, plan, docRef, "", chunks, FileMemoriesResult{Skipped: extractRedactionNote(redacted)}, fileExtractSyncChunks, false)
}

// removeConnectorItem deletes a lost item's document and erases its evidence
// sources (which cascades to what was derived from them). When this principal
// may not delete (a worker run), the item waits in Pending for the owner's run.
func (s *Service) removeConnectorItem(ctx context.Context, token string, run *connectorRun, id string) {
	item := run.c.Items[id]
	if err := s.deleteConnectorDocument(ctx, token, run.scope, item.Document); err != nil {
		if !containsString(run.c.Pending, id) {
			run.c.Pending = append(run.c.Pending, id)
		}
		return
	}
	delete(run.c.Items, id)
	run.c.Pending = removeString(run.c.Pending, id)
	run.out.Stats.Removed++
}

func (s *Service) retryPendingDeletes(ctx context.Context, token string, run *connectorRun) {
	for _, id := range append([]string(nil), run.c.Pending...) {
		if _, ok := run.c.Items[id]; !ok {
			run.c.Pending = removeString(run.c.Pending, id)
			continue
		}
		s.removeConnectorItem(ctx, token, run, id)
	}
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func removeString(list []string, v string) []string {
	out := list[:0]
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// deleteConnectorDocument rejects the document's waiting candidates, deletes its evidence sources
// through the normal source deletion, which erases their text and what was derived from them, and
// then deletes the document. It goes last, so a try that failed half way finds the rest again.
// The service took the text away, not a person, so the same text may be stored again.
func (s *Service) deleteConnectorDocument(ctx context.Context, token string, scope Scope, docID string) error {
	if _, err := s.opsAuthorize(ctx, token, "delete:jobs", scope, docID, roleHuman); err != nil {
		return err // a worker run touches nothing: the owner's next run deletes all of it
	}
	doc, err := s.extractDocument(ctx, token, scope, docID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	job, err := s.stopConnectorJob(ctx, scope, doc.Target.ID)
	if errors.Is(err, ErrNotFound) {
		return nil // the upload was removed by hand
	}
	if err != nil {
		return err
	}
	jobs, err := s.documentJobs(ctx, s.Repo, scope, docID, job.ID)
	if err != nil {
		return err
	}
	if err = s.rejectDocumentCandidates(ctx, token, scope, documentCandidateIDs(jobs), &DocumentDeleteResult{}); err != nil {
		return err
	}
	for _, id := range job.FileExtract.Sources {
		if err = s.deleteConnectorSource(ctx, token, scope, id); err != nil {
			return err
		}
	}
	_, err = s.DeleteExtractDocument(ctx, token, docID, WikiScopeInput{Scope: scope})
	return err
}

// stopConnectorJob ends a document's extraction that still waits, so the document can be deleted.
func (s *Service) stopConnectorJob(ctx context.Context, scope Scope, id string) (Record, error) {
	var job Record
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		var err error
		if job, err = s.extractJob(ctx, tx, scope, id); err != nil || job.Status == JobStatusDone || job.Status == JobStatusFailed {
			return err
		}
		if !extractJobClaimable(job, time.Now()) {
			return ErrConflict // being read right now
		}
		job.Status, job.LeaseToken, job.LeaseUntil, job.UpdatedAt = JobStatusFailed, "", time.Time{}, time.Now().UTC()
		job.Revision++
		return tx.Replace(ctx, "jobs", job, job.Revision-1)
	})
	return job, err
}

func (s *Service) deleteConnectorSource(ctx context.Context, token string, scope Scope, id string) error {
	src, err := s.Repo.Get(ctx, "sources", scope, id)
	if errors.Is(err, ErrNotFound) || err == nil && (src.Status == "deleted" || src.ContentErased || src.PrivacyQuarantined) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error { return releaseSourceDigest(ctx, tx, src) }); err != nil {
		return err
	}
	if err = s.Delete(ctx, token, "sources", id, ChangeInput{Scope: scope, ExpectedRevision: src.Revision}); errors.Is(err, ErrConflict) {
		return nil
	}
	return err
}

// finishConnectorRun saves the run: the new cursor (only after every page was
// applied), the item map, the counts, the next due time and any failure.
func (s *Service) finishConnectorRun(ctx context.Context, run *connectorRun, actor string, pages []connectorPage, readErr error) error {
	now := time.Now().UTC()
	c := &run.c
	if len(pages) > 0 && !run.retry {
		c.Cursor = pages[len(pages)-1].Cursor
	}
	c.LastSyncAt, c.Stats, c.LastError = &now, run.out.Stats, ""
	c.State = connectorConnected
	next := now.Add(c.interval())
	if run.out.More {
		next = now.Add(time.Minute)
	}
	var limited *connectorRateLimit
	switch {
	case errors.As(readErr, &limited):
		next, c.LastError = now.Add(limited.Wait), errConnectorRateLimit.Error()
	case errors.Is(readErr, errConnectorAuth):
		c.State, c.LastError = connectorNeedsAuth, errConnectorAuth.Error()
	case readErr != nil:
		c.State, c.LastError = connectorError, connectorErrorCode(readErr)
	}
	if c.Enabled {
		c.NextSyncAt = &next
	}
	if run.resealed {
		sealed, err := s.sealGrant(run.scope, run.p.name, run.grant)
		if err != nil {
			return err
		}
		c.SealedToken = sealed
	}
	run.out.State = c.State
	if c.LastError != "" {
		run.out.Error = c.LastError
	}
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colConnectors, run.scope, run.rec.ID)
		if err != nil {
			return err
		}
		if cur.Revision != run.rec.Revision {
			return ErrConflict // changed (or disconnected) while this run read; the next run starts over
		}
		r := cur
		r.Connector = c
		_, err = saveConnector(ctx, tx, r, cur, true, actor, "sync")
		return err
	})
	if err != nil {
		return err
	}
	if readErr != nil && !errors.As(readErr, &limited) {
		return readErr
	}
	return nil
}

func connectorErrorCode(err error) string {
	if errors.Is(err, errSourceDeleted) {
		return connectorSourceDeleted
	}
	code, _ := errorResponse(err)
	return code
}

// DisconnectConnector forgets the grant (and asks the provider to revoke it),
// turns the schedule off and, with RemoveDocuments, deletes what it synced.
func (s *Service) DisconnectConnector(ctx context.Context, token, provider string, in ConnectorDisconnect) (ConnectorView, error) {
	d, p, err := s.connectorOwner(ctx, token, in.Scope, provider)
	if err != nil {
		return ConnectorView{}, err
	}
	prev, err := connectorDoc(ctx, s.Repo, in.Scope, provider)
	if errors.Is(err, ErrNotFound) {
		return s.connectorView(p, Record{}), nil
	}
	if err != nil || prev.Connector == nil {
		return ConnectorView{}, cmpErr(err, ErrUnavailable)
	}
	if g, err := s.openGrant(in.Scope, provider, prev.Connector.SealedToken); err == nil {
		s.revokeConnectorGrant(ctx, p, g)
	}
	c := *prev.Connector
	if in.RemoveDocuments {
		for id := range c.Items {
			if err := s.deleteConnectorDocument(ctx, token, in.Scope, c.Items[id].Document); err != nil {
				return ConnectorView{}, err
			}
		}
		c.Items, c.Pending = nil, nil
	}
	c.SealedToken, c.Cursor, c.Enabled, c.NextSyncAt, c.State, c.Account, c.LastError, c.Skipped = "", "", false, nil, connectorNotConnected, "", "", nil
	var out Record
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colConnectors, in.Scope, prev.ID)
		if err != nil {
			return err
		}
		r := cur
		r.Connector = &c
		out, err = saveConnector(ctx, tx, r, cur, true, d.PrincipalID, "disconnect")
		return err
	})
	if err != nil {
		return ConnectorView{}, err
	}
	return s.connectorView(p, out), nil
}

func cmpErr(err, def error) error {
	if err != nil {
		return err
	}
	return def
}

// connectorLister lists the connectors of every scope whose schedule is on.
type connectorLister interface {
	ScheduledConnectors(ctx context.Context, limit int) ([]Record, error)
}

// RunConnectorSyncs runs every scheduled connector that is due, as the worker
// (MEMORY_CONNECTOR_SYNC=on). A worker run stores items but leaves deletes it
// may not make for the owner's next run.
func (s *Service) RunConnectorSyncs(ctx context.Context, workerToken string) (int, error) {
	lister, ok := s.Repo.(connectorLister)
	if !s.ConnectorSchedule || !ok {
		return 0, nil
	}
	rows, err := lister.ScheduledConnectors(ctx, connectorDueMax)
	if err != nil {
		return 0, err
	}
	now, n := time.Now(), 0
	for _, r := range rows {
		c := r.Connector
		p := connectorProviders[c.Provider]
		if p == nil || !c.Enabled || c.NextSyncAt == nil || c.NextSyncAt.After(now) || c.SealedToken == "" {
			continue
		}
		d, err := s.authorize(ctx, workerToken, "write:"+colConnectors, r.Scope, r.ID, "")
		if err == nil {
			_, err = s.runConnector(ctx, workerToken, d, r.Scope, p, false)
		}
		if err != nil {
			code, _ := errorResponse(err)
			slog.Warn("connector sync deferred", "provider", c.Provider, "reason", code)
			continue
		}
		n++
	}
	return n, nil
}

// ScheduledConnectors lists, across scopes, the connectors whose schedule is on.
func (p *Postgres) ScheduledConnectors(ctx context.Context, limit int) ([]Record, error) {
	rows, e := p.q().Query(ctx, `SELECT payload FROM memory_records WHERE collection=$1 AND kind=$2 AND status=$3 AND (doc->'connector'->>'enabled')='true' ORDER BY updated_at,id LIMIT $4`, colConnectors, connectorKind, statusActive, limit)
	if e != nil {
		return nil, pgErr(e)
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		var b []byte
		if e = rows.Scan(&b); e != nil {
			return nil, ErrUnavailable
		}
		r, e := pgDecode(b)
		if e != nil {
			return nil, e
		}
		if r.Connector != nil {
			out = append(out, r)
		}
	}
	return out, pgErr(rows.Err())
}
