package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Every production registration goes through this narrow interface. Tests may
// still use a plain ServeMux to exercise an individual transport adapter.
type routeRegistrar interface {
	HandleFunc(string, func(http.ResponseWriter, *http.Request))
}

type routeScope uint8

const (
	routePublic routeScope = iota
	routeQuery
	// routeWorkspace is routeQuery for a call on a whole workspace: project_id may be left out, and is then a
	// project of that workspace in which the token holds the action.
	routeWorkspace
	routeJSON
	routeMultipart
	// routePath reads workspace and project from the {workspace}/{project} path
	// segments; a project written "@alias" is resolved to the space that owns it.
	routePath
	// routePrincipal takes the scope from the credential: an API key's space and user scope, or the one
	// space the token holds the action in (assistant_api.go). The request carries no scope.
	routePrincipal
)

// routePolicy is the coarse route permission. Service methods retain their
// payload, evidence, resource-state and secondary-action checks. A successful
// route check never grants those additional permissions or caches a decision.
type routePolicy struct {
	action string
	scope  routeScope
	limit  int64
	roles  []string
	// fileLimit replaces limit with the operator's per-file upload limit as base64.
	fileLimit bool
	// extDataLimit replaces limit with the request size the extension data value limit needs.
	extDataLimit bool
	// secret: the body or the answer carries a key, a token or a sign-in code as somebody typed it, which
	// need not look like a secret. ARKISM_AUDIT_BODIES keeps neither.
	secret bool
}

type authorizationMux struct {
	mux     *http.ServeMux
	service *Service
	// large holds the slots of large bodies, slow those of the ones that take longer than readLimit to arrive,
	// and paused those of the ones that wait for a slow one.
	large, slow, paused  *largeBodies
	largeWait, readLimit time.Duration
}

func newAuthorizationMux(s *Service) *authorizationMux {
	return &authorizationMux{mux: http.NewServeMux(), service: s, largeWait: largeBodyWait, readLimit: uploadIdle,
		large: newLargeBodies(largeBodySlots, largeBodyTokenSlots), slow: newLargeBodies(slowBodySlots, slowBodyTokenSlots),
		paused: newLargeBodies(pausedBodySlots, pausedBodyTokenSlots)}
}

func (m *authorizationMux) HandleFunc(pattern string, next func(http.ResponseWriter, *http.Request)) {
	policy, ok := httpRoutePolicies[pattern]
	if !ok || policy.scope != routePublic && policy.action == "" {
		panic("HTTP route has no explicit authorization policy: " + pattern)
	}
	m.mux.Handle(pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if policy.scope == routePublic {
			next(w, r)
			return
		}
		if bearer(r) == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="arkism"`)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"code": "authentication_required"})
			return
		}
		hold, err := m.admitLargeBody(r)
		if errors.Is(err, errLargeBodiesBusy) {
			respondLargeBodiesBusy(w)
			return
		}
		if err != nil {
			respond(w, nil, err)
			return
		}
		defer hold.done()
		actor, err := m.service.authorizeHTTPRoute(w, r, policy)
		if hold.refused() {
			respondLargeBodiesBusy(w)
			return
		}
		if err != nil {
			respond(w, nil, err)
			return
		}
		if c := publicClientFrom(r.Context()); c != nil && c.public && m.service.Public != nil && !m.service.Public.PublicPrincipal(actor.PrincipalID) {
			// Public mode: only API-key and OAuth principals act from the internet.
			respond(w, nil, ErrDenied)
			return
		}
		if m.service.CaptureRuntimeID != "" && runtimeBound(actor, policy.action, r) && r.Header.Get(captureRuntimeHeader) == "" {
			rejectCaptureRuntime(w)
			return
		}
		m.service.touchAPIKey(r.Context(), bearer(r), actor.PrincipalID)
		bound := &httpActor{principal: actor.PrincipalID, role: actor.Role, scope: actor.Scope}
		ctx := context.WithValue(r.Context(), httpActorKey{}, bound)
		// A service may intentionally filter an ordinary per-record denial. An
		// identity change is different: discard even a masked success response.
		response := &routeResponse{headers: make(http.Header), conn: w}
		next(response, r.WithContext(ctx))
		if hold.refused() {
			if response.status/100 != 2 {
				respondLargeBodiesBusy(w)
				return
			}
			// A good answer stands: it tells of the files that were stored before the cut.
			response.headers.Set("Content-Length", strconv.Itoa(response.body.Len())) // see uploadBody.drop
		}
		if bound.changed.Load() {
			respond(w, nil, ErrDenied)
			return
		}
		response.flush(w)
	}))
}

// runtimeBound: a write of the PC's own capture or reviewer, which names the runtime it comes from.
func runtimeBound(actor Decision, action string, r *http.Request) bool {
	return actor.PrincipalID == "pc-capture" && captureRuntimeWrite(r) ||
		actor.PrincipalID == "pc-reviewer" && (action == "review:memory_candidates" || action == "classify:memory_candidates")
}

func (m *authorizationMux) ServeHTTP(w http.ResponseWriter, r *http.Request) { m.mux.ServeHTTP(w, r) }
func (m *authorizationMux) Handler(r *http.Request) (http.Handler, string)   { return m.mux.Handler(r) }

type httpActorKey struct{}
type httpActor struct {
	principal, role string
	scope           Scope // the authorized scope; for routePrincipal, the one the credential holds
	changed         atomic.Bool
}

// Protected handlers return bounded JSON or artifact bytes, never an HTTP
// stream. Keep the response private until all nested policy checks finish.
type routeResponse struct {
	headers http.Header
	body    bytes.Buffer
	status  int
	conn    http.ResponseWriter // for the deadlines only; nothing is written to it before flush
}

// The deadlines reach the connection (http.ResponseController), so an authorized
// handler can give a long transfer more time.
func (w *routeResponse) SetReadDeadline(t time.Time) error {
	return http.NewResponseController(w.conn).SetReadDeadline(t)
}
func (w *routeResponse) SetWriteDeadline(t time.Time) error {
	return http.NewResponseController(w.conn).SetWriteDeadline(t)
}

func (w *routeResponse) Header() http.Header { return w.headers }
func (w *routeResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *routeResponse) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(p)
}
func (w *routeResponse) flush(dst http.ResponseWriter) {
	for name, values := range w.headers {
		dst.Header()[name] = values
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	dst.WriteHeader(w.status)
	_, _ = dst.Write(w.body.Bytes())
}

type httpPreflightKey struct{}

// routeBodyLimit swaps a route's fixed body cap for the configured one.
func (s *Service) routeBodyLimit(policy routePolicy) int64 {
	switch {
	case policy.fileLimit && policy.scope == routeMultipart:
		return s.batchRequestBytes()
	case policy.fileLimit:
		return s.Files.requestBytes()
	case policy.extDataLimit:
		return s.ExtData.requestBytes()
	}
	return policy.limit
}

func (s *Service) authorizeHTTPRoute(w http.ResponseWriter, r *http.Request, policy routePolicy) (Decision, error) {
	policy.limit = s.routeBodyLimit(policy)
	scope, input, err := policy.requestScope(w, r)
	if err != nil {
		return Decision{}, err
	}
	if scope, err = s.completeRouteScope(r, policy, scope); err != nil {
		return Decision{}, err
	}
	if policy.action == extensionActionTemplate {
		policy = s.extensionPolicy(r, input, policy)
	}
	actions, err := policy.requestActions(r, input)
	if err != nil {
		return Decision{}, err
	}
	// Code graph records belong to a project even when a caller supplies a user
	// scope. Match the service's normalization before asking for permission.
	if strings.HasPrefix(r.URL.Path, "/v1/code_graph/") {
		scope = projectScope(scope)
	}
	// Legacy source deletion enters the privacy-retention saga, which also
	// permits an explicitly granted service. Other generic deletes stay human.
	if policy.action == "delete:{collection}" && r.PathValue("collection") == "sources" {
		policy.roles = []string{roleHuman, roleService}
	}
	var actor Decision
	for _, action := range actions {
		ctx := context.WithValue(r.Context(), httpPreflightKey{}, true)
		d, err := s.authorize(ctx, bearer(r), action, scope, r.PathValue("id"), "")
		if err != nil {
			return Decision{}, err
		}
		if !decisionRoles[d.Role] || len(policy.roles) > 0 && !slices.Contains(policy.roles, d.Role) {
			return Decision{}, ErrDenied
		}
		if actor.PrincipalID != "" && (d.PrincipalID != actor.PrincipalID || d.Role != actor.Role) {
			return Decision{}, ErrDenied
		}
		actor = d
	}
	return actor, nil
}

// completeRouteScope fills in what a route lets the request leave open: the space behind an alias, and the scope or
// project of the credential.
func (s *Service) completeRouteScope(r *http.Request, policy routePolicy, scope Scope) (Scope, error) {
	switch {
	case policy.scope == routePath:
		return s.resolveSpace(r.Context(), scope)
	case policy.scope == routePrincipal:
		return s.principalScope(r.Context(), bearer(r), policy.action)
	case policy.scope == routeWorkspace && scope.ProjectID == "":
		project, err := s.workspaceProject(r.Context(), bearer(r), policy.action, scope.WorkspaceID)
		scope.ProjectID = project
		return scope, err
	}
	return scope, nil
}

// Scope is read from the same input as the endpoint, never an alternate query
// parameter on a JSON route. Buffered JSON is replayed byte-for-byte so existing
// strict decoding, trailing-data and per-route limits remain effective.
type routeInput struct {
	Scope  Scope `json:"scope"`
	Source struct {
		Scope Scope `json:"scope"`
	} `json:"source"`
	Purpose            string `json:"purpose"`
	Name               string `json:"name"`
	Kind               string `json:"kind"`
	Memories           []Ref  `json:"memories"`
	TargetType         string `json:"target_type"`
	RetentionPolicyRef string `json:"retention_policy_ref"`
	Skill              struct {
		Scope Scope `json:"scope"`
	} `json:"skill"`
}

func (policy routePolicy) requestScope(w http.ResponseWriter, r *http.Request) (Scope, routeInput, error) {
	if policy.scope == routeQuery || policy.scope == routeWorkspace {
		scope := scopeQuery(r)
		rule := scopeRule(scope)
		if policy.scope == routeWorkspace && scope.ProjectID == "" {
			rule = fieldRule{scopeName(scope.WorkspaceID), "workspace_id", "a required plain name"}
		}
		if err := checkFields(rule); err != nil {
			return Scope{}, routeInput{}, err
		}
		return scope, routeInput{}, nil
	}
	if policy.scope == routeMultipart {
		return readMultipartRouteScope(w, r, max(policy.limit, maxFileRequestBytes))
	}
	if policy.scope == routePrincipal {
		if policy.limit > 0 {
			r.Body = http.MaxBytesReader(w, r.Body, policy.limit)
		}
		return Scope{}, routeInput{}, nil
	}
	if policy.scope == routePath {
		scope := Scope{WorkspaceID: r.PathValue("workspace"), ProjectID: r.PathValue("project")}
		if !validScope(scope) {
			return Scope{}, routeInput{}, ErrInvalid
		}
		return scope, routeInput{}, nil
	}
	if policy.scope != routeJSON || policy.limit < 1 {
		return Scope{}, routeInput{}, ErrDenied
	}
	r.Body = http.MaxBytesReader(w, r.Body, policy.limit)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return Scope{}, routeInput{}, errBlobTooLarge
		}
		return Scope{}, routeInput{}, invalidf("body: could not be read to its end")
	}
	original := r.Body
	r.Body = &replayedBody{Reader: bytes.NewReader(data), original: original}
	if len(bytes.TrimSpace(data)) == 0 {
		return Scope{}, routeInput{}, invalidf("body: empty; this route takes a JSON object with scope")
	}
	var input routeInput
	if err := json.Unmarshal(data, &input); err != nil {
		return Scope{}, routeInput{}, invalidf("%s", decodeReason(err, policy.limit))
	}
	if r.URL.Path == "/v1/skills/propose" {
		input.Scope = input.Skill.Scope
	}
	if err := checkFields(scopeRule(input.Scope)); err != nil {
		return Scope{}, routeInput{}, err
	}
	if containsSecret(structuredText(input.Scope)) {
		return Scope{}, routeInput{}, ErrSecretDetected
	}
	return input.Scope, input, nil
}

type replayedBody struct {
	io.Reader
	original io.Closer
}

func (b *replayedBody) Close() error { return b.original.Close() }

func readMultipartRouteScope(w http.ResponseWriter, r *http.Request, limit int64) (Scope, routeInput, error) {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	original := r.Body
	var prefix bytes.Buffer
	r.Body = &replayedBody{Reader: io.TeeReader(original, &prefix), original: original}
	reader, err := r.MultipartReader()
	if err != nil {
		return Scope{}, routeInput{}, ErrInvalid
	}
	part, err := reader.NextRawPart()
	if err != nil || part.FormName() != "metadata" {
		return Scope{}, routeInput{}, ErrInvalid
	}
	metadata, err := filePartBytes(part, maxFileMetadataBytes)
	if err != nil {
		return Scope{}, routeInput{}, err
	}
	var input routeInput
	if json.Unmarshal(metadata, &input) != nil {
		return Scope{}, routeInput{}, ErrInvalid
	}
	if input.Source.Scope == (Scope{}) {
		input.Source.Scope = input.Scope // a batch upload names its scope at the top
	}
	if err := checkFields(scopeRule(input.Source.Scope)); err != nil {
		return Scope{}, routeInput{}, err
	}
	if containsSecret(structuredText(input.Source.Scope)) {
		return Scope{}, routeInput{}, ErrSecretDetected
	}
	// The multipart reader may have read ahead into the first file buffer. Keep
	// that prefix too, without reading or buffering the remaining file payload.
	r.Body = &replayedBody{Reader: io.MultiReader(bytes.NewReader(prefix.Bytes()), original), original: original}
	r.MultipartForm = nil // MultipartReader marks the request as already consumed.
	return input.Source.Scope, input, nil
}

func (policy routePolicy) requestActions(r *http.Request, input routeInput) ([]string, error) {
	action := policy.action
	if action == "{twin_action}" {
		action, err := twinClaimPermission(splitStatuses(r.URL.Query().Get("status")))
		if err != nil {
			return nil, err
		}
		return []string{action}, nil
	}
	if action == "transition:{conflict_collection}" {
		return conflictRouteActions(input.Memories)
	}
	collection, err := routeCollection(r, input, action)
	if err != nil {
		return nil, err
	}
	for _, template := range []string{"{collection}", "{input_collection}", "{digest_collection}", "{privacy_target}"} {
		action = strings.ReplaceAll(action, template, collection)
	}
	if !permissionPattern.MatchString(action) {
		return nil, ErrDenied
	}
	return []string{action}, nil
}

func routeCollection(r *http.Request, input routeInput, action string) (string, error) {
	if strings.Contains(action, "{digest_collection}") {
		kind := input.Kind
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			kind = r.URL.Query().Get("kind")
		}
		collection, ok := digestCollection(kind)
		if !ok {
			return "", errDigestKind
		}
		return collection, nil
	}
	if strings.Contains(action, "{privacy_target}") {
		if input.TargetType == "work_checkpoint" {
			return colWorkCheckpoints, nil
		}
		return "sources", nil
	}
	collection := ""
	if strings.Contains(action, "{collection}") {
		collection = r.PathValue("collection")
		if !knownCollection(collection) {
			return "", ErrInvalid
		}
	}
	if strings.Contains(action, "{input_collection}") {
		var ok bool
		collection, ok = searchCollection(input.Purpose)
		if !ok {
			return "", errSearchPurpose
		}
	}
	return collection, nil
}

func conflictRouteActions(refs []Ref) ([]string, error) {
	if len(refs) != 2 {
		return nil, invalidf("memories: exactly two are required")
	}
	var actions []string
	for _, ref := range refs {
		if ref.Collection != "memories" && ref.Collection != "memory_candidates" {
			return nil, invalidf("memories: collection must be memories or memory_candidates")
		}
		action := "transition:" + ref.Collection
		if !slices.Contains(actions, action) {
			actions = append(actions, action)
		}
	}
	return actions, nil
}
