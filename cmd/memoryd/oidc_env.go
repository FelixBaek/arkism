package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/FelixBaek/arkism/internal/memory"
)

// oidcEnvNames are every variable of generic OIDC sign-in; setting any of them
// turns it on, and then the required ones must all be valid.
var oidcEnvNames = []string{
	"MEMORY_OIDC_ISSUER", "MEMORY_OIDC_CLIENT_ID", "MEMORY_OIDC_CLIENT_SECRET", "MEMORY_OIDC_NAME", "MEMORY_OIDC_SCOPES",
	"MEMORY_OIDC_ALLOWED_EMAILS", "MEMORY_OIDC_ALLOWED_DOMAINS", "MEMORY_OIDC_GROUPS_CLAIM", "MEMORY_OIDC_GROUP_ROLES",
	"MEMORY_OIDC_DEFAULT_ROLE", "MEMORY_OIDC_OWNER_TOKEN", "MEMORY_OIDC_MEMBER_TOKEN", "MEMORY_OIDC_READONLY_TOKEN",
	"MEMORY_OIDC_EMAIL_VERIFIED", "MEMORY_OIDC_REDIRECT_URIS",
}

// lowerSet splits a comma list into a lower-cased set, blanks dropped.
func lowerSet(list string) map[string]bool {
	out := map[string]bool{}
	for _, v := range strings.Split(list, ",") {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			out[v] = true
		}
	}
	return out
}

func exactSet(list string) map[string]bool {
	out := map[string]bool{}
	for _, v := range strings.Split(list, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out[v] = true
		}
	}
	return out
}

// groupRoles parses "group=role,group=role"; roles are owner, member, read-only.
func groupRoles(list string) (map[string]string, error) {
	out := map[string]string{}
	for _, pair := range strings.Split(list, ",") {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		group, role, ok := strings.Cut(pair, "=")
		group, role = strings.TrimSpace(group), strings.TrimSpace(role)
		if !ok || group == "" || !memory.ValidOIDCRole(role) {
			return nil, fmt.Errorf("MEMORY_OIDC_GROUP_ROLES: %q is not group=owner|member|read-only", pair)
		}
		out[group] = role
	}
	return out, nil
}

// roleTokens reads the principal token of each role; at least one is needed.
func roleTokens() (map[string]string, error) {
	tokens := map[string]string{}
	for role, name := range map[string]string{memory.RoleOwner: "MEMORY_OIDC_OWNER_TOKEN", memory.RoleMember: "MEMORY_OIDC_MEMBER_TOKEN", memory.RoleReadOnly: "MEMORY_OIDC_READONLY_TOKEN"} {
		v := strings.TrimSpace(os.Getenv(name))
		if v == "" {
			continue
		}
		if len(v) < 32 {
			return nil, daemonUsageError{name + " must be a principal token (at least 32 characters)"}
		}
		tokens[role] = v
	}
	if len(tokens) == 0 {
		return nil, daemonUsageError{"oidc sign-in needs at least one of MEMORY_OIDC_OWNER_TOKEN, MEMORY_OIDC_MEMBER_TOKEN, MEMORY_OIDC_READONLY_TOKEN"}
	}
	return tokens, nil
}

func oidcEnvSet() bool {
	for _, name := range oidcEnvNames {
		if os.Getenv(name) != "" {
			return true
		}
	}
	return false
}

// oidcLogin turns on generic OIDC sign-in when any MEMORY_OIDC_* is set; a
// partial configuration is refused at start rather than half working.
func oidcLogin() (*memory.OIDCLogin, error) {
	if !oidcEnvSet() {
		return nil, nil
	}
	o := &memory.OIDCLogin{Name: os.Getenv("MEMORY_OIDC_NAME"), Issuer: strings.TrimSpace(os.Getenv("MEMORY_OIDC_ISSUER")),
		ClientID: strings.TrimSpace(os.Getenv("MEMORY_OIDC_CLIENT_ID")), ClientSecret: os.Getenv("MEMORY_OIDC_CLIENT_SECRET"),
		Scopes: strings.Fields(os.Getenv("MEMORY_OIDC_SCOPES")), AllowedEmails: lowerSet(os.Getenv("MEMORY_OIDC_ALLOWED_EMAILS")),
		AllowedDomains: lowerSet(os.Getenv("MEMORY_OIDC_ALLOWED_DOMAINS")), GroupsClaim: os.Getenv("MEMORY_OIDC_GROUPS_CLAIM"),
		DefaultRole: os.Getenv("MEMORY_OIDC_DEFAULT_ROLE"), RequireVerifiedEmail: os.Getenv("MEMORY_OIDC_EMAIL_VERIFIED") != "optional",
		RedirectURIs: exactSet(os.Getenv("MEMORY_OIDC_REDIRECT_URIS"))}
	if o.Name == "" {
		o.Name = "oidc"
	}
	if o.DefaultRole == "" {
		o.DefaultRole = memory.RoleMember
	}
	var err error
	if o.GroupRoles, err = groupRoles(os.Getenv("MEMORY_OIDC_GROUP_ROLES")); err != nil {
		return nil, err
	}
	if o.RoleTokens, err = roleTokens(); err != nil {
		return nil, err
	}
	return o, checkOIDCLogin(o)
}

func checkOIDCLogin(o *memory.OIDCLogin) error {
	switch {
	case !strings.HasPrefix(o.Issuer, "https://") && !strings.HasPrefix(o.Issuer, "http://localhost") && !strings.HasPrefix(o.Issuer, "http://127.0.0.1"):
		return daemonUsageError{"MEMORY_OIDC_ISSUER must be the provider's https issuer URL (http only on localhost)"}
	case o.ClientID == "":
		return daemonUsageError{"oidc sign-in needs MEMORY_OIDC_CLIENT_ID"}
	case len(o.AllowedEmails)+len(o.AllowedDomains)+len(o.GroupRoles) == 0:
		return daemonUsageError{"oidc sign-in needs MEMORY_OIDC_ALLOWED_EMAILS, MEMORY_OIDC_ALLOWED_DOMAINS or MEMORY_OIDC_GROUP_ROLES"}
	case !memory.ValidOIDCRole(o.DefaultRole):
		return daemonUsageError{"MEMORY_OIDC_DEFAULT_ROLE must be owner, member or read-only"}
	case o.DefaultRole == memory.RoleOwner && len(o.AllowedDomains) > 0:
		return daemonUsageError{"MEMORY_OIDC_DEFAULT_ROLE=owner with MEMORY_OIDC_ALLOWED_DOMAINS would make a whole domain owners; map owners by e-mail or group"}
	}
	for v := range o.RedirectURIs {
		if !strings.HasPrefix(v, "https://") {
			return fmt.Errorf("MEMORY_OIDC_REDIRECT_URIS: %q is not https", v)
		}
	}
	return nil
}

// signInAuditScope is the space sign-in audit events go to
// (MEMORY_SIGNIN_AUDIT_SCOPE=workspace/project, default default/default).
func signInAuditScope() (memory.Scope, error) {
	v := os.Getenv("MEMORY_SIGNIN_AUDIT_SCOPE")
	if v == "" {
		return memory.Scope{WorkspaceID: "default", ProjectID: "default"}, nil
	}
	ws, project, ok := strings.Cut(v, "/")
	if !ok || ws == "" || project == "" || strings.Contains(project, "/") {
		return memory.Scope{}, daemonUsageError{"MEMORY_SIGNIN_AUDIT_SCOPE must be workspace/project"}
	}
	return memory.Scope{WorkspaceID: ws, ProjectID: project}, nil
}

// configurePersonSignIn sets the Google preset, generic OIDC and the sign-in
// audit destination on svc.
func configurePersonSignIn(svc *memory.Service) error {
	google, err := googleLogin()
	if err != nil {
		return err
	}
	generic, err := oidcLogin()
	if err != nil {
		return err
	}
	scope, err := signInAuditScope()
	if err != nil {
		return err
	}
	svc.GoogleLogin, svc.OIDCLogin, svc.SignInAuditScope = google, generic, scope
	svc.SignInAuditToken = os.Getenv("MEMORY_WORKER_TOKEN")
	return nil
}
