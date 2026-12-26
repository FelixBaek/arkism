package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/httpguard"
)

const headerContentType = "Content-Type"

type requestWorkKey struct{}

// WithRequestWork retains outer request work and the mux work inside its timeout
// separately. A timeout may end the response while the actual operation (including
// deferred cleanup) is still running. A nil wrapper keeps ordinary behavior.
func WithRequestWork(handler http.Handler, wrap func(http.Handler) http.Handler) http.Handler {
	if wrap == nil {
		return handler
	}
	return wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), requestWorkKey{}, wrap)
		handler.ServeHTTP(w, r.WithContext(ctx))
	}))
}

func requestWork(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wrap, ok := r.Context().Value(requestWorkKey{}).(func(http.Handler) http.Handler); ok {
			wrap(handler).ServeHTTP(w, r)
			return
		}
		handler.ServeHTTP(w, r)
	})
}

func Handler(s *Service) http.Handler { return handler(s, 45*time.Second) }

func handler(s *Service, timeout time.Duration) http.Handler {
	return handlerMode(s, timeout, false)
}

func handlerMode(s *Service, timeout time.Duration, recovery bool) http.Handler {
	stats := &requestMetrics{}
	lastRequestStats.Store(stats)
	mux := newAuthorizationMux(s)
	mux.readLimit = min(timeout, uploadIdle)
	registerHandoffsCoreHTTP(mux, s, stats)
	registerHealthCoreHTTP(mux, s, stats)
	registerWebuiCoreHTTP(mux, s, stats)
	registerCapabilitiesCoreHTTP(mux, s, stats)
	registerSourcesCoreHTTP(mux, s, stats)
	registerDeletionsCoreHTTP(mux, s, stats)
	registerPrivacyCoreHTTP(mux, s, stats)
	registerEvaluationsCoreHTTP(mux, s, stats)
	registerExecutionTracesCoreHTTP(mux, s, stats)
	registerLearningCoreHTTP(mux, s, stats)
	registerRunsCoreHTTP(mux, s, stats)
	registerReviewCoreHTTP(mux, s, stats)
	registerMemoryUsageCoreHTTP(mux, s, stats)
	registerRecallsCoreHTTP(mux, s, stats)
	registerMemoryCoreHTTP(mux, s, stats)
	registerMemoryreachsuggestionsCoreHTTP(mux, s, stats)
	registerMaintenanceProposalsCoreHTTP(mux, s, stats)
	registerDreamRunsCoreHTTP(mux, s)
	registerUndoActivationHTTP(mux, s)
	registerProfileHTTP(mux, s)
	registerSkillsCoreHTTP(mux, s, stats)
	registerSkilltrialsCoreHTTP(mux, s, stats)
	registerSkilltrialoutcomesCoreHTTP(mux, s, stats)
	registerTwinCoreHTTP(mux, s, stats)
	registerTacitCoreHTTP(mux, s, stats)
	registerReflectionsCoreHTTP(mux, s, stats)
	registerObservationsCoreHTTP(mux, s, stats)
	registerImprovementsCoreHTTP(mux, s, stats)
	registerContextCoreHTTP(mux, s, stats)
	registerSearchCoreHTTP(mux, s, stats)
	registerCaptureCoreHTTP(mux, s, stats)
	registerRecordsCoreHTTP(mux, s, recovery)
	registerReflectCoreHTTP(mux, s, stats)
	registerFileextractCoreHTTP(mux, s, stats)
	registerDocs2CoreHTTP(mux, s, stats)
	registerDocs3CoreHTTP(mux, s, stats)
	registerFilesCoreHTTP(mux, s, stats)
	registerEntitiesCoreHTTP(mux, s, stats)
	registerOpsCoreHTTP(mux, s, stats)
	registerWebhooksCoreHTTP(mux, s, stats)
	registerConnectorsCoreHTTP(mux, s)
	registerSpacesCoreHTTP(mux, s, stats)
	registerExtensionsCoreHTTP(mux, s)
	registerCausalCoreHTTP(mux, s, stats)
	registerReflectModelsCoreHTTP(mux, s)
	catalogQueryRoutes(mux, s)
	s.registerKnowledgeHTTP(mux)
	googleLoginRoutes(mux, s)
	oidcLoginRoutes(mux, s)
	oauthRoutes(mux, s)
	apiKeyRoutes(mux, s)
	assistantRoutes(mux, s)
	agentToolsRoutes(mux, s)
	crewRoutes(mux, s)
	contextPinRoutes(mux, s)
	mergeProposalRoutes(mux, s)
	decisionRoutes(mux, s)
	retrievalTraceRoutes(mux, s)
	secretRedactionRoutes(mux, s)
	handoffRoutes(mux, s)
	taskLeaseRoutes(mux, s)
	syncRoutes(mux, s)
	crewRunRoutes(mux, s)
	crewAssistRoutes(mux, s)
	crewMeetingRoutes(mux, s)
	crewUsageRoutes(mux, s)
	crewAgentCallRoutes(mux, s)
	discordRoutes(mux, s)
	messengerRoutes(mux, s)
	skillUsageRoutes(mux, s)
	skillToolRoutes(mux, s)
	skillCanaryRoutes(mux, s)
	skillReviewQueueRoutes(mux, s)
	skillRouteLogRoutes(mux, s)
	codeReviewRoutes(mux, s)
	codeGraphRoutes(mux, s)
	providersRoutes(mux, s)
	routingRoutes(mux, s)
	usageRoutes(mux, s)
	sessionManageRoutes(mux, s)
	usageSessionFindRoutes(mux, s)
	registerKnowledgeRetrievalHTTP(mux, s)
	sessionArchiveRoutes(mux, s)
	workCheckpointRoutes(mux, s)
	sessionMessageRoutes(mux, s)
	collaborationRoutes(mux, s)
	digestRoutes(mux, s)
	registerWikiHTTP(mux, s)
	registerMemwikiCoreHTTP(mux, s, stats)
	modelBudgetRoutes(mux, s)
	modelTransferRoutes(mux, s)
	skillTrialStatusRoutes(mux, s)
	skillWatchRoutes(mux, s)
	skillGitopsRoutes(mux, s)
	modelInputRoutes(mux, s)
	memoryOutcomeRoutes(mux, s)
	memoryOutcomeReadRoutes(mux, s)
	memoryOutcomeComparisonRoutes(mux, s)
	memorySignalRoutes(mux, s)
	candidateEvidenceRoutes(mux, s)
	memoryReviewDueRoutes(mux, s)
	memoryRestoreRoutes(mux, s)
	memoryConfirmRoutes(mux, s)
	memoryManagementRoutes(mux, s)
	memoryGraphRoutes(mux, s)

	downloadGate := make(chan struct{}, 1)
	// The screens live in the Arkism desktop app (desktop/); the server is API only.
	// shortcut: one upload per handler bounds memory; raise concurrency only
	// with a measured memory budget and unchanged full-payload policy checks.
	for _, col := range []string{"sources", "memories", "memory_candidates"} {
		mux.HandleFunc("POST /v1/"+col+"/{id}/deletion/retry", func(w http.ResponseWriter, r *http.Request) {
			var in RetrySourceDeletionInput
			if !decode(w, r, &in) {
				return
			}
			out, e := s.retryDeletion(r.Context(), bearer(r), col, r.PathValue("id"), in)
			respond(w, out, e)
		})
		mux.HandleFunc("GET /v1/"+col+"/{id}/deletion", func(w http.ResponseWriter, r *http.Request) {
			scope, e := parseSourceTraceQuery(r.URL.RawQuery)
			if e != nil {
				respond(w, nil, e)
				return
			}
			out, e := s.deletionStatus(r.Context(), bearer(r), col, scope, r.PathValue("id"))
			respond(w, out, e)
		})
	}
	for _, action := range []string{"apply", "rollback"} {
		mux.HandleFunc("POST /v1/skills/{id}/"+action, func(w http.ResponseWriter, r *http.Request) {
			var in ChangeInput
			if !decode(w, r, &in) {
				return
			}
			v, e := s.ApplySkill(r.Context(), bearer(r), r.PathValue("id"), in, action == "rollback")
			respond(w, v, e)
		})
	}
	work := requestWork(mux)
	timed := http.TimeoutHandler(work, timeout, requestTimeoutBody)
	return s.publicGuard(mux, httpguard.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		if pattern == "POST /v1/sources/ingest" {
			// Set before TimeoutHandler wraps the writer. Keep the deadline on
			// timeout so a blocked body read cannot outlive the upload gate forever.
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(min(timeout, 15*time.Second)))
		}
		recorded := &statusWriter{ResponseWriter: w}
		w = recorded
		started := time.Now()
		requestID := ID()
		w.Header().Set("X-Request-ID", requestID)
		if ids := r.Header.Values(captureRuntimeHeader); len(ids) != 0 &&
			(len(ids) != 1 || !sourceHashPattern.MatchString(ids[0]) || ids[0] != s.CaptureRuntimeID) {
			rejectCaptureRuntime(w)
			return
		}
		r = r.WithContext(ContextWithPostgresToken(withAuditRequest(context.WithValue(r.Context(), auditRequestKey{}, requestID), r, pattern, started), bearer(r)))
		var capture *auditCapture
		if s.AuditBodies && !httpRoutePolicies[pattern].secret {
			r, capture = captureAuditBody(r)
			recorded.tee = &capture.response
		}
		r, sp := startServerSpan(r, pattern)
		stats.inFlight.Add(1)
		defer func() {
			stats.inFlight.Add(-1)
			status := recorded.status
			if status == 0 {
				status = http.StatusOK
			}
			sp.endHTTP(status)
			if capture != nil {
				s.auditResponse(r.Context(), capture, status)
			}
			stats.observe(pattern, status, time.Since(started))
			slog.Info("memory request", "status", status, "request_id", requestID, "method", r.Method, "route", pattern, "duration_ms", time.Since(started).Milliseconds())
		}()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if err := s.Extensions.beforeRequest(r); err != nil {
			respond(w, nil, err)
			return
		}

		if !recovery && r.URL.Path != "/healthz" && r.URL.Path != "/livez" {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			err := s.CheckRestorePublication(ctx)
			cancel()
			if err != nil {
				w.Header().Set("Cache-Control", "no-store")
				respond(w, nil, ErrUnavailable)
				return
			}
		}
		if pattern == "GET /v1/sources/{id}/artifacts/{artifact_id}" {
			// shortcut: one download through the actual flush bounds memory.
			// Raise concurrency only after measuring the 200 MiB buffers.
			select {
			case downloadGate <- struct{}{}:
				defer func() { <-downloadGate }()
			default:
				respond(w, nil, ErrUnavailable)
				return
			}
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(min(timeout+5*time.Second, 50*time.Second)))
		}
		limit, long := timeout, longSpaceTransfer(pattern, r)
		if long {
			limit = spaceJobTimeout
		}
		r, slow := s.slowUpload(r, timeout)
		switch {
		case slow:
			serveUpload(w, r, work, limit)
		case long:
			serveSpaceTransfer(work, w, r)
		default:
			timed.ServeHTTP(w, r)
		}
	})))
}

// publicGuard wraps the handler in public mode (public_mode.go); otherwise it returns it unchanged.
func (s *Service) publicGuard(mux *authorizationMux, next http.Handler) http.Handler {
	if s.Public == nil {
		return next
	}
	return s.Public.Wrap(next, func(r *http.Request) (string, bool) {
		_, pattern := mux.Handler(r)
		policy, ok := httpRoutePolicies[pattern]
		return pattern, ok && policy.scope == routePublic
	})
}

func bearer(r *http.Request) string {
	v := r.Header.Get("Authorization")
	if !strings.HasPrefix(v, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(v, "Bearer "))
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeLimit(w, r, v, 256<<10)
}

// decodeLimit is decode with a body cap other than the default 256 KiB.
func decodeLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		respond(w, nil, invalidf("%s", decodeReason(e, limit)))
		return false
	}
	if d.Decode(new(any)) != io.EOF {
		respond(w, nil, invalidf("body: more than one JSON value"))
		return false
	}
	return true
}

// decodeReason names the field a request body got wrong without echoing Go type names. It leaves out
// a time that was sent, and a field or map key that looks like a secret: a key may be pasted anywhere.
func decodeReason(e error, limit int64) string {
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	var tooBig *http.MaxBytesError
	var badTime *time.ParseError
	const unknown = "json: unknown field "
	switch {
	case errors.As(e, &badTime):
		return "body: a time field is not an RFC 3339 time such as 2026-01-02T15:04:05Z"
	case errors.As(e, &tooBig):
		return fmt.Sprintf("body: larger than %d bytes", limit)
	case errors.As(e, &typ):
		field := typ.Field
		if field == "" || containsSecret(field) {
			field = "body"
		}
		return fmt.Sprintf("%s: wrong JSON type, got %s", field, typ.Value)
	case errors.As(e, &syntax):
		return fmt.Sprintf("body: malformed JSON at offset %d", syntax.Offset)
	case errors.Is(e, io.EOF):
		return "body: empty"
	case errors.Is(e, io.ErrUnexpectedEOF):
		return "body: JSON ends early"
	case strings.HasPrefix(e.Error(), unknown):
		name := strings.TrimPrefix(e.Error(), unknown)
		if containsSecret(name) {
			name = "whose name looks like a password or key"
		}
		return "body: unknown field " + name
	}
	return "body: not valid JSON for this request"
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set(headerContentType, "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func respond(w http.ResponseWriter, v any, e error) {
	if e == nil {
		writeJSON(w, 200, v)
		return
	}
	code, status := errorResponse(e)
	if errors.Is(e, errExtBusy) {
		w.Header().Set("Retry-After", extRetryAfter)
	}
	body := map[string]string{"code": code}
	var why reasonError
	if errors.As(e, &why) {
		body["detail"] = why.detail
	} else if errors.As(e, new(rlsRefusal)) {
		body["detail"] = rowPolicyDetail
	} else if status == http.StatusBadRequest {
		body["detail"] = invalidRequestDetail // no 400 goes out without a message
	}
	writeJSON(w, status, body)
}

// rowPolicyDetail is the 403 message for a write the row policies refused.
const rowPolicyDetail = "the database row policy refused a write this call needs (a read writes an audit row): the token's principal lacks db:read or db:write in this space; register it again with memory-principal, which adds both (guide/principal-tokens.md)"

// invalidRequestDetail is the 400 message when the check that failed names no field.
const invalidRequestDetail = "the request does not match this endpoint's schema (a field is missing, out of range or not allowed here); see api/openapi.yaml"

func flowErrorResponse(e error) (string, int) {
	var flowLimit flowLimitError
	if errors.As(e, &flowLimit) {
		return flowLimit.Error(), 409
	}
	if errors.Is(e, errGenerationReceiptMissing) {
		return "generation_receipt_missing", http.StatusConflict
	}
	if errors.Is(e, ErrUndoWindowClosed) {
		return "undo_window_closed", http.StatusConflict
	}
	return "", 0
}

// featureErrorResponse maps the errors of features with their own codes (flows, imports, spaces, connectors).
func featureErrorResponse(e error) (string, int) {
	if code, status := flowErrorResponse(e); status != 0 {
		return code, status
	}
	if errors.Is(e, errURLFetch) {
		return "url_fetch_failed", 502
	}
	if errors.Is(e, errUnsupportedEncoding) {
		return "unsupported_encoding", http.StatusUnsupportedMediaType
	}
	if errors.Is(e, errExtBusy) {
		return errExtBusy.Error(), http.StatusTooManyRequests
	}
	if errors.Is(e, errUploadTimeout) {
		return "upload_timeout", http.StatusRequestTimeout
	}
	if errors.Is(e, errLargeBodiesBusy) {
		return "too_many_large_requests", http.StatusServiceUnavailable
	}
	if errors.Is(e, ErrSkillIDTaken) {
		return "skill_id_taken", http.StatusConflict
	}
	if errors.Is(e, ErrAgentHostOutdated) {
		return "agent_host_outdated", http.StatusConflict
	}
	if errors.Is(e, errSpaceTooLarge) {
		return "space_too_large", http.StatusConflict
	}
	if errors.Is(e, errSpaceSealed) {
		return "space_sealed", http.StatusServiceUnavailable
	}
	return connectorErrorResponse(e)
}

func errorResponse(e error) (string, int) {
	if code, status := featureErrorResponse(e); status != 0 {
		return code, status
	}
	code, status := "dependency_unavailable", 503
	switch {
	case errors.Is(e, errBlobTooLarge):
		code, status = "payload_too_large", 413
	case errors.Is(e, errBlobDigestMismatch):
		code, status = "digest_mismatch", 422
	case errors.Is(e, ErrSecretDetected):
		code, status = "secret_detected", 422
	case errors.Is(e, ErrDefenseBlocked):
		code, status = "defense_blocked", 422
	case errors.Is(e, ErrExtractionDisabled):
		code, status = "extraction_disabled", 409
	case errors.Is(e, errUnsupportedFormat):
		code, status = "unsupported_media_type", http.StatusUnsupportedMediaType
	case errors.Is(e, errPDFNoText):
		code, status = "no_extractable_text", 422
	case errors.Is(e, ErrModelNotConfigured):
		code, status = "model_not_configured", 503
	case errors.Is(e, errModelAnswer):
		code, status = "invalid_model_output", 502
	case errors.Is(e, ErrSemanticLaneDown):
		code, status = "semantic_lane_unavailable", 503
	case errors.Is(e, ErrInvalid):
		code, status = "invalid_request", 400
	case errors.Is(e, ErrDenied), errors.As(e, new(rlsRefusal)): // a row the database policy refused
		code, status = "access_denied", 403
	case errors.Is(e, ErrNotFound):
		code, status = "not_found", 404
	case errors.Is(e, ErrModelBudget):
		return e.Error(), http.StatusTooManyRequests
	case errors.Is(e, ErrDynamicsQueueFull):
		code, status = "dynamics_queue_full", http.StatusTooManyRequests
	case errors.Is(e, ErrCandidateQuota):
		code, status = "candidate_daily_limit", 429
	case errors.Is(e, ErrHandleTaken):
		code, status = "handle_taken", 409
	case errors.Is(e, ErrConflict):
		code, status = "revision_conflict", 409
	}
	return code, status
}

// The API is non-streaming; Unwrap keeps ResponseController support available.
type statusWriter struct {
	http.ResponseWriter
	status int
	tee    *auditBody // ARKISM_AUDIT_BODIES: the first bytes of a JSON response
}

func (w *statusWriter) WriteHeader(status int) {
	if status >= 100 && status < 200 {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.tee != nil {
		if media, _, _ := mime.ParseMediaType(w.Header().Get("Content-Type")); media == "application/json" {
			_, _ = w.tee.Write(b)
		}
	}
	return w.ResponseWriter.Write(b)
}
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
