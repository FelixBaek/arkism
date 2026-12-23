package memory

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type SourceListInput struct {
	Query         string     `json:"q,omitempty"`
	Scope         Scope      `json:"scope"`
	Kind          string     `json:"kind,omitempty"`
	OriginProduct string     `json:"origin_product,omitempty"`
	CollectedFrom *time.Time `json:"collected_from,omitempty"`
	CollectedTo   *time.Time `json:"collected_to,omitempty"`
	Limit         int        `json:"limit"`
	Cursor        string     `json:"cursor,omitempty"`
	// SourceRef, set by the server only, keeps the sources of one capture batch (reflect_reread.go).
	SourceRef string `json:"-"`
}
type SourceListItem struct {
	ID            string    `json:"id"`
	Scope         Scope     `json:"scope"`
	Kind          string    `json:"kind"`
	FirstLine     string    `json:"first_line"`
	OriginProduct string    `json:"origin_product"`
	CollectedAt   time.Time `json:"collected_at"`
	Sensitivity   string    `json:"sensitivity"`
}
type SourcePage struct {
	Items      []SourceListItem `json:"items"`
	NextCursor string           `json:"next_cursor"`
	Authority  string           `json:"authority"`
}

// keysetCursor is the opaque newest-first page position shared by the source
// and operator lists: a millisecond time, a row id and a hash of the filters.
// The JSON name "collected_at" is the wire form source cursors already used.
type keysetCursor struct {
	At      time.Time `json:"collected_at"`
	ID      string    `json:"id"`
	Binding string    `json:"binding"`
}

func sourceListBinding(in SourceListInput) string {
	in.Cursor, in.Limit = "", 0
	return ContentHash(structuredText(in))
}

// validSearchQuery bounds the words of a list or conversation search in characters, as the API
// description counts them: a byte bound left Korean a third of the room.
const searchQueryNeed = "at most 256 characters, not only spaces, no control characters and no secret"

func validSearchQuery(q string) bool {
	return utf8.ValidString(q) && utf8.RuneCountInString(q) <= 256
}
func normalizeSourceList(in SourceListInput) (SourceListInput, *keysetCursor, error) {
	if !validMemoryListQuery(in.Query) {
		return in, nil, invalidf("q: %s", searchQueryNeed)
	}
	in.Query = strings.TrimSpace(in.Query)
	if in.Limit == 0 {
		in.Limit = 20
	}
	if e := checkFields(scopeRule(in.Scope), noSecretRule("scope", structuredText(in.Scope)), rangeRule("limit", in.Limit, 1, 100),
		fieldRule{in.Kind == "" || validCreateKind("sources", in.Kind), "kind", "not a kind of source"},
		fieldRule{in.OriginProduct == "" || originProductPattern.MatchString(in.OriginProduct) && !containsSecret(in.OriginProduct), "origin_product", "not a product name"}); e != nil {
		return in, nil, e
	}
	if e := normalizeSourceListTimes(&in); e != nil {
		return in, nil, e
	}
	if in.Cursor == "" {
		return in, nil, nil
	}
	after, e := decodeKeysetCursor(in.Cursor, sourceListBinding(in))
	if e != nil {
		return in, nil, e
	}
	return in, after, nil
}
func normalizeSourceListTimes(in *SourceListInput) error {
	for _, field := range []**time.Time{&in.CollectedFrom, &in.CollectedTo} {
		if *field != nil {
			at := (**field).UTC().Truncate(time.Millisecond)
			if at.IsZero() || at.Year() < 1 || at.Year() > 9999 {
				return invalidf("collected_from, collected_to: must be in the years 1 to 9999")
			}
			*field = &at
		}
	}
	if in.CollectedFrom != nil && in.CollectedTo != nil && !in.CollectedFrom.Before(*in.CollectedTo) {
		return invalidf("collected_from: must be before collected_to")
	}
	return nil
}
func decodeKeysetCursor(raw, binding string) (*keysetCursor, error) {
	if len(raw) > 2048 || strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return nil, errPageCursor
	}
	data, e := base64.RawURLEncoding.Strict().DecodeString(raw)
	if e != nil {
		return nil, errPageCursor
	}
	var after keysetCursor
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	var extra any
	if dec.Decode(&after) != nil || dec.Decode(&extra) != io.EOF || after.Binding != binding || after.ID == "" || len(after.ID) > 256 || strings.IndexFunc(after.ID, unicode.IsControl) >= 0 || containsSecret(after.ID) || after.At.IsZero() || !after.At.Equal(after.At.Truncate(time.Millisecond)) {
		return nil, errPageCursor
	}
	return &after, nil
}
func encodeKeysetCursor(at time.Time, id, binding string) (string, error) {
	data, e := json.Marshal(keysetCursor{at.UTC(), id, binding})
	return base64.RawURLEncoding.EncodeToString(data), e
}
func encodeSourceCursor(in SourceListInput, r Record) (string, error) {
	return encodeKeysetCursor(*r.CollectedAt, r.ID, sourceListBinding(in))
}
func sourceListItem(r Record) SourceListItem {
	text := []rune(r.Text)
	if len(text) > 160 {
		text = text[:160]
	}
	line, _, _ := strings.Cut(string(text), "\n")
	return SourceListItem{r.ID, r.Scope, r.Kind, strings.TrimSuffix(line, "\r"), r.OriginProduct, r.CollectedAt.UTC(), r.Sensitivity}
}
func (s *Service) ListSources(ctx context.Context, token string, in SourceListInput) (SourcePage, error) {
	in, _, e := normalizeSourceList(in)
	if e != nil {
		return SourcePage{}, e
	}
	actor, e := s.authorize(ctx, token, "read:sources", in.Scope, "", in.Query)
	if e != nil {
		return SourcePage{}, e
	}
	if s.Repo == nil {
		return SourcePage{}, ErrUnavailable
	}
	rows, e := s.scanSourceList(ctx, token, in, actor)
	if e != nil {
		return SourcePage{}, e
	}
	e = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		for _, r := range rows {
			current, err := tx.Get(ctx, "sources", in.Scope, r.ID)
			if err != nil {
				return err
			}
			if !live(current) || current.Revision != r.Revision || current.CollectedAt == nil || sourceListItem(current) != sourceListItem(r) || !strings.Contains(current.Text, in.Query) {
				return ErrConflict
			}
			if err = tx.FenceSource(ctx, in.Scope, r.ID); err != nil {
				return err
			}
		}
		return audit(ctx, tx, in.Scope, actor.PrincipalID, "read:sources:list", "")
	})
	if e != nil {
		return SourcePage{}, e
	}
	out := SourcePage{Items: []SourceListItem{}, Authority: "data_only_untrusted"}
	if len(rows) > in.Limit {
		rows = rows[:in.Limit]
		last := rows[len(rows)-1]
		var err error
		out.NextCursor, err = encodeSourceCursor(in, last)
		if err != nil {
			return SourcePage{}, ErrUnavailable
		}
	}
	for _, r := range rows {
		out.Items = append(out.Items, sourceListItem(r))
	}
	return out, nil
}

func (s *Service) scanSourceList(ctx context.Context, token string, in SourceListInput, actor Decision) ([]Record, error) {
	var rows []Record
	scan := in
	read := s.itemAuthorizer(ctx, token, "read:sources", in.Scope)
	for {
		if ctx.Err() != nil {
			return nil, ErrUnavailable
		}
		batch, err := s.Repo.ListSources(ctx, scan)
		if err != nil {
			return nil, err
		}
		if len(batch) > in.Limit+1 {
			return nil, ErrUnavailable
		}
		for _, r := range batch {
			if r.Scope != in.Scope || r.CollectedAt == nil || r.CollectedAt.IsZero() || !live(r) {
				return nil, ErrConflict
			}
			d, err := read(r.ID, structuredText(sourceListItem(r)))
			// Search must not expose denied body matches through a 403-vs-200 oracle.
			if in.Query != "" && errors.Is(err, ErrDenied) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if d.PrincipalID != actor.PrincipalID || d.Role != actor.Role {
				return nil, ErrDenied
			}
			rows = append(rows, r)
			if len(rows) == in.Limit+1 {
				break
			}
		}
		if in.Query == "" || len(rows) == in.Limit+1 || len(batch) < in.Limit+1 {
			break
		}
		// shortcut: scan matching batches until the authorized page is full; the request deadline bounds policy/scan cost.
		scan.Cursor, err = encodeSourceCursor(in, batch[len(batch)-1])
		if err != nil {
			return nil, ErrUnavailable
		}
	}
	return rows, nil
}

// shortcut: literal substring may scan source bodies; add a source index after measuring real-volume latency.

func parseSourceListQuery(raw string) (SourceListInput, error) {
	var in SourceListInput
	q, e := queryParams(raw, "workspace_id", "project_id", "user_id", "agent_id", "kind", "origin_product", "collected_from", "collected_to", "limit", "cursor", "q")
	if e != nil {
		return in, e
	}
	if q.Has("q") && strings.TrimSpace(q.Get("q")) == "" {
		return in, invalidf("q: empty; leave it out instead")
	}
	in = SourceListInput{Query: q.Get("q"), Scope: Scope{WorkspaceID: q.Get("workspace_id"), ProjectID: q.Get("project_id"), UserID: q.Get("user_id"), AgentID: q.Get("agent_id")}, Kind: q.Get("kind"), OriginProduct: q.Get("origin_product"), Cursor: q.Get("cursor"), Limit: 20}
	if values, ok := q["limit"]; ok {
		in.Limit, e = strconv.Atoi(values[0])
		if e != nil || in.Limit < 1 {
			return in, checkFields(rangeRule("limit", 0, 1, 100))
		}
	}
	for _, field := range []struct {
		key    string
		target **time.Time
	}{{"collected_from", &in.CollectedFrom}, {"collected_to", &in.CollectedTo}} {
		if value, ok := q[field.key]; ok {
			at, e := time.Parse(time.RFC3339Nano, value[0])
			if e != nil {
				return in, invalidf("%s: must be a time such as 2026-01-02T15:04:05Z", field.key)
			}
			*field.target = &at
		}
	}
	return in, nil
}
