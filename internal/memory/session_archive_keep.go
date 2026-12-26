package memory

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"
)

// Keeping the conversation of a memory (contract):
//
//   - While an active memory cites a conversation, its text is not expired. A memory cites it through a
//     source that names one of its messages or its session, or through its own session: tag.
//   - Nothing is marked when a memory is saved. When a text comes due (archiveKeepRenew before its time) one
//     lookup over the space tells which of the due ones are cited; those get archiveKeepLease more and
//     KeptAt. The worker does it hourly and the expiry job before it deletes, so either alone is enough.
//   - A kept text whose memory is gone gets the normal period from the time that is noticed, a day at most
//     after the memory went.
//   - The owner's switch (SessionArchiveSettings.KeepForMemories, on unless turned off) covers a workspace
//     and project. Deleting a session, erasing content and a privacy quarantine never ask about memories.
//   - A text that expired before may come back from the agent's own log (LostSessionArchives): only the
//     header it had, only while a memory cites it, never one a person deleted.

const (
	archiveKeepLease = 3 * 24 * time.Hour
	archiveKeepRenew = 2 * 24 * time.Hour // a server that stood still this long still keeps the text
	archiveKeepMax   = 2000               // headers one worker run looks at

	sessionArchiveLostMax    = 50  // conversations one answer names
	sessionArchiveLostScan   = 200 // expired headers one answer looks at
	sessionArchiveDevicesMax = 8
)

// archiveCitations are the archive ids and session keys (sessionKey) of one space that an active memory cites.
type archiveCitations struct{ archives, sessions map[string]bool }

func (c archiveCitations) has(h Record) bool {
	return c.archives[h.ID] || c.sessions[sessionKey(h.SessionArchive.SessionID)]
}

// archiveCitationStore is the optional repository query behind it.
type archiveCitationStore interface {
	ArchiveCitations(ctx context.Context, scope Scope, archives, sessions []string, now time.Time) (archiveCitations, error)
	// ArchivesToKeep lists, across scopes, live headers whose time is near.
	ArchivesToKeep(ctx context.Context, before time.Time, limit int) ([]Record, error)
	LostArchives(ctx context.Context, scope Scope, devices []string, after string, limit int) ([]Record, error)
}

// ArchiveCitations reads the memories and sources of one user's space once each, whatever agent saved them.
func (p *Postgres) ArchiveCitations(ctx context.Context, scope Scope, archives, sessions []string, now time.Time) (archiveCitations, error) {
	out := archiveCitations{archives: map[string]bool{}, sessions: map[string]bool{}}
	if checkScope(scope) != nil {
		return out, ErrInvalid
	}
	// Each stored document is read once (doc #> '{}'); a document that repeats a field is not decompressed again.
	rows, err := p.q().Query(ctx, `WITH m AS MATERIALIZED (
 SELECT CASE WHEN jsonb_typeof(d->'sources')='array' THEN d->'sources' END AS sources, CASE WHEN jsonb_typeof(d->'tags')='array' THEN d->'tags' END AS tags FROM (SELECT doc #> '{}' AS d FROM memory_records
  WHERE collection='memories' AND workspace_id=$1 AND project_id=$2 AND user_id=$3 AND status='active' OFFSET 0) r
 WHERE NOT COALESCE((d->>'privacy_quarantined')::boolean,false) AND NOT COALESCE((d->>'content_erased')::boolean,false)
  AND COALESCE((d->'expires_at'->>'$date')::timestamptz > $6,true)
), s AS MATERIALIZED (
 SELECT id, CASE WHEN jsonb_typeof(d->'archive_messages')='array' THEN d->'archive_messages' END AS messages, d->'source_conversation'->>'session_id' AS session FROM (SELECT id, doc #> '{}' AS d FROM memory_records
  WHERE collection='sources' AND workspace_id=$1 AND project_id=$2 AND user_id=$3 AND status='active'
  AND id IN (SELECT x->>'source_id' FROM m, jsonb_array_elements(m.sources) x) OFFSET 0) r
)
SELECT 'archive', x->>'archive_id' FROM s, jsonb_array_elements(s.messages) x WHERE x->>'archive_id'=ANY($4)
UNION SELECT 'session', session FROM s WHERE session=ANY($5) OR substring(session from $7)=ANY($5)
UNION SELECT 'session', substr(t,9) FROM m, jsonb_array_elements_text(m.tags) t WHERE t LIKE 'session:%' AND (substr(t,9)=ANY($5) OR substring(substr(t,9) from $7)=ANY($5))`,
		scope.WorkspaceID, scope.ProjectID, scope.UserID, archives, sessions, now, conversationUUID.String())
	if err != nil {
		return out, pgErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind, id string
		if err := rows.Scan(&kind, &id); err != nil {
			return out, ErrUnavailable
		}
		if kind == "archive" {
			out.archives[id] = true
		} else {
			out.sessions[sessionKey(id)] = true
		}
	}
	return out, pgErr(rows.Err())
}

// ArchivesToKeep reads the headers without their text. The latest come first: where no job expires them,
// texts whose time is long over must not fill the list.
func (p *Postgres) ArchivesToKeep(ctx context.Context, before time.Time, limit int) ([]Record, error) {
	rows, err := p.q().Query(ctx, `SELECT jsonb_build_object('_id',d->'_id','scope',d->'scope','kind',d->'kind','status',d->'status','revision',d->'revision',
'created_at',d->'created_at','updated_at',d->'updated_at','expires_at',d->'expires_at','session_archive',(d->'session_archive')-'chunks')::text
FROM (SELECT id, doc #> '{}' AS d FROM memory_records WHERE collection='session_archives' AND status='active' AND `+sessionArchiveUnrestrictedSQL+` OFFSET 0) r
WHERE (d->'expires_at'->>'$date')::timestamptz <= $1 ORDER BY (d->'expires_at'->>'$date')::timestamptz DESC,id LIMIT $2`, before, limit)
	if err != nil {
		return nil, pgErr(err)
	}
	return lightRecords(rows)
}

func (p *Postgres) LostArchives(ctx context.Context, scope Scope, devices []string, after string, limit int) ([]Record, error) {
	if checkScope(scope) != nil || limit < 1 || limit > sessionArchiveLostScan+1 {
		return nil, ErrInvalid
	}
	return p.selectRecords(ctx, colSessionArchives, scope, sessionArchiveUnrestrictedSQL+` AND status='expired' AND id>$6 AND doc->'session_archive'->>'device'=ANY($7)`,
		[]any{after, devices}, "id ASC", limit)
}

// citedArchives tells which of the headers, all of one user's space, an active memory cites. A store
// without the query reads the space's lists.
func (s *Service) citedArchives(ctx context.Context, scope Scope, headers []Record, now time.Time) (archiveCitations, error) {
	var archives, sessions []string
	for _, h := range headers {
		archives, sessions = append(archives, h.ID), append(sessions, sessionKey(h.SessionArchive.SessionID))
	}
	out := archiveCitations{archives: map[string]bool{}, sessions: map[string]bool{}}
	if len(headers) == 0 {
		return out, nil
	}
	if q, ok := s.Repo.(archiveCitationStore); ok {
		return q.ArchiveCitations(ctx, scope, archives, sortedUnique(sessions), now)
	}
	memories, err := s.Repo.ListRecords(ctx, scope, colMemories, 1000)
	if err != nil {
		return out, err
	}
	for _, m := range memories {
		if !liveAt(m, now) || m.ContentErased {
			continue
		}
		for _, t := range m.Tags {
			if id, ok := cutSessionTag(t); ok {
				out.sessions[sessionKey(id)] = true
			}
		}
		for _, ref := range m.Sources {
			src, err := s.Repo.Get(ctx, "sources", scope, ref.SourceID)
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return out, err
			}
			if src.Conversation != nil {
				out.sessions[sessionKey(src.Conversation.SessionID)] = true
			}
			for _, message := range src.ArchiveMessages {
				out.archives[message.ArchiveID] = true
			}
		}
	}
	return out, nil
}

// keepCitedArchives decides for due headers of one space which stay: it renews the cited ones, starts the
// normal period again for those kept until now, and returns the rest, which no memory keeps.
func (s *Service) keepCitedArchives(ctx context.Context, scope Scope, headers []Record, principal string, now time.Time) (over []Record, renewed int, err error) {
	if len(headers) == 0 {
		return nil, 0, nil
	}
	var settings SessionArchiveSettings
	if err = s.sessionArchiveTransaction(ctx, func(ctx context.Context, tx Tx) error {
		var e error
		settings, e = sessionArchiveSettings(ctx, tx, scope)
		return e
	}); err != nil {
		return nil, 0, err
	}
	var cited archiveCitations
	if settings.KeepForMemories {
		if cited, err = s.citedArchives(ctx, scope, headers, now); err != nil {
			return nil, 0, err
		}
	}
	for _, h := range headers {
		keep := cited.has(h)
		if !keep && h.SessionArchive.KeptAt == nil {
			over = append(over, h)
			continue
		}
		err := s.sessionArchiveTransaction(ctx, func(ctx context.Context, tx Tx) error {
			return renewKeptArchive(ctx, tx, h, keep, time.Duration(settings.Days)*24*time.Hour, principal, now)
		})
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
			continue // used, grown or deleted meanwhile: the next run looks again
		}
		if err != nil {
			return nil, renewed, err
		}
		renewed++
	}
	return over, renewed, nil
}

func renewKeptArchive(ctx context.Context, tx Tx, seen Record, keep bool, period time.Duration, principal string, now time.Time) error {
	r, err := tx.Get(ctx, colSessionArchives, seen.Scope, seen.ID)
	if err != nil {
		return err
	}
	if r.Revision != seen.Revision || !isSessionArchiveHeader(r) || r.Status != statusActive || r.PrivacyQuarantined || r.ContentErased {
		return ErrConflict
	}
	metadata, expires, action := *r.SessionArchive, now.Add(archiveKeepLease), ""
	switch {
	case !keep:
		metadata.KeptAt, expires, action = nil, now.Add(period), "release:"
	case metadata.KeptAt == nil:
		metadata.KeptAt, action = &now, "keep:"
	}
	previous := r.Revision
	r.SessionArchive, r.ExpiresAt, r.Revision, r.UpdatedAt = &metadata, &expires, previous+1, now
	if err := tx.Replace(ctx, colSessionArchives, r, previous); err != nil {
		return err
	}
	if action == "" {
		return nil // one more lease of a text that is kept already: not worth an audit row a day
	}
	return audit(ctx, tx, r.Scope, principal, action+colSessionArchives, r.ID)
}

// KeepCitedArchives renews, as the worker, the texts near their time that an active memory cites. It
// returns how many it renewed. The texts whose time is over are left to the expiry job.
func (s *Service) KeepCitedArchives(ctx context.Context) (int, error) {
	lister, ok := s.Repo.(archiveCitationStore)
	if !ok {
		return 0, nil
	}
	now := s.sessionArchiveNow()
	rows, err := lister.ArchivesToKeep(ctx, now.Add(archiveKeepRenew), archiveKeepMax)
	if err != nil {
		return 0, err
	}
	spaces := map[Scope][]Record{}
	for _, r := range rows {
		if isSessionArchiveHeader(r) {
			space := r.Scope
			space.AgentID = "" // the citations are looked up for all agents of the space
			spaces[space] = append(spaces[space], r)
		}
	}
	n := 0
	var failed error
	for space, headers := range spaces {
		_, renewed, err := s.keepCitedArchives(ctx, space, headers, "worker:archive-keep", now)
		n += renewed
		failed = cmp.Or(failed, err)
	}
	return n, failed
}

// SessionArchiveLostInput asks a host's question: which expired conversations of these devices does a
// memory still cite? The host looks for their logs on its own disk.
type SessionArchiveLostInput struct {
	Scope   Scope    `json:"scope"`
	Devices []string `json:"devices"`
	After   string   `json:"after,omitempty"`
}

// SessionArchiveLostItem names one conversation; the host recognises its log by id and session.
type SessionArchiveLostItem struct {
	ID         string    `json:"id"`
	SessionID  string    `json:"session_id"`
	Device     string    `json:"device"`
	Origin     string    `json:"origin"`
	Format     string    `json:"format"`
	ObservedAt time.Time `json:"observed_at"`
}

type SessionArchiveLostOutput struct {
	Items []SessionArchiveLostItem `json:"items"`
	Next  string                   `json:"next_cursor,omitempty"`
}

// LostSessionArchives lists the expired conversations that may come back. A session a person deleted, an
// erased or quarantined one and one no memory cites are never in it.
func (s *Service) LostSessionArchives(ctx context.Context, token string, in SessionArchiveLostInput) (SessionArchiveLostOutput, error) {
	out := SessionArchiveLostOutput{Items: []SessionArchiveLostItem{}}
	if s.Repo == nil {
		return out, ErrUnavailable
	}
	if !validScope(in.Scope) || len(in.Devices) == 0 || len(in.Devices) > sessionArchiveDevicesMax ||
		slices.ContainsFunc(in.Devices, func(d string) bool { return !validRunLabel(d, 256) }) || in.After != "" && !sourceHashPattern.MatchString(in.After) {
		return out, invalidf("devices: 1 to %d device names; after: a next_cursor", sessionArchiveDevicesMax)
	}
	d, err := s.authorize(ctx, token, "write:"+colSessionArchives, in.Scope, "", "")
	if err != nil {
		return out, err
	}
	if d.Role != roleHuman && d.Role != roleService {
		return out, ErrDenied
	}
	rows, err := s.lostArchiveRows(ctx, in)
	if err != nil {
		return out, err
	}
	more := len(rows) > sessionArchiveLostScan
	rows = rows[:min(len(rows), sessionArchiveLostScan)]
	allowed, err := s.restorableArchives(ctx, in.Scope, rows)
	if err != nil {
		return out, err
	}
	for i, r := range rows {
		if len(out.Items) == sessionArchiveLostMax {
			out.Next = rows[i-1].ID
			return out, nil
		}
		if a := r.SessionArchive; allowed[r.ID] {
			out.Items = append(out.Items, SessionArchiveLostItem{ID: r.ID, SessionID: a.SessionID, Device: a.Device, Origin: a.Origin, Format: a.Format, ObservedAt: a.ObservedAt})
		}
	}
	if more {
		out.Next = rows[len(rows)-1].ID
	}
	return out, nil
}

func (s *Service) lostArchiveRows(ctx context.Context, in SessionArchiveLostInput) ([]Record, error) {
	if q, ok := s.Repo.(archiveCitationStore); ok {
		return q.LostArchives(ctx, in.Scope, in.Devices, in.After, sessionArchiveLostScan+1)
	}
	rows, err := s.Repo.ListRecords(ctx, in.Scope, colSessionArchives, 1000)
	rows = slices.DeleteFunc(rows, func(r Record) bool {
		return !isSessionArchiveHeader(r) || r.Status != sessionArchiveStateExpired || r.ID <= in.After || !slices.Contains(in.Devices, r.SessionArchive.Device)
	})
	slices.SortFunc(rows, func(a, b Record) int { return cmp.Compare(a.ID, b.ID) })
	return rows, err
}

// restorableArchives tells which of the expired headers of one space may get their text back.
func (s *Service) restorableArchives(ctx context.Context, scope Scope, rows []Record) (map[string]bool, error) {
	out := map[string]bool{}
	rows = slices.DeleteFunc(slices.Clone(rows), func(r Record) bool {
		return !isSessionArchiveHeader(r) || r.ContentErased || r.PrivacyQuarantined
	})
	if len(rows) == 0 {
		return out, nil
	}
	var settings SessionArchiveSettings
	err := s.sessionArchiveTransaction(ctx, func(ctx context.Context, tx Tx) error {
		var e error
		settings, e = sessionArchiveSettings(ctx, tx, scope)
		return e
	})
	if err != nil || !settings.KeepForMemories {
		return out, err
	}
	cited, err := s.citedArchives(ctx, scope, rows, s.sessionArchiveNow())
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		a := r.SessionArchive
		if cited.has(r) && !s.usageSessionDeleted(ctx, scope, usageSessionID(UsageSession{Device: a.Device, Agent: a.Origin, SessionID: a.SessionID})) {
			out[r.ID] = true
		}
	}
	return out, nil
}

// mayRestoreArchive answers for a commit that asks to restore its header, before the transaction that would.
func (s *Service) mayRestoreArchive(ctx context.Context, in SessionArchiveCommitInput) (bool, error) {
	if !in.Restore {
		return false, nil
	}
	header, err := s.Repo.Get(ctx, colSessionArchives, in.Scope, in.ID)
	if err != nil {
		return false, err
	}
	allowed, err := s.restorableArchives(ctx, in.Scope, []Record{header})
	return allowed[in.ID], err
}

// restoreSessionArchive gives an expired header its text back. CommitSessionArchive asked restorableArchives
// before the transaction and checked the identity of the log.
func (s *Service) restoreSessionArchive(ctx context.Context, tx Tx, in SessionArchiveCommitInput, d Decision, header Record, restorable bool, now, observed time.Time) (SessionArchiveCommitOutput, error) {
	old := header.SessionArchive
	if !restorable || header.PrivacyQuarantined || observed.Before(old.ObservedAt) {
		return SessionArchiveCommitOutput{}, ErrConflict
	}
	manifest, err := s.verifySessionArchiveChunks(ctx, tx, in.Scope, in.ID, in.Chunks, in.SHA256)
	if err != nil {
		return SessionArchiveCommitOutput{}, err
	}
	metadata, expires, previous := *old, now.Add(archiveKeepLease), header.Revision
	metadata.ObservedAt, metadata.Chunks, metadata.SHA256, metadata.KeptAt = observed, manifest, in.SHA256, &now
	metadata.describe(in.SessionArchiveAbout, observed)
	header.SessionArchive, header.Text, header.Status = &metadata, in.Text, statusActive
	header.ExpiresAt, header.Revision, header.UpdatedAt = &expires, previous+1, now
	if err := tx.Replace(ctx, colSessionArchives, header, previous); err != nil {
		return SessionArchiveCommitOutput{}, err
	}
	if err := deleteSessionArchiveChunks(ctx, tx, in.Scope, in.ID, staleArchiveChunks(old.Chunks, manifest)); err != nil {
		return SessionArchiveCommitOutput{}, err
	}
	if err := audit(ctx, tx, in.Scope, d.PrincipalID, "restore:"+colSessionArchives, in.ID); err != nil {
		return SessionArchiveCommitOutput{}, err
	}
	return sessionArchiveCommitOutput(header, sessionArchiveStateActive), nil
}

func sessionArchiveKeepRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("POST /v1/session-archives/lost", func(w http.ResponseWriter, r *http.Request) {
		var in SessionArchiveLostInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.LostSessionArchives(r.Context(), bearer(r), in)
		respond(w, out, e)
	})
}
