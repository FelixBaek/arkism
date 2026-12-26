package memory

// Connectors sync a space with an outside service (a document store, a mail
// box) the way an upload would: every item goes through the same privacy and
// secret gates, becomes an extraction document, and its candidates wait for
// review. A connector is off until the space's owner connects it and turns its
// schedule on; the operator also has to configure the provider's OAuth app
// (ARKISM_<PROVIDER>_CLIENT_ID/_SECRET) and the redirect URL.
//
// Arkism is the OAuth client here. The provider's tokens are sealed with
// Service.ConnectorKey (AES-256-GCM, bound to the space and the provider) and
// never leave the server, never appear in a read and never reach a log.
//
// One record per provider and space (collection connectors) holds the settings,
// the sealed tokens, the provider's change cursor, the items already synced and
// those still to be read, so a later run only reads what changed, goes on where the
// last one stopped and can delete what the provider lost.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	colConnectors = "connectors"
	connectorKind = "connector"
	// connectorItemsMax bounds the items one connector remembers (and so syncs).
	connectorItemsMax = 2000
	// Interval bounds of a scheduled sync, in minutes.
	connectorIntervalDefault = 60
	connectorIntervalMin     = 15
	connectorIntervalMax     = 7 * 24 * 60
	connectorQueryMax        = 500
)

// Connector states.
const (
	connectorNotConnected = "not_connected"
	connectorConnected    = "connected"
	connectorNeedsAuth    = "needs_reauth"
	connectorError        = "error"
)

// ConnectorConfig is what a connector reads. Query and Labels filter a mail
// box (nothing is read without one of them); Folders limits a document store
// to some folders (empty reads everything the grant allows).
type ConnectorConfig struct {
	Query   string   `json:"query,omitempty" bson:"query,omitempty"`
	Labels  []string `json:"labels,omitempty" bson:"labels,omitempty"`
	Folders []string `json:"folders,omitempty" bson:"folders,omitempty"`
}

// ConnectorItem is one synced provider item: the document it became and the
// hash of the text last stored, so an unchanged item costs nothing.
type ConnectorItem struct {
	Document string    `json:"document" bson:"document"`
	Hash     string    `json:"hash" bson:"hash"`
	Modified time.Time `json:"modified" bson:"modified"`
}

// ConnectorRef is an item the provider listed whose text is not read, or not read to its end, yet.
type ConnectorRef struct {
	ID       string    `bson:"id"`
	Title    string    `bson:"title,omitempty"`
	URL      string    `bson:"url,omitempty"`
	MIME     string    `bson:"mime,omitempty"`
	Modified time.Time `bson:"modified,omitempty"`
	// Job goes on reading the text already stored for the item; Hash is that text's.
	Job  string `bson:"job,omitempty"`
	Hash string `bson:"hash,omitempty"`
	// Tries counts the failed tries, Reason is why the last one failed and After when the next may be.
	Tries  int       `bson:"tries,omitempty"`
	Reason string    `bson:"reason,omitempty"`
	After  time.Time `bson:"after,omitempty"`
}

// ConnectorStats counts what the last pass over the provider's changes did.
type ConnectorStats struct {
	Imported  int `json:"imported" bson:"imported"`
	Updated   int `json:"updated" bson:"updated"`
	Unchanged int `json:"unchanged" bson:"unchanged"`
	Removed   int `json:"removed" bson:"removed"`
	Skipped   int `json:"skipped" bson:"skipped"`
}

// Connector is the stored state (Record.Connector). The sealed token, the
// cursor and the item map are never shown.
type Connector struct {
	Provider    string                   `bson:"provider"`
	Enabled     bool                     `bson:"enabled"`
	Interval    int                      `bson:"interval"`
	Config      ConnectorConfig          `bson:"config"`
	State       string                   `bson:"state"`
	Account     string                   `bson:"account,omitempty"`
	Owner       string                   `bson:"owner"`
	SealedToken string                   `bson:"sealed_token,omitempty"`
	Items       map[string]ConnectorItem `bson:"items,omitempty"`
	// Cursor is where the next listing request reads from. Listing says that a listing is not over
	// yet, and Start is where it began. Open says that the last run only ran out of time.
	Cursor  string `bson:"cursor,omitempty"`
	Listing bool   `bson:"listing,omitempty"`
	Start   string `bson:"start,omitempty"`
	Open    bool   `bson:"open,omitempty"`
	// Queue holds the listed items still to be read, in the listed order. Failed counts the new
	// items that failed one after another.
	Queue  []ConnectorRef `bson:"queue,omitempty"`
	Failed int            `bson:"failed,omitempty"`
	// Pending are removed items whose document the last run could not delete (a worker run may not).
	Pending    []string       `bson:"pending,omitempty"`
	LastSyncAt *time.Time     `bson:"last_sync_at,omitempty"`
	NextSyncAt *time.Time     `bson:"next_sync_at,omitempty"`
	LastError  string         `bson:"last_error,omitempty"`
	Stats      ConnectorStats `bson:"stats"`
	// Skipped names the first items the last pass left out for good, and why.
	Skipped []ExtractSkip `bson:"skipped,omitempty"`
}

// clone is a copy a run may change while others read the stored one.
func (c *Connector) clone() Connector {
	out := *c
	out.Items, out.Queue, out.Pending, out.Skipped = maps.Clone(c.Items), slices.Clone(c.Queue), slices.Clone(c.Pending), slices.Clone(c.Skipped)
	if out.Items == nil {
		out.Items = map[string]ConnectorItem{}
	}
	return out
}

// readFrom takes over another state's place in the provider's changes; an empty one reads all of it again.
func (c *Connector) readFrom(o Connector) {
	c.Cursor, c.Listing, c.Start, c.Open, c.Queue, c.Failed = o.Cursor, o.Listing, o.Start, o.Open, o.Queue, o.Failed
}

// waiting counts the listed items no run has come to yet.
func (c *Connector) waiting() int {
	n := 0
	for _, ref := range c.Queue {
		if ref.Tries == 0 {
			n++
		}
	}
	return n
}

// unread says that the last run stopped before everything that changed was listed and tried.
func (c *Connector) unread() bool { return c.Listing || c.waiting() > 0 }

// next is the item to read now: one not tried yet, else one whose next try is due.
func (c *Connector) next(now time.Time) (ConnectorRef, bool) {
	due := -1
	for i, ref := range c.Queue {
		if ref.Tries == 0 {
			return ref, true
		}
		if due < 0 && !ref.After.After(now) {
			due = i
		}
	}
	if due < 0 {
		return ConnectorRef{}, false
	}
	return c.Queue[due], true
}

// put stores an item's new state in its place in the queue; drop takes the item out.
func (c *Connector) put(ref ConnectorRef) {
	if i := slices.IndexFunc(c.Queue, func(r ConnectorRef) bool { return r.ID == ref.ID }); i >= 0 {
		c.Queue[i] = ref
	}
}

func (c *Connector) drop(id string) {
	c.Queue = slices.DeleteFunc(c.Queue, func(r ConnectorRef) bool { return r.ID == id })
}

// wait puts the next try off: longer after each failure, at most a day.
func (ref *ConnectorRef) wait(reason string, now time.Time) {
	ref.After = now.Add(min(connectorRetryFirst<<min(ref.Tries, 7), connectorRetryMax))
	ref.Reason = reason
	ref.Tries++
}

// leftOut counts and names the items that are not stored: for good, or until another try.
func (c *Connector) leftOut() (int, []ExtractSkip) {
	n, list := c.Stats.Skipped, append([]ExtractSkip{}, c.Skipped...)
	for _, ref := range c.Queue {
		if ref.Tries == 0 {
			continue
		}
		if n++; len(list) < connectorSkipsMax {
			list = append(list, ExtractSkip{Locator: connectorTitle(ref.Title), Reason: ref.Reason})
		}
	}
	return n, list
}

// ConnectorView is a connector as the API shows it.
type ConnectorView struct {
	Provider  string          `json:"provider"`
	Available bool            `json:"available"`
	Enabled   bool            `json:"enabled"`
	Interval  int             `json:"interval_minutes"`
	Config    ConnectorConfig `json:"config"`
	State     string          `json:"state"`
	Account   string          `json:"account,omitempty"`
	Items     int             `json:"items"`
	Pending   int             `json:"pending_deletes"`
	// Running: a sync works on it right now. Waiting are the items it listed and has not read yet.
	Running     bool           `json:"running"`
	Waiting     int            `json:"waiting"`
	LastSyncAt  *time.Time     `json:"last_sync_at,omitempty"`
	NextSyncAt  *time.Time     `json:"next_sync_at,omitempty"`
	LastError   string         `json:"last_error,omitempty"`
	Stats       ConnectorStats `json:"stats"`
	Skipped     []ExtractSkip  `json:"skipped"`
	Revision    int64          `json:"revision"`
	UpdatedAt   *time.Time     `json:"updated_at,omitempty"`
	Description string         `json:"description"`
}

// ConnectorList is every known provider for a space, connected or not.
type ConnectorList struct {
	Items     []ConnectorView `json:"items"`
	Scheduled bool            `json:"scheduled"`
}

// ConnectorInput changes a connector's settings. Nil fields keep their value.
type ConnectorInput struct {
	Scope    Scope            `json:"scope"`
	Enabled  *bool            `json:"enabled,omitempty"`
	Interval *int             `json:"interval_minutes,omitempty"`
	Config   *ConnectorConfig `json:"config,omitempty"`
}

// ConnectorDisconnect forgets a connector's grant; RemoveDocuments also deletes what it synced.
type ConnectorDisconnect struct {
	Scope           Scope `json:"scope"`
	RemoveDocuments bool  `json:"remove_documents,omitempty"`
}

var (
	errConnectorUnknown      = errors.New("connector_unknown")
	errConnectorNotConnected = errors.New("connector_not_connected")
	// errConnectorNotConfigured: the operator has not set the provider's OAuth app or the redirect URL, or the server holds no sealing key.
	errConnectorNotConfigured = errors.New("connector_not_configured")
	// errConnectorRunning: another run of this connector works right now.
	errConnectorRunning = errors.New("connector_running")
)

// connectorID names a provider in a permission check. A space's own record adds the scope
// to it (scopedSingletonID); one stored before that keeps this id in its space.
func connectorID(provider string) string { return "connector-" + provider }

func connectorDoc(ctx context.Context, repo interface {
	Get(context.Context, string, Scope, string) (Record, error)
}, scope Scope, provider string) (Record, error) {
	return scopedSingletonDoc(ctx, repo, colConnectors, connectorID(provider), scope)
}

func (c *Connector) interval() time.Duration {
	if c.Interval < connectorIntervalMin {
		return connectorIntervalDefault * time.Minute
	}
	return time.Duration(c.Interval) * time.Minute
}

// due says that the schedule wants a run now.
func (c *Connector) due(now time.Time) bool {
	return c.Enabled && c.SealedToken != "" && c.NextSyncAt != nil && !c.NextSyncAt.After(now) && connectorProviders[c.Provider] != nil
}

func validConnectorText(v string, limit int) bool {
	return len(v) <= limit && utf8.ValidString(v) && !strings.ContainsRune(v, 0) && !containsSecret(v)
}

func validConnectorList(list []string) bool {
	return len(list) <= 20 && !slices.ContainsFunc(list, func(v string) bool {
		return strings.TrimSpace(v) == "" || !validConnectorText(v, 200)
	})
}

// validConnectorConfig checks the shape; each provider checks what it needs.
func validConnectorConfig(c ConnectorConfig) bool {
	return validConnectorText(c.Query, connectorQueryMax) && validConnectorList(c.Labels) && validConnectorList(c.Folders)
}

// connectorOwner is the space's owner: a person, and the scope's own user when the scope names one.
func (s *Service) connectorOwner(ctx context.Context, token string, scope Scope, provider string) (Decision, *connectorProvider, error) {
	p := connectorProviders[provider]
	if p == nil {
		return Decision{}, nil, errConnectorUnknown
	}
	if !validScope(scope) {
		return Decision{}, nil, ErrInvalid
	}
	d, err := s.authorize(ctx, token, "write:"+colConnectors, scope, connectorID(provider), "")
	if err != nil {
		return d, nil, err
	}
	if d.Role != roleHuman || scope.UserID != "" && scope.UserID != d.PrincipalID {
		return d, nil, ErrDenied
	}
	return d, p, nil
}

// connectorRecord reads the space's connector, or a fresh one (revision 0) when there is none yet.
func (s *Service) connectorRecord(ctx context.Context, tx Tx, scope Scope, provider string) (Record, error) {
	r, err := connectorDoc(ctx, tx, scope, provider)
	if errors.Is(err, ErrNotFound) {
		now := time.Now().UTC()
		return Record{ID: scopedSingletonID(connectorID(provider), scope), Scope: scope, Kind: connectorKind, Status: statusActive, CreatedAt: now, UpdatedAt: now,
			Connector: &Connector{Provider: provider, Interval: connectorIntervalDefault, State: connectorNotConnected}}, nil
	}
	if err != nil {
		return Record{}, err
	}
	if r.Connector == nil || r.Kind != connectorKind {
		return Record{}, ErrUnavailable
	}
	return r, nil
}

// keepConnector writes the record without an audit row: a run's lease and progress.
func keepConnector(ctx context.Context, tx Tx, r Record) (Record, error) {
	r.UpdatedAt = time.Now().UTC().Truncate(time.Millisecond)
	r.Revision++
	if r.Revision == 1 {
		return r, tx.Insert(ctx, colConnectors, r)
	}
	return r, tx.Replace(ctx, colConnectors, r, r.Revision-1)
}

// saveConnector writes the record and audits the action.
func saveConnector(ctx context.Context, tx Tx, r Record, actor, action string) (Record, error) {
	r, err := keepConnector(ctx, tx, r)
	if err != nil {
		return Record{}, err
	}
	return r, audit(ctx, tx, r.Scope, actor, action+":"+colConnectors, r.ID)
}

func (s *Service) connectorView(p *connectorProvider, r Record) ConnectorView {
	c := r.Connector
	v := ConnectorView{Provider: p.name, Available: s.connectorReady(p), Interval: connectorIntervalDefault, State: connectorNotConnected,
		Config: ConnectorConfig{Labels: []string{}, Folders: []string{}}, Skipped: []ExtractSkip{}, Description: p.description}
	if c == nil {
		return v
	}
	v.Enabled, v.Interval, v.State, v.Account, v.Items, v.Pending = c.Enabled, int(c.interval()/time.Minute), c.State, c.Account, len(c.Items), len(c.Pending)
	v.Config, v.LastSyncAt, v.NextSyncAt, v.LastError, v.Stats, v.Revision = c.Config, c.LastSyncAt, c.NextSyncAt, c.LastError, c.Stats, r.Revision
	v.Config.Labels, v.Config.Folders = cmpSlice(c.Config.Labels), cmpSlice(c.Config.Folders)
	v.Running, v.Waiting = connectorRunning(r), c.waiting()
	v.Stats.Skipped, v.Skipped = c.leftOut()
	at := r.UpdatedAt
	v.UpdatedAt = &at
	return v
}

func cmpSlice[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

// ListConnectors shows every known provider for the space and whether the operator configured it.
func (s *Service) ListConnectors(ctx context.Context, token string, scope Scope) (ConnectorList, error) {
	out := ConnectorList{Items: []ConnectorView{}, Scheduled: s.ConnectorSchedule}
	for _, name := range connectorProviderNames() {
		if _, _, err := s.connectorOwner(ctx, token, scope, name); err != nil {
			return ConnectorList{}, err
		}
		r, err := connectorDoc(ctx, s.Repo, scope, name)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return ConnectorList{}, err
		}
		out.Items = append(out.Items, s.connectorView(connectorProviders[name], r))
	}
	return out, nil
}

// GetConnector shows one connector.
func (s *Service) GetConnector(ctx context.Context, token string, scope Scope, provider string) (ConnectorView, error) {
	_, p, err := s.connectorOwner(ctx, token, scope, provider)
	if err != nil {
		return ConnectorView{}, err
	}
	r, err := connectorDoc(ctx, s.Repo, scope, provider)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return ConnectorView{}, err
	}
	return s.connectorView(p, r), nil
}

func validConnectorInput(p *connectorProvider, in ConnectorInput) bool {
	if in.Interval != nil && (*in.Interval < connectorIntervalMin || *in.Interval > connectorIntervalMax) {
		return false
	}
	return in.Config == nil || validConnectorConfig(*in.Config) && (p.validConfig == nil || p.validConfig(*in.Config))
}

// UpdateConnector changes a connector's schedule and what it reads. A schedule
// can only be turned on once the connector is connected.
func (s *Service) UpdateConnector(ctx context.Context, token, provider string, in ConnectorInput) (ConnectorView, error) {
	d, p, err := s.connectorOwner(ctx, token, in.Scope, provider)
	if err != nil {
		return ConnectorView{}, err
	}
	if !validConnectorInput(p, in) {
		return ConnectorView{}, ErrInvalid
	}
	var out Record
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		r, err := s.connectorRecord(ctx, tx, in.Scope, provider)
		if err != nil {
			return err
		}
		c := *r.Connector
		applyConnectorInput(&c, in)
		if c.Enabled && c.SealedToken == "" {
			return errConnectorNotConnected
		}
		if c.Enabled && c.NextSyncAt == nil {
			next := time.Now().UTC()
			c.NextSyncAt = &next
		}
		r.Connector, c.Owner = &c, cmpOr(c.Owner, d.PrincipalID)
		out, err = saveConnector(ctx, tx, r, d.PrincipalID, "update")
		return err
	})
	if err != nil {
		return ConnectorView{}, err
	}
	return s.connectorView(p, out), nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func applyConnectorInput(c *Connector, in ConnectorInput) {
	if in.Enabled != nil {
		c.Enabled = *in.Enabled
		if !c.Enabled {
			c.NextSyncAt = nil
		}
	}
	if in.Interval != nil {
		old := c.interval()
		c.Interval = *in.Interval
		// The run the old interval had set moves; one that is due or waits for a limit to pass stays.
		if c.NextSyncAt != nil && c.LastSyncAt != nil && c.NextSyncAt.Equal(c.LastSyncAt.Add(old)) {
			next := c.LastSyncAt.Add(c.interval())
			c.NextSyncAt = &next
		}
	}
	if in.Config != nil {
		if !c.Config.same(*in.Config) {
			c.readFrom(Connector{}) // a new filter reads from the start again; unchanged items still cost nothing
		}
		c.Config = *in.Config
	}
}

func (c ConnectorConfig) same(o ConnectorConfig) bool {
	return c.Query == o.Query && slices.Equal(c.Labels, o.Labels) && slices.Equal(c.Folders, o.Folders)
}
