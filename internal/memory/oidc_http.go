package memory

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/FelixBaek/arkism/internal/httpguard"
)

var errSignInOff = errors.New("sign-in not configured")

// Audit event kinds for person sign-in.
const (
	auditSignIn       = "auth:sign_in"
	auditSignInDenied = "auth:sign_in_denied"
)

// personSignIn is the provider /v1/auth/oidc serves: the generic one, else the
// Google preset so an app can move to the new routes before the server does.
func (s *Service) personSignIn() *OIDCLogin {
	if s.OIDCLogin != nil {
		return s.OIDCLogin
	}
	return s.GoogleLogin
}

func signInOff(w http.ResponseWriter) {
	respond(w, nil, errors.Join(ErrNotFound, errSignInOff))
}

func rateLimited(w http.ResponseWriter, l *httpguard.Limiter) bool {
	if l.Allow() {
		return false
	}
	w.Header().Set("Retry-After", "6")
	writeJSON(w, http.StatusTooManyRequests, map[string]string{"code": "rate_limited"})
	return true
}

func googleLoginRoutes(mux routeRegistrar, s *Service) {
	attempts := httpguard.NewLimiter(10, 6*time.Second)
	mux.HandleFunc("GET /v1/auth/google", func(w http.ResponseWriter, r *http.Request) {
		if s.GoogleLogin == nil {
			signInOff(w)
			return
		}
		respond(w, map[string]string{"client_id": s.GoogleLogin.ClientID}, nil)
	})
	mux.HandleFunc("POST /v1/auth/google", func(w http.ResponseWriter, r *http.Request) {
		if s.GoogleLogin == nil {
			signInOff(w)
			return
		}
		if rateLimited(w, attempts) {
			return
		}
		var in GoogleLoginInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.GoogleLogin.Login(r.Context(), in)
		s.recordSignIn(r.Context(), s.GoogleLogin, OIDCSignIn{Token: out.Token, Email: out.Email, Role: RoleMember}, e)
		respond(w, out, e)
	})
}

func oidcLoginRoutes(mux routeRegistrar, s *Service) {
	attempts := httpguard.NewLimiter(20, 3*time.Second)
	mux.HandleFunc("GET /v1/auth/oidc", func(w http.ResponseWriter, r *http.Request) {
		o := s.personSignIn()
		if o == nil {
			signInOff(w)
			return
		}
		out, e := o.Config(r.Context())
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/auth/oidc/start", func(w http.ResponseWriter, r *http.Request) {
		o := s.personSignIn()
		if o == nil {
			signInOff(w)
			return
		}
		var in OIDCStartInput
		if rateLimited(w, attempts) || !decodeLimit(w, r, &in, 4<<10) {
			return
		}
		out, e := o.Start(r.Context(), in)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/auth/oidc", func(w http.ResponseWriter, r *http.Request) {
		o := s.personSignIn()
		if o == nil {
			signInOff(w)
			return
		}
		var in OIDCFinishInput
		if rateLimited(w, attempts) || !decodeLimit(w, r, &in, 8<<10) {
			return
		}
		out, e := o.Finish(r.Context(), in)
		s.recordSignIn(r.Context(), o, out, e)
		if e == nil {
			out.WorkspaceID, out.ProjectID = s.SignInAuditScope.WorkspaceID, s.SignInAuditScope.ProjectID
			out.PrincipalID = s.signInPrincipal(r.Context(), out.Token)
		}
		respond(w, out, e)
	})
}

// signInPrincipal names the principal of a token a sign-in just handed out, "" when it reaches no space.
func (s *Service) signInPrincipal(ctx context.Context, token string) string {
	const action = "read:sources"
	scope := projectScope(s.SignInAuditScope)
	if s.Auth == nil {
		return ""
	}
	if !validScope(scope) {
		var err error
		if scope, err = s.principalScope(ctx, token, action); err != nil {
			return ""
		}
	}
	d, err := s.Auth.Authorize(ctx, token, Authorization{Action: action, Scope: scope, Context: NewContextScope(scope, action, "")})
	if err != nil || containsSecret(d.PrincipalID) {
		return ""
	}
	return d.PrincipalID
}

// recordSignIn writes one audit event per sign-in that reached the provider:
// auth:sign_in with the role, or auth:sign_in_denied with the reason. Malformed
// requests are not recorded. The row is written as SignInAuditToken (the
// worker principal) in SignInAuditScope; without them only the log line stays.
func (s *Service) recordSignIn(ctx context.Context, o *OIDCLogin, out OIDCSignIn, err error) {
	var failure signInFailure
	if err != nil && !errors.As(err, &failure) {
		return
	}
	kind, who, target := auditSignIn, out.Email, out.Role
	meta := AuditMetadata{RequestID: auditRequestID(ctx), Decision: "allow"}
	if err != nil {
		kind, who, target = auditSignInDenied, failure.email, o.Name
		meta.Decision, meta.ReasonCode = "deny", failure.reason
	}
	slog.Info("person sign-in", "provider", o.Name, "outcome", meta.Decision, "role", out.Role, "reason", meta.ReasonCode)
	if s.Repo == nil || !validScope(s.SignInAuditScope) {
		return
	}
	actor := "sso:" + o.Name
	if who != "" {
		actor += ":" + who
	}
	if containsSecret(actor) || len(actor) > 256 {
		actor = "sso:" + o.Name
	}
	now := time.Now().UTC()
	rec := Record{ID: ID(), Scope: s.SignInAuditScope, Kind: kind, Status: "active", Revision: 1, CreatedAt: now, UpdatedAt: now,
		CreatedBy: actor, CreatedByType: roleHuman, Target: &Ref{ID: target}, Audit: auditMeta(ctx, roleHuman, meta)}
	write := ContextWithPostgresToken(context.WithoutCancel(ctx), s.SignInAuditToken)
	if e := s.Repo.Transaction(write, func(ctx context.Context, tx Tx) error { return tx.Insert(ctx, "audit_events", rec) }); e != nil {
		slog.Warn("sign-in audit event not stored", "error", captureErrorCode(e))
	}
}
