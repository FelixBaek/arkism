package memory

// One connector run. The provider's listing comes first and only names what changed; the named
// items wait in the connector's queue and are read and stored one after another. A run saves its
// progress every few seconds and stops when its time is up, and the next one goes on from there,
// so a large first sync, a restart or a limit never starts it over. A dry run takes the same
// steps on a copy that is never stored; only a grant it renewed on the way is.
//
// Only one run works on a connector at a time (the lease on its record): the server and the
// worker are two processes, and a provider may take a refresh token only once.

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

const (
	// connectorLease is how long a run that died holds its connector. Every save renews it, and
	// connectorStepMax keeps one step under it.
	connectorLease     = 3 * time.Minute
	connectorStepMax   = 150 * time.Second
	connectorSaveEvery = 3 * time.Second
	// connectorRenewMax is how long renewing a grant may take, over and above its step.
	connectorRenewMax  = 20 * time.Second
	connectorLeasePoll = 250 * time.Millisecond
	// connectorReadMax is how long a run reads on in one long text before it saves.
	connectorReadMax = time.Minute
	// connectorFailuresMax new items failing one after another end a run: the service or the model is down.
	connectorFailuresMax = 3
	// connectorLostTries is how often a text that lost a claim to a passing failure is read again.
	connectorLostTries  = 2
	connectorRetryFirst = 15 * time.Minute
	connectorRetryMax   = 24 * time.Hour
	// connectorReading stands for the hash of a known item while its new text is being read.
	connectorReading = "reading"
)

// connectorTimes bounds the runs: how long a person's request waits for its run, how long that run
// may take, and what the worker gives all connectors in one round. Zero is the default.
type connectorTimes struct{ answer, run, turn time.Duration }

func (t connectorTimes) orDefault() connectorTimes {
	return connectorTimes{answer: cmp.Or(t.answer, 10*time.Second), run: cmp.Or(t.run, time.Hour), turn: cmp.Or(t.turn, 5*time.Second)}
}

// ConnectorSyncInput runs a connector now; DryRun stores nothing it read.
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

// ConnectorSyncResult is what a run did (or a dry run would do). Running says that it still goes
// on: the connector shows how far it is. More says that a later run goes on with the rest.
type ConnectorSyncResult struct {
	Provider string             `json:"provider"`
	DryRun   bool               `json:"dry_run"`
	Running  bool               `json:"running"`
	Stats    ConnectorStats     `json:"stats"`
	More     bool               `json:"more"`
	Skipped  []ExtractSkip      `json:"skipped"`
	Preview  []ConnectorPreview `json:"preview,omitempty"`
	State    string             `json:"state"`
	Error    string             `json:"error,omitempty"`
}

func connectorResult(p *connectorProvider, c *Connector) ConnectorSyncResult {
	out := ConnectorSyncResult{Provider: p.name, Stats: c.Stats, More: c.unread(), State: c.State, Error: c.LastError}
	out.Stats.Skipped, out.Skipped = c.leftOut()
	return out
}

// connectorKey names a connector among the runs that go on after their request (Service.connectorRuns).
type connectorKey struct {
	scope    Scope
	provider string
}

// connectorRun is one run's working state.
type connectorRun struct {
	p       *connectorProvider
	scope   Scope
	rec     Record    // as the run last saved it, with the run's lease
	c       Connector // the run's own copy
	grant   connectorGrant
	call    *connectorCall
	renewed time.Time // when the run last renewed the grant
	dry     bool
	restart bool            // the provider refused the listing's place, and the listing began again
	moved   bool            // a person changed what the connector reads: this run's place no longer counts
	tried   map[string]bool // removed items whose document the run tried to delete
	notes   []ExtractSkip   // what the stored items' texts lost, for the answer
	preview []ConnectorPreview
	cancel  context.CancelFunc
}

// SyncConnector runs the space's connector now, as its owner. A run that takes longer than its
// request can wait goes on by itself, and the answer says so.
func (s *Service) SyncConnector(ctx context.Context, token, provider string, in ConnectorSyncInput) (ConnectorSyncResult, error) {
	d, p, err := s.connectorOwner(ctx, token, in.Scope, provider)
	if err != nil {
		return ConnectorSyncResult{}, err
	}
	times := s.connectorTimes.orDefault()
	wait := times.answer // the worker's turn is over soon
	if _, busy := s.connectorRuns.Load(connectorKey{in.Scope, provider}); busy {
		wait = 0
	}
	run, err := s.claimConnector(ctx, in.Scope, p, wait)
	if errors.Is(err, errConnectorRunning) && !in.DryRun {
		return s.connectorProgress(ctx, in.Scope, p)
	}
	if err != nil {
		return ConnectorSyncResult{}, err
	}
	run.dry = in.DryRun
	run.begin(true)
	if run.dry {
		return s.previewConnector(ctx, token, d, run, time.Now().Add(times.answer))
	}
	finished, err := s.goOn(ctx, run, func(ctx context.Context) error {
		return s.workConnector(ctx, token, d, run, time.Now().Add(times.run))
	})
	if !finished {
		return s.connectorProgress(ctx, in.Scope, p)
	}
	return run.result(), err
}

// goOn does a run's work in the background and waits for it as long as a request can. false says
// that it still goes on.
func (s *Service) goOn(ctx context.Context, run *connectorRun, work func(context.Context) error) (bool, error) {
	var err error
	key, done := connectorKey{run.scope, run.p.name}, make(chan struct{})
	ctx, run.cancel = context.WithCancel(context.WithoutCancel(ctx))
	s.connectorRuns.Store(key, run)
	go func() {
		defer close(done)
		defer s.connectorRuns.CompareAndDelete(key, run)
		defer run.cancel()
		defer func() {
			if recover() != nil { // one broken item must not take the server down
				err = ErrUnavailable
			}
		}()
		err = work(ctx)
	}()
	select {
	case <-done:
		return true, err
	case <-time.After(s.connectorTimes.orDefault().answer):
		return false, nil
	}
}

// connectorProgress is the answer while a run goes on: what is stored of it so far.
func (s *Service) connectorProgress(ctx context.Context, scope Scope, p *connectorProvider) (ConnectorSyncResult, error) {
	r, err := connectorDoc(context.WithoutCancel(ctx), s.Repo, scope, p.name)
	if err != nil || r.Connector == nil {
		return ConnectorSyncResult{}, cmpErr(err, ErrUnavailable)
	}
	out := connectorResult(p, r.Connector)
	if out.Running = connectorRunning(r); out.Running {
		out.More, out.Error = true, ""
	}
	return out, nil
}

// previewConnector takes the run's steps without storing anything, for as long as a request can wait.
func (s *Service) previewConnector(ctx context.Context, token string, d Decision, run *connectorRun, until time.Time) (ConnectorSyncResult, error) {
	err := cmpErr(s.connectorSteps(ctx, token, d, run, until), s.releaseConnector(ctx, run.rec))
	out := run.result()
	if err != nil {
		out.Error = connectorErrorCode(err)
	}
	return out, err
}

func (run *connectorRun) result() ConnectorSyncResult {
	out := connectorResult(run.p, &run.c)
	out.DryRun, out.Preview, out.More = run.dry, run.preview, out.More || run.moved
	out.Skipped = append(out.Skipped, run.notes...)
	return out
}

// connectorRunning reports whether a run holds the connector.
func connectorRunning(r Record) bool { return r.LeaseToken != "" && r.LeaseUntil.After(time.Now()) }

// leaseConnector takes the connector for one run and waits up to wait for another run to end.
// check sees the connector first and may refuse.
func (s *Service) leaseConnector(ctx context.Context, scope Scope, provider string, wait time.Duration, check func(*Connector) error) (Record, error) {
	for until := time.Now().Add(wait); ; {
		var out Record
		err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
			r, err := connectorDoc(ctx, tx, scope, provider)
			if errors.Is(err, ErrNotFound) {
				return errConnectorNotConnected
			}
			if err != nil || r.Connector == nil {
				return cmpErr(err, ErrUnavailable)
			}
			if err = check(r.Connector); err != nil {
				return err
			}
			if connectorRunning(r) {
				return errConnectorRunning
			}
			r.LeaseToken, r.LeaseUntil = ID(), time.Now().UTC().Add(connectorLease)
			out, err = keepConnector(ctx, tx, r)
			return err
		})
		if !errors.Is(err, errConnectorRunning) || !time.Now().Before(until) {
			return out, err
		}
		select {
		case <-ctx.Done():
			return Record{}, errConnectorRunning
		case <-time.After(connectorLeasePoll):
		}
	}
}

// releaseConnector gives the lease back and changes nothing else.
func (s *Service) releaseConnector(ctx context.Context, rec Record) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		r, err := tx.Get(ctx, colConnectors, rec.Scope, rec.ID)
		if err != nil || r.LeaseToken != rec.LeaseToken {
			return err
		}
		r.LeaseToken, r.LeaseUntil = "", time.Time{}
		_, err = keepConnector(ctx, tx, r)
		return err
	})
}

// claimConnector takes a connected connector for one run.
func (s *Service) claimConnector(ctx context.Context, scope Scope, p *connectorProvider, wait time.Duration) (*connectorRun, error) {
	if !s.connectorReady(p) {
		return nil, errConnectorNotConfigured
	}
	run := &connectorRun{p: p, scope: scope, tried: map[string]bool{}}
	rec, err := s.leaseConnector(ctx, scope, p.name, wait, func(c *Connector) error {
		if c.SealedToken == "" {
			return errConnectorNotConnected
		}
		run.grant, _ = s.openGrant(scope, p.name, c.SealedToken) // unreadable stays empty: see callProvider
		return nil
	})
	if err != nil {
		return nil, err
	}
	run.rec, run.c, run.call = rec, rec.Connector.clone(), s.newConnectorCall(p, run.grant.Access)
	return run, nil
}

// begin starts a listing, unless the last run left one or ran out of time while it read what is
// listed. The counts start again once everything listed was tried. A person's run always looks for
// changes and tries the items that failed at once.
func (run *connectorRun) begin(byPerson bool) {
	c := &run.c
	if byPerson {
		c.Failed = 0
		for i := range c.Queue {
			c.Queue[i].After = time.Time{}
		}
	}
	if run.dry || !c.unread() {
		c.Stats, c.Skipped = ConnectorStats{}, nil
	}
	c.LastError = ""
	if !c.Listing && (byPerson || !c.Open) {
		c.Listing, c.Start = true, c.Cursor
	}
}

// workConnector takes the run's steps and stores how it ended.
func (s *Service) workConnector(ctx context.Context, token string, d Decision, run *connectorRun, until time.Time) error {
	return s.finishConnectorRun(ctx, run, d.PrincipalID, s.connectorSteps(ctx, token, d, run, until))
}

// connectorSteps works until nothing is left, a failure ends the run or its time is up. It
// takes at least one step, and saves the first one at once: the connector then shows this run.
func (s *Service) connectorSteps(ctx context.Context, token string, d Decision, run *connectorRun, until time.Time) error {
	for saved := (time.Time{}); ; {
		more, err := s.connectorStep(ctx, token, d, run, until)
		if err != nil || !more || ctx.Err() != nil || !time.Now().Before(until) {
			return err
		}
		if run.dry || time.Since(saved) < connectorSaveEvery {
			continue
		}
		if err = s.saveConnectorRun(ctx, run, "", nil); err != nil || run.moved {
			return err
		}
		saved = time.Now()
	}
}

// connectorStep does one piece of work: a page of the listing, else a removed item, else the
// next item to read. false says that nothing is left.
func (s *Service) connectorStep(ctx context.Context, token string, d Decision, run *connectorRun, until time.Time) (bool, error) {
	if run.c.Listing {
		return true, s.listConnector(ctx, run)
	}
	if d.Role == roleHuman { // a worker run may not delete
		if i := slices.IndexFunc(run.c.Pending, func(id string) bool { return !run.tried[id] }); i >= 0 {
			s.removeConnectorItem(ctx, token, run, run.c.Pending[i])
			return true, nil
		}
	}
	if ref, ok := run.c.next(time.Now()); ok {
		return true, s.readConnectorRef(ctx, token, d, run, ref, until)
	}
	return false, nil
}

// listConnector reads one page of the provider's listing into the queue.
func (s *Service) listConnector(ctx context.Context, run *connectorRun) error {
	c := &run.c
	var page connectorPage
	err := s.callProvider(ctx, run, func() (err error) {
		page, err = run.p.list(ctx, run.call, c.Config, c.Cursor)
		return err
	})
	if errors.Is(err, errConnectorProvider) && c.Cursor != c.Start && !run.restart {
		run.restart, c.Cursor = true, c.Start // a place in a listing is good for some hours only
		return nil
	}
	if err == nil && page.More && page.Cursor == c.Cursor {
		err = errConnectorProvider // it would never end
	}
	if err != nil {
		return err
	}
	run.enqueue(page.Items)
	for _, id := range page.Removed {
		run.gone(id)
	}
	for _, left := range page.Skipped {
		run.skip(left.Locator, left.Reason)
	}
	c.Cursor, c.Listing = page.Cursor, page.More
	return nil
}

// enqueue puts listed items in the queue. One that already waits there is read as it is now, and
// one too many for a connector is left out.
func (run *connectorRun) enqueue(items []ConnectorRef) {
	c := &run.c
	at, fresh := make(map[string]int, len(c.Queue)), 0
	for i, ref := range c.Queue {
		at[ref.ID] = i
		if _, known := c.Items[ref.ID]; !known {
			fresh++
		}
	}
	for _, ref := range items {
		ref.Title, ref.URL = connectorTitle(ref.Title), connectorShownURL(ref.URL)
		c.Pending = removeString(c.Pending, ref.ID) // it is back: nothing to delete any more
		if i, ok := at[ref.ID]; ok {
			if ref.Modified.IsZero() || !ref.Modified.Equal(c.Queue[i].Modified) {
				c.Queue[i] = ref
			}
			continue
		}
		if _, known := c.Items[ref.ID]; !known {
			if len(c.Items)+fresh >= connectorItemsMax {
				run.skip(ref.Title, "connector_item_limit")
				continue
			}
			fresh++
		}
		at[ref.ID] = len(c.Queue)
		c.Queue = append(c.Queue, ref)
	}
}

// gone takes a removed item out of the queue and has its document deleted.
func (run *connectorRun) gone(id string) {
	c := &run.c
	c.drop(id)
	if _, known := c.Items[id]; known && !containsString(c.Pending, id) {
		c.Pending = append(c.Pending, id)
	}
}

// skip counts an item left out for good and keeps its name and the reason for the card.
func (run *connectorRun) skip(title, reason string) {
	run.c.Stats.Skipped++
	if len(run.c.Skipped) < connectorSkipsMax {
		run.c.Skipped = append(run.c.Skipped, ExtractSkip{Locator: connectorTitle(title), Reason: reason})
	}
}

// readConnectorRef reads the next item. Only a failure that would meet every other item too is
// returned, and the item stays first; one that failed by itself waits for another try, and one
// whose text the space refuses is left out.
func (s *Service) readConnectorRef(ctx context.Context, token string, d Decision, run *connectorRun, ref ConnectorRef, until time.Time) error {
	limit := connectorStepMax
	if end, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(end)/2) // the request's answer and the worker's other jobs need time too
	}
	step, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	done, err := s.storeConnectorRef(step, token, d, run, &ref, until)
	c := &run.c
	switch {
	case err == nil && done:
		c.drop(ref.ID)
		c.Failed = 0
	case err == nil || ctx.Err() != nil:
		c.put(ref)
	case connectorRefused(err):
		run.skip(ref.Title, connectorErrorCode(err))
		c.drop(ref.ID)
	case s.connectorStops(ctx, run.scope, err):
		c.put(ref)
		return err
	default:
		if errors.Is(err, ErrModelBudget) {
			ref.Job = "" // the text's own budget is spent: stored again, it gets a new one for the rest
		}
		if ref.Tries == 0 { // one that failed before says nothing about the others
			c.Failed++
		}
		ref.wait(connectorErrorCode(err), time.Now().UTC())
		c.put(ref)
		if c.Failed >= connectorFailuresMax {
			return err
		}
	}
	return nil
}

// connectorRefused: the space will not take this text, however often it is tried.
func connectorRefused(err error) bool {
	return slices.ContainsFunc([]error{errSourceDeleted, errSourceOtherProvenance, ErrSecretDetected, ErrDefenseBlocked, errBlobTooLarge, ErrInvalid},
		func(e error) bool { return errors.Is(err, e) })
}

// connectorStops: every other item would fail for the same reason.
func (s *Service) connectorStops(ctx context.Context, scope Scope, err error) bool {
	if errors.Is(err, ErrModelBudget) { // the day's calls, or only what one text may cost
		calls, countErr := s.wikiDailyCalls(ctx, scope, time.Now())
		return countErr == nil && calls >= s.modelCallCap(fileExtractOperation).limit
	}
	return slices.ContainsFunc([]error{errConnectorAuth, errConnectorRateLimit, ErrCandidateQuota, ErrModelNotConfigured, ErrExtractionDisabled},
		func(e error) bool { return errors.Is(err, e) })
}

// storeConnectorRef reads one item and stores its text; a text that is stored and only half read is
// read on. false says that more of it is left.
func (s *Service) storeConnectorRef(ctx context.Context, token string, d Decision, run *connectorRun, ref *ConnectorRef, until time.Time) (bool, error) {
	if end := time.Now().Add(connectorReadMax); end.Before(until) {
		until = end
	}
	res, found, err := FileMemoriesResult{}, false, error(nil)
	if !run.dry {
		res, found, err = s.resumeConnectorJob(ctx, token, d, run.scope, ref.Job, until)
	}
	if !found {
		var text string
		err = s.callProvider(ctx, run, func() (err error) {
			text, err = run.p.read(ctx, run.call, ref)
			return err
		})
		if errors.Is(err, ErrNotFound) { // it went away after it was listed
			run.gone(ref.ID)
			return true, nil
		}
		if err != nil {
			return false, err
		}
		ref.Title = connectorTitle(ref.Title)
		if ref.Hash = connectorHash(*ref, text); run.same(*ref, text) {
			return true, nil
		}
		res, err = s.connectorIngest(ctx, token, d, run, *ref, text, until)
	}
	if res.DocumentID != "" {
		run.reading(ref, res)
	}
	if err == nil {
		if err = connectorLost(res, ref.Tries); err != nil {
			ref.Job = "" // its chunks are done: only storing the text again reads the lost ones once more
		}
	}
	if err != nil || res.Status == JobStatusPending {
		return false, err
	}
	run.stored(*ref, res.Skipped)
	return true, nil
}

// same reports whether nothing is to be stored: the text is the one stored last, or this is a
// dry run, which shows what it would do.
func (run *connectorRun) same(ref ConnectorRef, text string) bool {
	old, action := run.c.Items[ref.ID], "import"
	switch old.Hash {
	case ref.Hash:
		action = "unchanged"
	case "":
	default:
		action = "update"
	}
	if action == "unchanged" || run.dry {
		countConnector(&run.c.Stats, action)
	}
	if run.dry && len(run.preview) < connectorPreviewMax {
		run.preview = append(run.preview, ConnectorPreview{Action: action, Title: ref.Title, URL: ref.URL, Bytes: len(text)})
	}
	return action == "unchanged" || run.dry
}

// reading records the document as soon as there is one, so that it can be deleted, and the job
// that reads it.
func (run *connectorRun) reading(ref *ConnectorRef, res FileMemoriesResult) {
	item := run.c.Items[ref.ID]
	item.Document, ref.Job = res.DocumentID, res.JobID
	if item.Hash != "" {
		item.Hash = connectorReading
	}
	run.c.Items[ref.ID] = item
}

// stored counts an item whose text is read to its end.
func (run *connectorRun) stored(ref ConnectorRef, notes []ExtractSkip) {
	item := run.c.Items[ref.ID]
	if item.Hash == "" {
		run.c.Stats.Imported++
	} else {
		run.c.Stats.Updated++
	}
	item.Hash, item.Modified = ref.Hash, ref.Modified
	run.c.Items[ref.ID] = item
	for _, note := range notes {
		if len(run.notes) < connectorPreviewMax {
			run.notes = append(run.notes, ExtractSkip{Locator: ref.Title, Reason: note.Reason})
		}
	}
}

// resumeConnectorJob reads on in a text that is stored already. false: the job is gone or another
// principal's, so the item is read from the provider again; its finished chunks stay finished.
func (s *Service) resumeConnectorJob(ctx context.Context, token string, d Decision, scope Scope, id string, until time.Time) (FileMemoriesResult, bool, error) {
	if id == "" {
		return FileMemoriesResult{}, false, nil
	}
	r, ok, err := s.claimExtractJob(ctx, d, scope, id)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrDenied) {
		return FileMemoriesResult{}, false, nil
	}
	if err != nil || !ok && r.Status == JobStatusRunning {
		return FileMemoriesResult{}, true, cmpErr(err, ErrConflict)
	}
	if ok {
		var runErr error
		r.FileExtract.until = until
		r, runErr, err = s.runExtractJob(ctx, token, d, r)
		err = cmpErr(runErr, err)
	}
	return FileMemoriesResult{DocumentID: r.FileExtract.Document, JobID: r.ID, Status: r.Status, Skipped: r.FileExtract.Skipped}, true, err
}

// connectorNote is a passing failure that cost a stored text one of its claims.
type connectorNote string

func (n connectorNote) Error() string { return string(n) }

// connectorLost finds such a failure once the text is read, so that it is read again; after
// connectorLostTries times the text stays as it is. The day's candidate limit counts at once, for every text.
func connectorLost(res FileMemoriesResult, tries int) error {
	const rejected = "rejected:"
	if slices.ContainsFunc(res.Skipped, func(n ExtractSkip) bool { return n.Reason == rejected+ErrCandidateQuota.Error() }) {
		return ErrCandidateQuota
	}
	i := slices.IndexFunc(res.Skipped, ExtractSkip.retry)
	if i < 0 || res.Status == JobStatusPending || tries >= connectorLostTries {
		return nil
	}
	return connectorNote(strings.TrimPrefix(res.Skipped[i].Reason, rejected))
}

// callProvider makes one provider request with the connector's grant: renewed when it is about to
// expire, and once more when the provider refuses it. A grant this server cannot open, because the
// key it was sealed under is gone, ends the run like one the provider refuses: connect again.
func (s *Service) callProvider(ctx context.Context, run *connectorRun, request func() error) error {
	if run.grant.Access == "" {
		return errConnectorAuth
	}
	if time.Since(run.renewed) > connectorRefreshSkew {
		if err := s.renewConnectorGrant(ctx, run, false); err != nil {
			return err
		}
	}
	err := request()
	if errors.Is(err, errConnectorAuth) {
		if err = s.renewConnectorGrant(ctx, run, true); err == nil {
			err = request()
		}
	}
	return err
}

// renewConnectorGrant refreshes the run's grant when it must and stores it at once, on a dry run
// too and whether or not the request is over: a provider may take a refresh token only once, so a
// renewed grant that gets lost ends the connection.
func (s *Service) renewConnectorGrant(ctx context.Context, run *connectorRun, force bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), connectorRenewMax)
	defer cancel()
	grant, changed, err := s.freshGrant(ctx, run.p, run.grant, force)
	if err != nil || !changed {
		return err
	}
	sealed, err := s.sealGrant(run.scope, run.p.name, grant)
	if err != nil {
		return err
	}
	run.grant, run.call.token, run.c.SealedToken, run.renewed = grant, grant.Access, sealed, time.Now()
	stored := run.rec.Connector
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		stored = run.rec.Connector
		r, err := tx.Get(ctx, colConnectors, run.scope, run.rec.ID)
		if err != nil || r.Connector == nil || r.Connector.SealedToken != stored.SealedToken {
			return err // no error: a person signed in again meanwhile, and that grant counts
		}
		c := r.Connector.clone()
		c.SealedToken, r.Connector, stored = sealed, &c, &c
		_, err = keepConnector(ctx, tx, r)
		return err
	})
	if err == nil {
		run.rec.Connector = stored
	}
	return err
}

// saveConnectorRun stores the run's progress and renews its lease; with end it closes the run and
// gives the lease back. What a person changed meanwhile stays theirs: when the connector now
// reads something else, the run's place in the changes no longer counts and the run is over.
func (s *Service) saveConnectorRun(ctx context.Context, run *connectorRun, actor string, end func(*Connector) (audited bool)) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var saved Record
	err := s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		r, err := tx.Get(ctx, colConnectors, run.scope, run.rec.ID)
		if err != nil {
			return err
		}
		if r.Connector == nil || r.LeaseToken != run.rec.LeaseToken {
			return errConnectorRunning // the lease ran out and another run took the connector
		}
		now, c := r.Connector, run.c.clone()
		c.Enabled, c.Interval, c.Config, c.Owner, c.Account, c.NextSyncAt = now.Enabled, now.Interval, now.Config, now.Owner, now.Account, now.NextSyncAt
		if now.SealedToken != run.rec.Connector.SealedToken || !now.Config.same(run.c.Config) {
			run.moved = true
			c.readFrom(*now)
			c.SealedToken, c.State = now.SealedToken, now.State
		}
		r.LeaseUntil = time.Now().UTC().Add(connectorLease)
		audited := false
		if end != nil {
			r.LeaseToken, r.LeaseUntil = "", time.Time{}
			audited = end(&c)
		}
		if r.Connector = &c; audited {
			saved, err = saveConnector(ctx, tx, r, actor, "sync")
		} else {
			saved, err = keepConnector(ctx, tx, r)
		}
		return err
	})
	if err == nil {
		run.rec, run.c = saved, saved.Connector.clone()
	}
	return err
}

// finishConnectorRun stores how the run ended and when the next one is due. A limit that passes by
// itself is not an error: the connector says what it waits for.
func (s *Service) finishConnectorRun(ctx context.Context, run *connectorRun, actor string, runErr error) error {
	if ctx.Err() != nil {
		runErr = nil // cut short: nothing failed
	}
	now, state, code, failed := time.Now().UTC(), connectorConnected, "", false
	var wait time.Duration
	var limited *connectorRateLimit
	if runErr != nil {
		code = connectorErrorCode(runErr)
	}
	switch {
	case runErr == nil:
	case errors.As(runErr, &limited):
		wait = limited.Wait
	case errors.Is(runErr, ErrCandidateQuota) || errors.Is(runErr, ErrModelBudget):
		wait = now.Truncate(24 * time.Hour).Add(24 * time.Hour).Sub(now)
	case errors.Is(runErr, ErrModelNotConfigured) || errors.Is(runErr, ErrExtractionDisabled):
	case errors.Is(runErr, errConnectorAuth):
		state, failed = connectorNeedsAuth, true
	default:
		state, failed = connectorError, true
	}
	err := s.saveConnectorRun(ctx, run, actor, func(c *Connector) bool {
		next := now.Add(cmp.Or(wait, c.interval()))
		if c.Open = runErr == nil && c.unread(); c.Open || run.moved {
			next = now
		}
		if !run.moved { // else what this run met says nothing about what is read now
			c.State, c.LastError = state, code
		}
		if !c.Open {
			c.Failed = 0
		}
		if c.LastSyncAt = &now; c.Enabled {
			c.NextSyncAt = &next
		}
		return !c.Open
	})
	if err == nil && failed {
		err = runErr
	}
	return err
}
