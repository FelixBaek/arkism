package memory

// What a connector run does to one item: every changed item is stored as an extraction
// document (the privacy filter, the space's defense rules and the secret gate run on each item
// as for any upload), and the document of an item the provider lost is deleted. The run itself,
// its order, its time and its progress, is in connector_run.go.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	connectorBodyMax    = 10 << 20
	connectorItemText   = fileExtractMaxText
	connectorPreviewMax = 50
	connectorSkipsMax   = 20
	connectorDueMax     = 100
	// connectorDisconnectWait is how long disconnecting waits for a run to end.
	connectorDisconnectWait = 20 * time.Second
	// connectorSourceDeleted: a person deleted this text here, so a sync does not store it again.
	connectorSourceDeleted = "source_deleted"
)

var (
	errConnectorAuth      = errors.New("connector_auth")
	errConnectorRateLimit = errors.New("connector_rate_limited")
	errConnectorProvider  = errors.New("connector_provider_error")
)

// connectorRateLimit is a provider's 429 (or rate-limit 403): the run stops and resumes after Wait.
type connectorRateLimit struct{ Wait time.Duration }

func (e *connectorRateLimit) Error() string { return errConnectorRateLimit.Error() }
func (e *connectorRateLimit) Unwrap() error { return errConnectorRateLimit }

// connectorPage names one page of changes. More says another page waits under Cursor.
type connectorPage struct {
	Items   []ConnectorRef
	Removed []string
	// Skipped are items the provider names but nobody could read.
	Skipped []ExtractSkip
	Cursor  string
	More    bool
}

// connectorCall makes a provider's API calls: bearer token, rate gap, bounded bodies.
type connectorCall struct {
	client  *http.Client
	base    string
	token   string
	headers map[string]string
	gap     time.Duration
	last    time.Time
}

func (s *Service) newConnectorCall(p *connectorProvider, access string) *connectorCall {
	return &connectorCall{client: s.connectorClient(), base: s.connectorURL(p.name+":api", p.api), token: access, headers: p.headers, gap: p.gap}
}

// wait keeps the provider's rate: at least gap between two calls.
func (c *connectorCall) wait(ctx context.Context) error {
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

func connectorHash(ref ConnectorRef, text string) string {
	return ContentHash(ref.Title + "\x00" + ref.URL + "\x00" + text)
}

// connectorTitle is an item's title, or a neutral label when it is empty or holds a secret.
func connectorTitle(raw string) string {
	t := strings.TrimSpace(runeCutString(strings.Join(strings.Fields(raw), " "), 200))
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
func connectorText(ref ConnectorRef, text string) string {
	var b strings.Builder
	b.WriteString("# " + ref.Title + "\n\n")
	if ref.URL != "" {
		b.WriteString("Source: " + ref.URL + "\n\n")
	}
	b.WriteString(strings.TrimSpace(text))
	return runeCutString(b.String(), connectorItemText)
}

// connectorIngest stores one item as the owner's extraction document connector:<provider>:<item id>
// and reads it until its end or until the given time.
func (s *Service) connectorIngest(ctx context.Context, token string, d Decision, run *connectorRun, ref ConnectorRef, body string, until time.Time) (FileMemoriesResult, error) {
	settings, err := s.spaceSettings(ctx, run.scope)
	if err != nil {
		return FileMemoriesResult{}, err
	}
	if !settings.ExtractionEnabled {
		return FileMemoriesResult{}, ErrExtractionDisabled
	}
	opts := ExtractOptions{Metadata: map[string]string{"connector": run.p.name}}
	if !ref.Modified.IsZero() && ref.Modified.Before(time.Now()) {
		at := ref.Modified.UTC()
		opts.Timestamp = &at
	}
	plan, err := s.extractPlan(settings, opts, nil)
	if err != nil {
		return FileMemoriesResult{}, err
	}
	text := connectorText(ref, body)
	if err = s.defendItem(ctx, run.scope, "write:memory_candidates", &plan.Options, &text); err != nil {
		return FileMemoriesResult{}, err
	}
	chunks, redacted, err := extractFileChunks([]string{text}, false, plan.Settings)
	if err != nil {
		return FileMemoriesResult{}, err
	}
	plan.Label, plan.docOwner, plan.until = ref.Title, run.c.Owner, until
	plan.sourceRef = run.p.name + ":" + cmpOr(ref.URL, "item")
	docRef := "connector:" + run.p.name + ":" + ref.ID
	return s.extractStored(ctx, token, d, run.scope, plan, docRef, "", chunks, FileMemoriesResult{Skipped: extractRedactionNote(redacted)}, len(chunks), false)
}

// removeConnectorItem deletes a lost item's document and erases its evidence sources (which
// cascades to what was derived from them). One that cannot be deleted waits in Pending for the
// owner's next run.
func (s *Service) removeConnectorItem(ctx context.Context, token string, run *connectorRun, id string) {
	run.tried[id] = true
	if item, ok := run.c.Items[id]; ok {
		if run.dry {
			run.preview = append(run.preview, ConnectorPreview{Action: "remove"})
		} else if s.deleteConnectorDocument(ctx, token, run.scope, item.Document) != nil {
			return
		}
		run.c.Stats.Removed++
	}
	delete(run.c.Items, id)
	run.c.Pending = removeString(run.c.Pending, id)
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

// deleteConnectorDocument rejects the document's waiting candidates, deletes the evidence sources of
// all its versions through the normal source deletion, which erases their text and what was derived
// from them, and then deletes the document. It goes last, so a try that failed half way finds the
// rest again. Evidence that another document holds too stays, with what was derived from it.
// The service took the text away, not a person, so the same text may be stored again.
func (s *Service) deleteConnectorDocument(ctx context.Context, token string, scope Scope, docID string) error {
	d, err := s.opsAuthorize(ctx, token, "delete:jobs", scope, docID, roleHuman)
	if err != nil {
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
	chunks, err := s.ownChunks(ctx, scope, docID, jobs)
	if err != nil {
		return err
	}
	if err = s.rejectDocumentCandidates(ctx, token, scope, chunkCandidateIDs(chunks), &DocumentDeleteResult{}); err != nil {
		return err
	}
	for _, id := range extractSourceIDs(chunks) {
		if err = s.deleteConnectorSource(ctx, token, scope, id); err != nil {
			return err
		}
	}
	_, err = s.dropExtractDocument(ctx, d, scope, docID, job.ID)
	return err
}

// ownChunks lists the chunks of a document's upload jobs whose evidence no other document of the
// scope was read from: a text is stored once, whoever brings it.
func (s *Service) ownChunks(ctx context.Context, scope Scope, docID string, jobs []Record) ([]FileExtractChunk, error) {
	chunks, shared := documentChunks(jobs), map[string]bool{}
	for _, id := range extractSourceIDs(chunks) {
		// One row more than the document has jobs: if there is another document's, it is among them.
		rows, err := s.Repo.ListMatching(ctx, scope, "jobs", map[string]any{"file_extract": map[string]any{"sources": []string{id}}}, min(len(jobs)+1, documentJobChainMax))
		if err != nil {
			return nil, err
		}
		shared[id] = slices.ContainsFunc(rows, func(r Record) bool { return r.FileExtract.Document != docID })
	}
	return slices.DeleteFunc(chunks, func(ch FileExtractChunk) bool { return shared[ch.Source.ID] }), nil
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

func connectorErrorCode(err error) string {
	if errors.Is(err, errSourceDeleted) {
		return connectorSourceDeleted
	}
	var note connectorNote
	if errors.As(err, &note) {
		return note.Error()
	}
	code, _ := errorResponse(err)
	return code
}

// DisconnectConnector ends a run that is at work, forgets the grant (and asks the provider to
// revoke it), turns the schedule off and, with RemoveDocuments, deletes what it synced. A removal
// that takes longer than its request can wait goes on by itself, and the answer says so.
func (s *Service) DisconnectConnector(ctx context.Context, token, provider string, in ConnectorDisconnect) (ConnectorView, error) {
	d, p, err := s.connectorOwner(ctx, token, in.Scope, provider)
	if err != nil {
		return ConnectorView{}, err
	}
	if run, busy := s.connectorRuns.Load(connectorKey{in.Scope, provider}); busy {
		run.(*connectorRun).cancel()
	}
	r, err := s.leaseConnector(ctx, in.Scope, provider, connectorDisconnectWait, func(*Connector) error { return nil })
	if errors.Is(err, errConnectorNotConnected) {
		return s.connectorView(p, Record{}), nil
	}
	if err != nil {
		return ConnectorView{}, err
	}
	run, err := s.forgetConnector(ctx, d, p, r, in.RemoveDocuments)
	if err != nil {
		return ConnectorView{}, cmpErr(err, s.releaseConnector(ctx, r))
	}
	if in.RemoveDocuments {
		_, err = s.goOn(ctx, run, func(ctx context.Context) error {
			return cmpErr(s.connectorSteps(ctx, token, d, run, time.Now().Add(s.connectorTimes.orDefault().run)),
				s.saveConnectorRun(ctx, run, "", func(*Connector) bool { return false }))
		})
	}
	if err == nil {
		r, err = connectorDoc(ctx, s.Repo, in.Scope, provider)
	}
	return s.connectorView(p, r), err
}

// forgetConnector stores the connector whose lease is r's without its grant and gives the grant
// back. With removeDocuments it returns the run that deletes them, which keeps the lease: they wait
// in Pending, so that a run cut short or a document that cannot be deleted now loses nothing.
func (s *Service) forgetConnector(ctx context.Context, d Decision, p *connectorProvider, r Record, removeDocuments bool) (*connectorRun, error) {
	c := r.Connector.clone()
	c.readFrom(Connector{})
	c.SealedToken, c.Enabled, c.NextSyncAt, c.State, c.Account, c.LastError, c.Skipped = "", false, nil, connectorNotConnected, "", "", nil
	if removeDocuments {
		c.Stats, c.Pending = ConnectorStats{}, slices.Sorted(maps.Keys(c.Items))
	}
	run := &connectorRun{p: p, scope: r.Scope, tried: map[string]bool{}}
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		cur, err := tx.Get(ctx, colConnectors, r.Scope, r.ID)
		if err != nil {
			return err
		}
		if cur.Connector = &c; !removeDocuments {
			cur.LeaseToken, cur.LeaseUntil = "", time.Time{}
		}
		run.rec, err = saveConnector(ctx, tx, cur, d.PrincipalID, "disconnect")
		return err
	})
	if err != nil {
		return nil, err
	}
	if g, err := s.openGrant(r.Scope, p.name, r.Connector.SealedToken); err == nil {
		s.revokeConnectorGrant(ctx, p, g)
	}
	run.c = c.clone()
	return run, nil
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

// RunConnectorSyncs gives the scheduled connectors that are due one turn, as the worker
// (MEMORY_CONNECTOR_SYNC=on), and returns how many it worked on. The worker has other jobs, so a
// turn is a few seconds for all of them together: one with work left is due again at once, after
// the others. A worker run stores items but leaves deletes it may not make for the owner's next run.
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
	until := now.Add(s.connectorTimes.orDefault().turn)
	rows = slices.DeleteFunc(rows, func(r Record) bool { return !r.Connector.due(now) })
	for i, r := range rows {
		if i > 0 && !time.Now().Before(until) {
			break
		}
		err := s.runDueConnector(ctx, workerToken, r, until)
		if errors.Is(err, errConnectorRunning) {
			continue // a person's run is at work
		}
		if err != nil {
			code, _ := errorResponse(err)
			slog.Warn("connector sync deferred", "provider", r.Connector.Provider, "reason", code)
			continue
		}
		n++
	}
	return n, nil
}

func (s *Service) runDueConnector(ctx context.Context, workerToken string, r Record, until time.Time) error {
	d, err := s.authorize(ctx, workerToken, "write:"+colConnectors, r.Scope, r.ID, "")
	if err != nil {
		return err
	}
	run, err := s.claimConnector(ctx, r.Scope, connectorProviders[r.Connector.Provider], 0)
	if err != nil {
		return err
	}
	run.begin(false)
	return s.workConnector(ctx, workerToken, d, run, until)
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
