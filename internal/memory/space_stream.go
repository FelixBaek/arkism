package memory

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

// Streamed space bundles (format version 3). The manifest line comes first,
// then one line per config, record or history row, then a trailer line
// {"end": {sha256, sections, skipped}} whose sha256 covers every line between
// the two. A cut transfer has no trailer and is refused. Writing pages the
// store; reading checks one line at a time; neither holds the bundle in memory.
// Each line names the level it came from (space_levels.go). Version 2 bundles,
// which hold the shared level only, and version 1 bundles (sha256 and counts in
// the manifest) still import.

const (
	spaceBundleVersionV1 = 1
	spaceBundleVersionV2 = 2
	// spaceStreamMaxBytes caps an uploaded (spooled) bundle; spaceLineMaxBytes one line of it.
	spaceStreamMaxBytes = 1 << 30
	spaceLineMaxBytes   = 4 << 20
	spaceHistoryPage    = 500
)

var errSpaceLineTooLarge = errors.New("space bundle line too large")

// SpaceBundleEnd is the trailer of a bundle of version 2 or later.
type SpaceBundleEnd struct {
	SHA256   string         `json:"sha256"`
	Sections []SpaceSection `json:"sections"`
	Skipped  []SpaceSkip    `json:"skipped"`
}

// spaceLines hands bundle lines to yield in order and stops at its first error.
type spaceLines func(yield func(spaceBundleLine) error) error

func sliceLines(lines []spaceBundleLine) spaceLines {
	return func(yield func(spaceBundleLine) error) error {
		for _, l := range lines {
			if err := yield(l); err != nil {
				return err
			}
		}
		return nil
	}
}

// skip counts one line left out, merged per section and reason so a long stream keeps the report small.
func (r *SpaceReport) skip(section, reason string, n int) {
	r.Skipped = countSpaceSkip(r.Skipped, section, reason, n)
}

func countSpaceSkip(list []SpaceSkip, section, reason string, n int) []SpaceSkip {
	for i := range list {
		if list[i].Section == section && list[i].Reason == reason {
			list[i].Count += n
			return list
		}
	}
	return append(list, SpaceSkip{Section: section, Reason: reason, Count: n})
}

// writeSpaceBundle streams the bundle of one space to w.
// d is the reader's decision: it picks the levels (space_levels.go) and the settings that role may
// see; history, knowledge files and attachments only a person gets.
func (s *Service) writeSpaceBundle(ctx context.Context, token string, d Decision, scope Scope, in SpaceExportInput, bundleID string, at time.Time, w io.Writer) (SpaceManifest, error) {
	r := s.newSpaceReader(token, d, scope, in.DocumentIDs, at)
	r.template = in.Template
	m := SpaceManifest{Format: spaceBundleFormat, FormatVersion: spaceBundleVersion, BundleID: bundleID, Template: in.Template, Source: scope, ExportedBy: d.PrincipalID, Covers: r.covers(ctx),
		CreatedAt: at, Sections: []SpaceSection{}, Skipped: []SpaceSkip{}}
	bw := bufio.NewWriter(w)
	if err := json.NewEncoder(bw).Encode(spaceBundleLine{Manifest: &m}); err != nil {
		return SpaceManifest{}, ErrUnavailable
	}
	h := sha256.New()
	out := io.MultiWriter(bw, h)
	sections, skipped, err := r.lines(ctx, spaceSections(in), func(l spaceBundleLine) error {
		b, err := json.Marshal(l)
		switch {
		case err != nil:
			return ErrUnavailable
		case len(b) >= spaceLineMaxBytes:
			// A reader refuses a longer line, so it is left out and reported rather than written.
			return errSpaceLineTooLarge
		}
		if _, err = out.Write(append(b, '\n')); err != nil {
			return ErrUnavailable
		}
		return nil
	})
	if err != nil {
		return SpaceManifest{}, err
	}
	m.Sections, m.Skipped, m.SHA256 = sections, skipped, hex.EncodeToString(h.Sum(nil))
	if json.NewEncoder(bw).Encode(struct {
		End SpaceBundleEnd `json:"end"`
	}{SpaceBundleEnd{m.SHA256, m.Sections, m.Skipped}}) != nil || bw.Flush() != nil {
		return SpaceManifest{}, ErrUnavailable
	}
	return m, nil
}

// lines emits the lines of every section in order and returns the per-section counts and skips.
func (r *spaceReader) lines(ctx context.Context, sections []string, emit func(spaceBundleLine) error) ([]SpaceSection, []SpaceSkip, error) {
	counts := []SpaceSection{}
	for _, name := range sections {
		n := 0
		count := func(l spaceBundleLine) error {
			err := emit(l)
			if errors.Is(err, errSpaceLineTooLarge) {
				r.report.skip(name, "too_large", 1)
				return nil
			}
			if err == nil {
				n++
			}
			return err
		}
		if err := r.section(ctx, name, count); err != nil {
			return nil, nil, err
		}
		counts = append(counts, SpaceSection{Name: name, Count: n})
	}
	return counts, r.report.Skipped, nil
}

func (r *spaceReader) section(ctx context.Context, name string, emit func(spaceBundleLine) error) error {
	repo := r.s.Repo
	switch {
	case name == spaceSectionConfig:
		return emitSpaceConfig(ctx, repo, r.space, r.d.Role, emit)
	case (slices.Contains(spaceHistory, name) || slices.Contains(spaceFiles, name) || name == spaceSectionDocuments) && r.d.Role != roleHuman:
		r.report.skip(name, "not_human", 1)
		return nil
	case slices.Contains(spaceFiles, name):
		return r.files(ctx, name, emit)
	case name == spaceSectionDocuments:
		return r.documents(ctx, emit)
	case slices.Contains(spaceHistory, name):
		return r.history(ctx, name, emit)
	case name == spaceSectionEntities:
		return r.eachLevel(ctx, name, emit, func(level Scope, emit func(spaceBundleLine) error) error {
			return r.s.emitSpaceEntities(ctx, level, r.now, emit, &r.report)
		})
	case !slices.Contains(spaceExportable, name):
		r.report.skip(name, "not_exportable", 1)
		return nil
	case !slices.Contains(Collections, name):
		r.report.skip(name, "unknown_collection", 1)
		return nil
	}
	return r.eachLevel(ctx, name, emit, func(level Scope, emit func(spaceBundleLine) error) error {
		return eachCatalogRecord(ctx, repo, level, name, func(rec Record) error {
			if why := spaceRecordSkip(name, rec, r.now); why != "" {
				r.report.skip(name, why, 1)
				return nil
			}
			return emit(spaceRecordLine(name, rec))
		})
	})
}

func spaceRecordLine(name string, r Record) spaceBundleLine {
	return spaceBundleLine{Section: name, Record: &SpaceBundleRecord{ID: r.ID, Kind: r.Kind, Status: r.Status,
		Approved: name == colMemories && r.Status != "conflicted", Text: r.Text, Summary: r.Summary, Keywords: r.Keywords, Tags: r.Tags, Entities: r.Entities,
		MemoryContext: copyMemoryContext(r.MemoryContext), Directive: r.Directive, MentalModel: mentalModelDefinition(r), CreatedAt: r.CreatedAt, EffectiveAt: r.EffectiveAt, ExpiresAt: r.ExpiresAt, Occurred: r.Occurred}}
}

// history reads the shared level's audit rows or model-call traces.
func (r *spaceReader) history(ctx context.Context, name string, emit func(spaceBundleLine) error) error {
	var err error
	if name == colLLMRequests {
		err = emitLLMRequests(ctx, r.s.Repo, r.space, emit)
	} else {
		err = eachCatalogRecord(ctx, r.s.Repo, r.space, name, func(rec Record) error {
			v := viewAuditEvent(rec)
			return emit(spaceBundleLine{Section: name, Audit: &v})
		})
	}
	if err != nil {
		return err
	}
	return r.personalHistory(ctx, name)
}

func emitSpaceConfig(ctx context.Context, repo Repository, scope Scope, role string, emit func(spaceBundleLine) error) error {
	rec, err := spaceConfigDoc(ctx, repo, scope)
	if errors.Is(err, ErrNotFound) || err == nil && rec.SpaceConfig == nil {
		return nil
	}
	if err != nil {
		return err
	}
	config := shownSpaceConfig(*rec.SpaceConfig, role)
	return emit(spaceBundleLine{Section: spaceSectionConfig, Config: &config})
}

// emitLLMRequests pages the model-call traces newest first. Prompt and answer
// text never leave in a bundle: sizes, hashes, tokens and outcome do.
func emitLLMRequests(ctx context.Context, repo Repository, scope Scope, emit func(spaceBundleLine) error) error {
	store, ok := repo.(scopedRowStore)
	if !ok {
		return ErrUnavailable
	}
	before := ""
	for {
		if ctx.Err() != nil {
			return ErrUnavailable
		}
		rows, err := store.ListScopedRows(ctx, scopedRowQuery{Collection: colLLMRequests, Kind: llmRequestKind, Scope: scope, Before: before, Limit: spaceHistoryPage})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.LLMRequest == nil {
				continue
			}
			req := *r.LLMRequest
			req.Prompt, req.Response = "", ""
			if err = emit(spaceBundleLine{Section: colLLMRequests, LLMRequest: &LLMRequestView{ID: r.ID, Scope: r.Scope, CreatedAt: r.CreatedAt, Request: req}}); err != nil {
				return err
			}
		}
		if len(rows) < spaceHistoryPage {
			return nil
		}
		before = rows[len(rows)-1].ID
	}
}

// readSpaceBundle checks a bundle line by line (manifest, strict line shapes,
// sha256, trailer) and hands each body line to each. It applies nothing:
// a caller that writes reads the bundle twice, first to verify, then to apply.
func readSpaceBundle(r io.Reader, each func(spaceBundleLine) error) (SpaceManifest, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), spaceLineMaxBytes)
	var first spaceBundleLine
	if !sc.Scan() || json.Unmarshal(sc.Bytes(), &first) != nil || first.Manifest == nil {
		return SpaceManifest{}, ErrInvalid
	}
	m := *first.Manifest
	if m.Format != spaceBundleFormat || !slices.Contains([]int{spaceBundleVersionV1, spaceBundleVersionV2, spaceBundleVersion}, m.FormatVersion) || !validRunLabel(m.BundleID, 64) {
		return SpaceManifest{}, ErrInvalid
	}
	h := sha256.New()
	var end *SpaceBundleEnd
	for n := 0; sc.Scan(); n++ {
		line, err := decodeSpaceLine(sc.Bytes())
		switch {
		case err != nil || end != nil || line.Manifest != nil || m.FormatVersion == spaceBundleVersionV1 && (line.End != nil || n >= spaceBundleMaxRecords):
			return SpaceManifest{}, ErrInvalid
		case line.End != nil:
			end = line.End
			continue
		}
		h.Write(sc.Bytes())
		h.Write([]byte{'\n'})
		if each != nil {
			if err = each(line); err != nil {
				return SpaceManifest{}, err
			}
		}
	}
	return m, finishSpaceRead(sc.Err(), &m, end, hex.EncodeToString(h.Sum(nil)))
}

func decodeSpaceLine(raw []byte) (spaceBundleLine, error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var line spaceBundleLine
	if dec.Decode(&line) != nil || dec.More() {
		return line, ErrInvalid
	}
	return line, nil
}

func finishSpaceRead(readErr error, m *SpaceManifest, end *SpaceBundleEnd, sum string) error {
	if readErr != nil {
		return ErrInvalid
	}
	if m.FormatVersion == spaceBundleVersionV1 {
		if m.SHA256 != sum {
			return ErrInvalid
		}
		return nil
	}
	if end == nil || end.SHA256 != sum {
		return ErrInvalid
	}
	m.SHA256, m.Sections, m.Skipped = end.SHA256, []SpaceSection{}, []SpaceSkip{}
	m.Sections, m.Skipped = append(m.Sections, end.Sections...), append(m.Skipped, end.Skipped...)
	return nil
}

// parseSpaceBundle reads a small bundle held as a string (a template or a JSON import body).
func parseSpaceBundle(bundle string) (SpaceManifest, []spaceBundleLine, error) {
	if len(bundle) > spaceBundleMaxBytes {
		return SpaceManifest{}, nil, ErrInvalid
	}
	lines := []spaceBundleLine{}
	m, err := readSpaceBundle(strings.NewReader(bundle), func(l spaceBundleLine) error { lines = append(lines, l); return nil })
	if err != nil {
		return SpaceManifest{}, nil, err
	}
	return m, lines, nil
}

// spaceSource is a bundle that can be read more than once; done releases it.
type spaceSource struct {
	open func() (io.ReadCloser, error)
	done func()
}

func stringSpaceSource(bundle string) spaceSource {
	return spaceSource{open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(bundle)), nil }, done: func() {}}
}

// spoolSpaceBundle copies an uploaded bundle to a private temp file, so memory
// stays bounded and the bundle can be verified before any line is applied.
func spoolSpaceBundle(body io.Reader) (spaceSource, error) {
	f, err := os.CreateTemp("", "arkism-space-*.jsonl")
	if err != nil {
		return spaceSource{}, ErrUnavailable
	}
	name := f.Name()
	n, err := io.Copy(f, io.LimitReader(body, spaceStreamMaxBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		_ = os.Remove(name)
		return spaceSource{}, ErrInvalid
	case n > spaceStreamMaxBytes:
		_ = os.Remove(name)
		return spaceSource{}, errBlobTooLarge
	}
	return spaceSource{open: func() (io.ReadCloser, error) { return os.Open(name) }, done: func() { _ = os.Remove(name) }}, nil
}

// verify reads the whole source once and returns its manifest.
func (src spaceSource) verify() (SpaceManifest, error) {
	rc, err := src.open()
	if err != nil {
		return SpaceManifest{}, ErrUnavailable
	}
	defer rc.Close()
	return readSpaceBundle(rc, nil)
}

func (src spaceSource) lines() spaceLines {
	return func(yield func(spaceBundleLine) error) error {
		rc, err := src.open()
		if err != nil {
			return ErrUnavailable
		}
		defer rc.Close()
		_, err = readSpaceBundle(rc, yield)
		return err
	}
}

// spaceImporter applies bundle lines to one space. Memory-like records go
// through Capture in chunks of spaceImportChunk claims of one level, each chunk one event
// ("space-import:<bundle>:<n>", counted per level), so a re-import stores nothing twice.
type spaceImporter struct {
	s        *Service
	token    string
	d        Decision
	scope    Scope // the shared level of the space
	m        SpaceManifest
	approved bool
	gate     *subScopeGate // the levels the importing person may write (level)
	// template keeps only settings and definitions; history accepts history rows (a clone inside the server).
	template, history bool
	conflict          string // document conflict policy (validDocConflict)
	at                Scope  // the level of the claims below
	claims            []CaptureClaim
	origin            []bool
	chunks            map[Scope]int
	docs              map[string]bool             // document ids this import wrote
	people            map[string]bool             // other people whose level a line went to
	twins             map[Scope]spaceTwins        // what each level held before
	unavailable       int                         // lines skipped as unavailable so far (stopped)
	alive             func(context.Context) error // the job's row is there still; nil for lines without a job
	checked           time.Time                   // the last look at it
	report            SpaceReport
	// piece is a split attachment still waiting for its next part.
	piece *spacePiece
}

func (s *Service) runSpaceImport(ctx context.Context, imp *spaceImporter, lines spaceLines) (SpaceReport, error) {
	imp.report.Skipped = []SpaceSkip{}
	err := lines(func(l spaceBundleLine) error {
		if err := imp.add(ctx, l); err != nil {
			return err
		}
		return imp.stopped(ctx)
	})
	imp.dropPiece(spaceSectionAttachments)
	if err == nil {
		err = imp.flush(ctx)
	}
	if err == nil {
		err = imp.stopped(ctx)
	}
	if err == nil {
		err = imp.jobGone(ctx)
	}
	if err == nil {
		imp.report.UnknownUsers = imp.unknownUsers(ctx)
	}
	return imp.report, err
}

// stopped ends an import whose time is up or whose store does not answer, so that it is not reported as done. What
// is unavailable for one line only (this server stores no files, say) stays a skip.
func (imp *spaceImporter) stopped(ctx context.Context) error {
	if ctx.Err() != nil {
		return ErrUnavailable
	}
	if time.Since(imp.checked) > spaceJobLook {
		if err := imp.jobGone(ctx); err != nil {
			return err
		}
	}
	n := 0
	for _, s := range imp.report.Skipped {
		if s.Reason == ErrUnavailable.Error() {
			n += s.Count
		}
	}
	if n == imp.unavailable {
		return nil
	}
	imp.unavailable = n
	if _, err := spaceConfigDoc(ctx, imp.s.Repo, imp.scope); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

// spaceJobLook is how often an import looks whether its job is there still.
const spaceJobLook = time.Second

// jobGone ends an import whose job row went with its space: what it has not written yet would come to life again
// under a name somebody has just deleted.
func (imp *spaceImporter) jobGone(ctx context.Context) error {
	if imp.alive == nil {
		return nil
	}
	imp.checked = time.Now()
	return imp.alive(ctx)
}

// unknownUsers are the people of the lines stored here whom this space does not know: nobody sees those lines
// before a person is registered under that name. A store that cannot tell names nobody.
func (imp *spaceImporter) unknownUsers(ctx context.Context) []string {
	store, ok := imp.s.Repo.(interface {
		SpaceStrangers(context.Context, Scope, []string) ([]string, error)
	})
	if !ok || len(imp.people) == 0 {
		return nil
	}
	names, err := store.SpaceStrangers(ctx, imp.scope, slices.Sorted(maps.Keys(imp.people)))
	if err != nil {
		slog.Warn("space import: the people of the space could not be read", "error", err)
	}
	return names
}

func (imp *spaceImporter) add(ctx context.Context, line spaceBundleLine) error {
	defs := slices.Contains(spaceDefinitions, line.Section) && slices.Contains(Collections, line.Section)
	at, ok := imp.level(ctx, line.UserID, line.AgentID)
	switch {
	case line.Section == spaceSectionConfig && line.Config != nil:
		imp.report.Config = imp.s.importSpaceConfig(ctx, imp.d, imp.scope, *line.Config)
	case imp.template && (!(defs && line.Record != nil) || at != imp.scope):
		imp.report.skip(line.Section, "template_only", 1)
	case !ok:
		imp.report.skip(line.Section, skipOtherUser, 1)
	case line.Record != nil && slices.Contains(spaceCaptured, line.Section):
		return imp.addClaim(ctx, at, line)
	case line.Record != nil && defs:
		imp.addDefinition(ctx, at, line)
	default:
		imp.addContent(ctx, at, line)
	}
	return nil
}

func (imp *spaceImporter) addClaim(ctx context.Context, at Scope, line spaceBundleLine) error {
	if at != imp.at {
		if err := imp.flush(ctx); err != nil {
			return err
		}
	}
	imp.at = at
	claim := spaceClaim(imp.m, line.Section, *line.Record)
	twin, err := imp.twin(ctx, at, claim)
	if err != nil {
		return err
	}
	if twin != nil {
		imp.report.Merged++
		if imp.approved && line.Record.Approved && twin.waits {
			imp.s.approveImported(ctx, imp.token, at, twin.id, &imp.report)
		}
		return nil
	}
	imp.claims = append(imp.claims, claim)
	imp.origin = append(imp.origin, line.Record.Approved)
	if len(imp.claims) >= spaceImportChunk {
		return imp.flush(ctx)
	}
	return nil
}

// spaceTwin is a memory, a candidate or an observation that a level holds already.
type spaceTwin struct {
	id, repo string
	occurred *RecallTimeWindow
	waits    bool // a candidate nobody decided yet
}

// spaceTwins are those of one level by kind and text.
type spaceTwins map[string][]spaceTwin

func spaceTwinKey(kind, text string) string {
	return ContentHash(restoredKind(kind) + "\n" + claimText(text))
}

// twin is what the level held before the import and says the same as the claim: a space takes its own export, or a
// copy of it, without a second one of each memory, also of those no import or conversation left a pointer for. One that
// counts in every repository covers one repository too. A bundle without dates matches any.
func (imp *spaceImporter) twin(ctx context.Context, at Scope, c CaptureClaim) (*spaceTwin, error) {
	level, ok := imp.twins[at]
	if !ok {
		level = spaceTwins{}
		for _, col := range spaceCaptured {
			err := eachCatalogRecord(ctx, imp.s.Repo, at, col, func(r Record) error {
				if why := spaceRecordSkip(col, r, time.Now()); why != "" && why != "privacy_excluded" && r.Status != memoryArchived {
					return nil // nobody has it any more; one that is private or put away is there
				}
				key := spaceTwinKey(r.Kind, r.Text)
				level[key] = append(level[key], spaceTwin{id: r.ID, repo: repoTag(r.Tags), occurred: r.Occurred, waits: col == "memory_candidates" && r.Status == "candidate"})
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
		if imp.twins == nil {
			imp.twins = map[Scope]spaceTwins{}
		}
		imp.twins[at] = level
	}
	for _, t := range level[spaceTwinKey(c.Kind, c.Text)] {
		if (t.repo == "" || t.repo == projectKey(c.Repo)) && (!c.dated || sameOccurred(t.occurred, c.occurred)) {
			return &t, nil
		}
	}
	return nil, nil
}

func sameOccurred(a, b *RecallTimeWindow) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.From.Equal(b.From) && a.To.Equal(b.To)
}

// addContent takes the lines that carry no record: files, documents, entities and history.
func (imp *spaceImporter) addContent(ctx context.Context, at Scope, line spaceBundleLine) {
	switch {
	case line.File != nil && slices.Contains(spaceFiles, line.Section):
		imp.addFile(ctx, line.Section, *line.File)
	case line.Document != nil && line.Section == spaceSectionDocuments:
		imp.addDocument(ctx, at, *line.Document)
	case line.Entity != nil && line.Section == spaceSectionEntities:
		imp.s.importSpaceEntity(ctx, imp.token, at, *line.Entity, &imp.report)
	case (line.Audit != nil || line.LLMRequest != nil) && slices.Contains(spaceHistory, line.Section):
		imp.addHistory(ctx, line)
	default:
		imp.report.skip(line.Section, "unknown_section", 1)
	}
}

func (imp *spaceImporter) flush(ctx context.Context) error {
	if len(imp.claims) == 0 {
		return nil
	}
	if err := imp.jobGone(ctx); err != nil {
		return err
	}
	if imp.chunks == nil {
		imp.chunks = map[Scope]int{}
	}
	before := imp.report.Candidates
	err := imp.s.importSpaceChunk(ctx, imp.token, imp.at, imp.m, imp.chunks[imp.at], imp.claims, imp.origin, imp.approved, &imp.report)
	if imp.at.UserID != "" && imp.at.UserID != imp.d.PrincipalID {
		imp.report.Others += imp.report.Candidates - before
	}
	imp.chunks[imp.at]++
	imp.claims, imp.origin = imp.claims[:0], imp.origin[:0]
	return err
}

// addHistory copies an audit row or model-call trace of a cloned space. An
// uploaded bundle's history is never written: its rows would be forgeable,
// so it is an archive to read, not to replay.
func (imp *spaceImporter) addHistory(ctx context.Context, line spaceBundleLine) {
	if !imp.history || imp.d.Role != roleHuman {
		imp.report.skip(line.Section, "history_archive_only", 1)
		return
	}
	now := time.Now().UTC()
	r := Record{ID: ID(), Scope: imp.scope, Status: "active", Revision: 1, UpdatedAt: now, CreatedBy: imp.d.PrincipalID, CreatedByType: imp.d.Role}
	if a := line.Audit; a != nil {
		r.Kind, r.CreatedAt, r.Target = "cloned:"+a.Action, a.CreatedAt, a.Target
		r.Audit = &AuditMetadata{RequestID: a.RequestID, Decision: a.Decision, ReasonCode: a.ReasonCode, Count: a.Count, Reason: "cloned from " + a.Actor}
	} else {
		req := line.LLMRequest.Request
		r.ID, r.Kind, r.Status, r.CreatedAt, r.LLMRequest = timeOrderedID(line.LLMRequest.CreatedAt.UnixMilli()), llmRequestKind, req.Status, line.LLMRequest.CreatedAt, &req
	}
	if err := imp.s.Repo.Insert(ctx, line.Section, r); err != nil {
		imp.report.skip(line.Section, captureErrorCode(err), 1)
		return
	}
	imp.report.Imported++
}
