package memory

// Handoff packets: a work checkpoint one agent leaves for the next one.
//
// A handoff is an ordinary row of work_checkpoints whose package carries a
// handoff block (to_agent, expires_at, state). create_handoff writes it with
// its own idempotency receipt and the same secret refusal as save_work;
// resume_handoff claims it with the checkpoint's revision CAS, so of two
// agents claiming the same packet exactly one wins and the other gets
// "already claimed". An open packet past expires_at reads as expired and
// cannot be claimed. save_work never writes or overwrites a handoff block.
//
// Like every checkpoint, a packet is data_only_untrusted: claiming it grants
// no approval, execution or deletion power.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	handoffIDPrefix = "handoff-"

	HandoffStateOpen    = "open"
	HandoffStateClaimed = "claimed"
	HandoffStateExpired = "expired"

	handoffDefaultTTLMinutes = 24 * 60
	handoffMaxTTLMinutes     = 7 * 24 * 60
	// handoffScanLimit bounds how many of the newest packets a claim without
	// an id looks through.
	handoffScanLimit = 50
	// handoffMaxLinks bounds active_files and linked_skill_ids.
	handoffMaxLinks = 50
	// handoffLabelMax bounds to_agent, from_agent and claimed_by.
	handoffLabelMax = 1024
	// handoffReceiptKey stands in for the checkpoint id in the create receipt
	// identity; it can never be a real checkpoint id (the pattern refuses ':').
	handoffReceiptKey = "handoff:create"
)

// WorkCheckpointHandoff is the handoff block of a checkpoint package.
// Stored state is open or claimed; expired is derived when it is read.
type WorkCheckpointHandoff struct {
	FromAgent      string     `json:"from_agent,omitempty" bson:"from_agent,omitempty"`
	ToAgent        string     `json:"to_agent,omitempty" bson:"to_agent,omitempty"`
	State          string     `json:"state" bson:"state"`
	ExpiresAt      time.Time  `json:"expires_at" bson:"expires_at"`
	ClaimedBy      string     `json:"claimed_by,omitempty" bson:"claimed_by,omitempty"`
	ClaimedAt      *time.Time `json:"claimed_at,omitempty" bson:"claimed_at,omitempty"`
	OpenIssues     []string   `json:"open_issues,omitempty" bson:"open_issues,omitempty"`
	ActiveFiles    []string   `json:"active_files,omitempty" bson:"active_files,omitempty"`
	LinkedSkillIDs []string   `json:"linked_skill_ids,omitempty" bson:"linked_skill_ids,omitempty"`
}

type HandoffCreateInput struct {
	Scope          Scope    `json:"scope"`
	EventID        string   `json:"event_id"`
	Summary        string   `json:"summary"`
	Title          string   `json:"title,omitempty"`
	Repository     string   `json:"repository,omitempty"`
	Decisions      []string `json:"decisions,omitempty"`
	OpenIssues     []string `json:"open_issues,omitempty"`
	ActiveFiles    []string `json:"active_files,omitempty"`
	LinkedSkillIDs []string `json:"linked_skill_ids,omitempty"`
	TTLMinutes     int      `json:"ttl_minutes,omitempty"`
	ToAgent        string   `json:"to_agent,omitempty"`
}

type HandoffCreateOutput struct {
	HandoffID string    `json:"handoff_id"`
	Revision  int64     `json:"revision"`
	State     string    `json:"state"`
	ExpiresAt time.Time `json:"expires_at"`
	Authority string    `json:"authority"`
}

// HandoffClaimInput claims one packet: the given id, or the newest open one
// meant for this agent (to_agent empty or equal to agent, else scope.agent_id).
type HandoffClaimInput struct {
	Scope     Scope  `json:"scope"`
	HandoffID string `json:"handoff_id,omitempty"`
	Agent     string `json:"agent,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

type HandoffClaimOutput struct {
	HandoffID string                `json:"handoff_id"`
	Revision  int64                 `json:"revision"`
	State     string                `json:"state"`
	Package   WorkCheckpointPackage `json:"package"`
	UpdatedAt time.Time             `json:"updated_at"`
	Authority string                `json:"authority"`
}

// HandoffStore is the optional repository extension that lists the newest
// handoff packets of one scope (id descending; ids start with the creation time).
type HandoffStore interface {
	HandoffRows(ctx context.Context, scope Scope, limit int) ([]Record, error)
}

func isHandoffID(id string) bool {
	return len(id) > len(handoffIDPrefix) && id[:len(handoffIDPrefix)] == handoffIDPrefix && workCheckpointIDPattern.MatchString(id)
}

// handoffID orders by creation time (13-digit Unix milliseconds) and is
// unique per principal and event.
func handoffID(now time.Time, principal, eventID string) string {
	return fmt.Sprintf("%s%013d-%s", handoffIDPrefix, now.UnixMilli(), ContentHash(principal + "\n" + eventID)[:16])
}

func validHandoffList(list []string, maxItems, maxLen int) bool {
	if len(list) > maxItems {
		return false
	}
	for _, s := range list {
		if !validWorkCheckpointString(s, maxLen) {
			return false
		}
	}
	return true
}

// validHandoffBlock checks a stored or new handoff block.
func validHandoffBlock(h *WorkCheckpointHandoff) bool {
	if h == nil {
		return true
	}
	stateOK := h.State == HandoffStateOpen || h.State == HandoffStateClaimed && h.ClaimedAt != nil && h.ClaimedBy != ""
	for _, s := range []string{h.FromAgent, h.ToAgent, h.ClaimedBy} {
		if s != "" && !validWorkCheckpointString(s, handoffLabelMax) {
			return false
		}
	}
	return stateOK && !h.ExpiresAt.IsZero() && storableTime(h.ExpiresAt) &&
		validHandoffList(h.OpenIssues, workCheckpointMaxArray, workCheckpointMaxString) &&
		validHandoffList(h.ActiveFiles, handoffMaxLinks, workCheckpointMaxString) &&
		validHandoffList(h.LinkedSkillIDs, handoffMaxLinks, 256)
}

// handoffStateAt is the state a reader sees: an open packet past its expiry is expired.
func handoffStateAt(h *WorkCheckpointHandoff, now time.Time) string {
	if h.State == HandoffStateOpen && !now.Before(h.ExpiresAt) {
		return HandoffStateExpired
	}
	return h.State
}

// withHandoffState returns a copy of the package whose handoff block shows
// the state at now; packages without a block come back unchanged.
func withHandoffState(p WorkCheckpointPackage, now time.Time) WorkCheckpointPackage {
	if p.Handoff == nil {
		return p
	}
	h := *p.Handoff
	h.State = handoffStateAt(&h, now)
	p.Handoff = &h
	return p
}

// handoffHolder names the claimant (or a lease holder): the authenticated
// principal, then the agent and session labels. Only the server builds it.
func handoffHolder(d Decision, agent, session string) string {
	return taskLeaseHolder(d.PrincipalID, agent, session)
}

// handoffPackage builds and validates the checkpoint package of a new packet.
func handoffPackage(in HandoffCreateInput, now time.Time) (WorkCheckpointPackage, error) {
	ttl := in.TTLMinutes
	if ttl == 0 {
		ttl = handoffDefaultTTLMinutes
	}
	if ttl < 1 || ttl > handoffMaxTTLMinutes {
		return WorkCheckpointPackage{}, invalidf("ttl_minutes: 1 to %d", handoffMaxTTLMinutes)
	}
	title, repository, origin := in.Title, in.Repository, in.Scope.AgentID
	if title == "" {
		title = "Handoff: " + strings.TrimSpace(runeCutString(in.Summary, 120))
	}
	if repository == "" {
		repository = in.Scope.ProjectID
	}
	if origin == "" {
		origin = "handoff"
	}
	pkg := WorkCheckpointPackage{Title: title, Goal: in.Summary, Repository: repository, Origin: origin,
		Status: workCheckpointStatusInProgress, Decisions: in.Decisions,
		Handoff: &WorkCheckpointHandoff{FromAgent: in.Scope.AgentID, ToAgent: in.ToAgent, State: HandoffStateOpen,
			ExpiresAt: now.Add(time.Duration(ttl) * time.Minute), OpenIssues: in.OpenIssues, ActiveFiles: in.ActiveFiles, LinkedSkillIDs: in.LinkedSkillIDs}}
	return validateWorkCheckpointPackage(pkg)
}

// handoffWriter authorizes a handoff write for human, service or agent
// principals and binds the actor for nested checks.
func (s *Service) handoffWriter(ctx context.Context, token string, scope Scope, id, text string) (context.Context, Decision, error) {
	d, err := s.authorize(ctx, token, "write:"+colWorkCheckpoints, scope, id, text)
	if err != nil {
		return ctx, Decision{}, err
	}
	if d.Role != roleHuman && d.Role != roleService && d.Role != roleAgent {
		return ctx, Decision{}, ErrDenied
	}
	return bindRequestActor(ctx, d), d, nil
}

// CreateHandoff stores a new open packet. The same event retried with the
// same request returns the packet it made; a different request is a conflict.
func (s *Service) CreateHandoff(ctx context.Context, token string, in HandoffCreateInput) (HandoffCreateOutput, error) {
	if s.Repo == nil {
		return HandoffCreateOutput{}, ErrUnavailable
	}
	if !validScope(in.Scope) || !workCheckpointIDPattern.MatchString(in.EventID) {
		return HandoffCreateOutput{}, ErrInvalid
	}
	if containsSecret(structuredText(in.Scope)) {
		return HandoffCreateOutput{}, ErrSecretDetected
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	pkg, err := handoffPackage(in, now)
	if err != nil {
		return HandoffCreateOutput{}, err
	}
	ctx, d, err := s.handoffWriter(ctx, token, in.Scope, "", structuredText(pkg))
	if err != nil {
		return HandoffCreateOutput{}, err
	}
	w := handoffCreation{in: in, pkg: pkg, actor: d, now: now, requestHash: ContentHash(structuredText(in)),
		receiptID: workCheckpointReceiptID(in.Scope, handoffReceiptKey, in.EventID, d.PrincipalID)}
	var out HandoffCreateOutput
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		var err error
		out, err = w.run(ctx, tx)
		return err
	})
	if err != nil {
		return HandoffCreateOutput{}, err
	}
	return out, nil
}

// handoffCreation is one create_handoff transaction's input.
type handoffCreation struct {
	in                     HandoffCreateInput
	pkg                    WorkCheckpointPackage
	actor                  Decision
	now                    time.Time
	requestHash, receiptID string
}

// run replays the event's packet, or inserts the packet, its receipt and the audit row.
func (w handoffCreation) run(ctx context.Context, tx Tx) (HandoffCreateOutput, error) {
	scope, d := w.in.Scope, w.actor
	if err := fenceWorkSubject(ctx, tx, scope); err != nil {
		return HandoffCreateOutput{}, err
	}
	previous, err := tx.Get(ctx, colWorkCheckpointReceipts, scope, w.receiptID)
	if err == nil {
		return replayedHandoff(ctx, tx, scope, previous, d.PrincipalID, w.requestHash)
	}
	if !errors.Is(err, ErrNotFound) {
		return HandoffCreateOutput{}, err
	}
	id := handoffID(w.now, d.PrincipalID, w.in.EventID)
	pkg := w.pkg
	record := Record{ID: id, Scope: scope, Kind: kindWorkCheckpoint, Status: statusActive, Revision: 1,
		CreatedAt: w.now, UpdatedAt: w.now, CreatedBy: d.PrincipalID, CreatedByType: d.Role,
		WorkCheckpoint: &WorkCheckpoint{Package: &pkg}}
	receipt := Record{ID: w.receiptID, Scope: scope, Kind: kindWorkCheckpointReceipt, Status: JobStatusDone, Revision: 1,
		CreatedAt: w.now, UpdatedAt: w.now, CreatedBy: d.PrincipalID, CreatedByType: d.Role,
		Target:         &Ref{Collection: colWorkCheckpoints, ID: id, Revision: 1},
		WorkCheckpoint: &WorkCheckpoint{RequestHash: w.requestHash, ReceiptTargetID: id, ReceiptRevision: 1}}
	if err := tx.Insert(ctx, colWorkCheckpoints, record); err != nil {
		return HandoffCreateOutput{}, err
	}
	if err := tx.Insert(ctx, colWorkCheckpointReceipts, receipt); err != nil {
		return HandoffCreateOutput{}, err
	}
	if err := audit(ctx, tx, scope, d.PrincipalID, "create:"+colWorkCheckpoints+":handoff", id); err != nil {
		return HandoffCreateOutput{}, err
	}
	return HandoffCreateOutput{HandoffID: id, Revision: 1, State: HandoffStateOpen, ExpiresAt: pkg.Handoff.ExpiresAt, Authority: AuthorityDataOnly}, nil
}

// replayedHandoff answers a retried create from its receipt and the packet it made.
func replayedHandoff(ctx context.Context, tx Tx, scope Scope, receipt Record, principal, requestHash string) (HandoffCreateOutput, error) {
	if !workCheckpointReceiptMatches(receipt, principal, requestHash) || !isHandoffID(receipt.WorkCheckpoint.ReceiptTargetID) {
		return HandoffCreateOutput{}, ErrConflict
	}
	current, err := tx.Get(ctx, colWorkCheckpoints, scope, receipt.WorkCheckpoint.ReceiptTargetID)
	if err != nil {
		return HandoffCreateOutput{}, err
	}
	if !isWorkCheckpoint(current) || current.WorkCheckpoint.Package.Handoff == nil || current.ContentErased {
		return HandoffCreateOutput{}, ErrConflict
	}
	h := current.WorkCheckpoint.Package.Handoff
	return HandoffCreateOutput{HandoffID: current.ID, Revision: receipt.WorkCheckpoint.ReceiptRevision,
		State: handoffStateAt(h, time.Now()), ExpiresAt: h.ExpiresAt, Authority: AuthorityDataOnly}, nil
}

// ClaimHandoff turns one open, unexpired packet into claimed with a revision
// CAS and returns it. A packet someone else already claimed answers 409
// "handoff already claimed"; an expired one answers 409 "handoff expired".
func (s *Service) ClaimHandoff(ctx context.Context, token string, in HandoffClaimInput) (HandoffClaimOutput, error) {
	if s.Repo == nil {
		return HandoffClaimOutput{}, ErrUnavailable
	}
	if !validHandoffClaim(in) {
		return HandoffClaimOutput{}, ErrInvalid
	}
	if _, _, err := s.handoffWriter(ctx, token, in.Scope, in.HandoffID, ""); err != nil {
		return HandoffClaimOutput{}, err
	}
	agent := in.Agent
	if agent == "" {
		agent = in.Scope.AgentID
	}
	scope, id, err := s.findHandoff(ctx, token, in, agent)
	if err != nil {
		return HandoffClaimOutput{}, err
	}
	ctx, d, err := s.handoffWriter(ctx, token, scope, id, "")
	if err != nil {
		return HandoffClaimOutput{}, err
	}
	claimant := handoffHolder(d, agent, in.SessionID)
	var out HandoffClaimOutput
	err = s.Repo.Transaction(ctx, func(ctx context.Context, tx Tx) error {
		var err error
		out, err = claimHandoffTx(ctx, tx, scope, id, agent, claimant, d.PrincipalID)
		return err
	})
	if err != nil {
		return HandoffClaimOutput{}, err
	}
	return out, nil
}

func validHandoffClaim(in HandoffClaimInput) bool {
	return validScope(in.Scope) && (in.HandoffID == "" || isHandoffID(in.HandoffID)) && validTaskLeaseLabel(in.Agent) && validTaskLeaseLabel(in.SessionID)
}

// claimHandoffTx claims packet id for claimant inside one transaction.
func claimHandoffTx(ctx context.Context, tx Tx, scope Scope, id, agent, claimant, principal string) (HandoffClaimOutput, error) {
	current, err := tx.Get(ctx, colWorkCheckpoints, scope, id)
	if err != nil {
		return HandoffClaimOutput{}, err
	}
	record, err := claimedHandoffRecord(current, agent, claimant, time.Now().UTC().Truncate(time.Millisecond))
	if err != nil {
		return HandoffClaimOutput{}, err
	}
	err = tx.Replace(ctx, colWorkCheckpoints, record, current.Revision)
	if errors.Is(err, ErrConflict) {
		return HandoffClaimOutput{}, reasonError{ErrConflict, "handoff already claimed"}
	}
	if err != nil {
		return HandoffClaimOutput{}, err
	}
	if err := audit(ctx, tx, scope, principal, "claim:"+colWorkCheckpoints+":handoff", id); err != nil {
		return HandoffClaimOutput{}, err
	}
	return HandoffClaimOutput{HandoffID: id, Revision: record.Revision, State: HandoffStateClaimed,
		Package: *record.WorkCheckpoint.Package, UpdatedAt: record.UpdatedAt, Authority: AuthorityDataOnly}, nil
}

// claimedHandoffRecord checks that current can be claimed by agent and
// returns it claimed by claimant at now, one revision later.
func claimedHandoffRecord(current Record, agent, claimant string, now time.Time) (Record, error) {
	if !isWorkCheckpoint(current) || !live(current) || current.ContentErased {
		return Record{}, ErrNotFound
	}
	h := current.WorkCheckpoint.Package.Handoff
	if h == nil {
		return Record{}, reasonError{ErrConflict, "this work checkpoint is not a handoff"}
	}
	switch handoffStateAt(h, now) {
	case HandoffStateClaimed:
		return Record{}, reasonError{ErrConflict, fmt.Sprintf("handoff already claimed by %s at %s; who claimed it reads it again with resume_work", h.ClaimedBy, h.ClaimedAt.UTC().Format(time.RFC3339))}
	case HandoffStateExpired:
		return Record{}, reasonError{ErrConflict, "handoff expired at " + h.ExpiresAt.UTC().Format(time.RFC3339)}
	}
	if h.ToAgent != "" && h.ToAgent != agent {
		return Record{}, reasonError{ErrDenied, "handoff is addressed to another agent"}
	}
	claimed := *h
	claimed.State, claimed.ClaimedBy, claimed.ClaimedAt = HandoffStateClaimed, claimant, &now
	pkg := *current.WorkCheckpoint.Package
	pkg.Handoff = &claimed
	record := current
	record.Revision = current.Revision + 1
	record.UpdatedAt = now
	record.WorkCheckpoint = &WorkCheckpoint{ArchiveMessages: current.WorkCheckpoint.ArchiveMessages, Package: &pkg}
	return record, nil
}

// findHandoff finds the packet to claim, the given one or the newest open one, wherever one of the user's
// agents left it.
func (s *Service) findHandoff(ctx context.Context, token string, in HandoffClaimInput, agent string) (Scope, string, error) {
	scopes, err := s.agentScopes(ctx, token, "write:"+colWorkCheckpoints, colWorkCheckpoints, in.Scope)
	if err != nil {
		return Scope{}, "", err
	}
	var at Scope
	var newest string
	var missing error
	for _, scope := range scopes {
		id := in.HandoffID
		if id == "" {
			id, err = s.newestOpenHandoff(ctx, scope, agent)
		} else {
			_, err = s.Repo.Get(ctx, colWorkCheckpoints, scope, id)
		}
		switch {
		case errors.Is(err, ErrNotFound):
			missing = err
		case err != nil:
			return Scope{}, "", err
		case id > newest: // ids start with the creation time
			at, newest = scope, id
		}
	}
	if newest == "" {
		return Scope{}, "", missing
	}
	return at, newest, nil
}

// newestOpenHandoff picks the newest open, unexpired packet meant for agent
// among the newest handoffScanLimit packets of the scope.
func (s *Service) newestOpenHandoff(ctx context.Context, scope Scope, agent string) (string, error) {
	store, ok := s.Repo.(HandoffStore)
	if !ok {
		return "", ErrUnavailable
	}
	rows, err := store.HandoffRows(ctx, scope, handoffScanLimit)
	if err != nil {
		return "", err
	}
	now := time.Now()
	for _, r := range rows {
		if !sameScope(r.Scope, scope) {
			return "", ErrUnavailable
		}
		if !isWorkCheckpoint(r) || !live(r) || r.ContentErased || r.WorkCheckpoint.Package.Handoff == nil {
			continue
		}
		h := r.WorkCheckpoint.Package.Handoff
		if handoffStateAt(h, now) == HandoffStateOpen && (h.ToAgent == "" || h.ToAgent == agent) {
			return r.ID, nil
		}
	}
	return "", reasonError{ErrNotFound, "no open handoff for this agent"}
}

// claimedHandoff reads the packet in.ID that this principal claimed from an agent with another name: it stays
// where that agent left it. The decision is the one for that scope.
func (s *Service) claimedHandoff(ctx context.Context, token string, in WorkCheckpointGetInput, d Decision) (Record, Decision, error) {
	scopes, err := s.agentScopes(ctx, token, "read:"+colWorkCheckpoints, colWorkCheckpoints, in.Scope)
	if err != nil {
		return Record{}, d, err
	}
	for _, at := range scopes[1:] {
		r, err := s.Repo.Get(ctx, colWorkCheckpoints, at, in.ID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return Record{}, d, err
		}
		if !isWorkCheckpoint(r) || r.WorkCheckpoint.Package.Handoff == nil {
			continue
		}
		// Only the principal of the holder counts: its session label is another one after a restart.
		if by, _, _ := strings.Cut(r.WorkCheckpoint.Package.Handoff.ClaimedBy, "|"); by == url.QueryEscape(d.PrincipalID) {
			d, err = s.authorize(ctx, token, "read:"+colWorkCheckpoints, at, in.ID, "")
			return r, d, err
		}
	}
	return Record{}, d, ErrNotFound
}

var _ HandoffStore = (*Postgres)(nil)

// HandoffRows reuses selectRecords, so the tenant fence stays in one place.
func (p *Postgres) HandoffRows(ctx context.Context, scope Scope, limit int) ([]Record, error) {
	if checkScope(scope) != nil || limit < 1 || limit > handoffScanLimit {
		return nil, ErrInvalid
	}
	return p.selectRecords(ctx, colWorkCheckpoints, scope, "status='active' AND id LIKE 'handoff-%'", nil, "id DESC", limit)
}

func handoffRoutes(mux routeRegistrar, s *Service) {
	mux.HandleFunc("POST /v1/handoffs/create", func(w http.ResponseWriter, r *http.Request) {
		var in HandoffCreateInput
		if !decodeLimit(w, r, &in, workCheckpointBodyLimit) {
			return
		}
		out, e := s.CreateHandoff(r.Context(), bearer(r), in)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/handoffs/claim", func(w http.ResponseWriter, r *http.Request) {
		var in HandoffClaimInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.ClaimHandoff(r.Context(), bearer(r), in)
		respond(w, out, e)
	})
}
