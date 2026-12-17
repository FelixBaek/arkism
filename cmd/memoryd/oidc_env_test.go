package main

import (
	"os"
	"strings"
	"testing"
)

func clearOIDCEnv(t *testing.T) {
	for _, name := range append(oidcEnvNames, "MEMORY_SIGNIN_AUDIT_SCOPE") {
		t.Setenv(name, "")
	}
}

func TestOIDCLoginFromEnv(t *testing.T) {
	clearOIDCEnv(t)
	if o, err := oidcLogin(); o != nil || err != nil {
		t.Fatalf("unset sign-in must stay off: %+v %v", o, err)
	}
	token := strings.Repeat("o", 43)
	t.Setenv("MEMORY_OIDC_ISSUER", "https://login.example.com/oauth2/default")
	t.Setenv("MEMORY_OIDC_CLIENT_ID", "arkism")
	t.Setenv("MEMORY_OIDC_ALLOWED_DOMAINS", " Corp.Example ")
	t.Setenv("MEMORY_OIDC_GROUP_ROLES", "admins=owner, auditors=read-only")
	t.Setenv("MEMORY_OIDC_OWNER_TOKEN", token)
	t.Setenv("MEMORY_OIDC_MEMBER_TOKEN", strings.Repeat("m", 43))
	o, err := oidcLogin()
	if err != nil || o.Name != "oidc" || o.DefaultRole != "member" || !o.AllowedDomains["corp.example"] || o.GroupRoles["auditors"] != "read-only" ||
		o.RoleTokens["owner"] != token || !o.RequireVerifiedEmail || o.ClientSecret != "" {
		t.Fatalf("login: %+v %v", o, err)
	}
	for name, kv := range map[string][2]string{
		"http issuer":        {"MEMORY_OIDC_ISSUER", "http://login.example.com"},
		"no client":          {"MEMORY_OIDC_CLIENT_ID", ""},
		"bad group role":     {"MEMORY_OIDC_GROUP_ROLES", "admins=root"},
		"short token":        {"MEMORY_OIDC_OWNER_TOKEN", "short"},
		"bad default role":   {"MEMORY_OIDC_DEFAULT_ROLE", "admin"},
		"domain-wide owners": {"MEMORY_OIDC_DEFAULT_ROLE", "owner"},
		"http redirect":      {"MEMORY_OIDC_REDIRECT_URIS", "http://arkism.example/cb"},
	} {
		old := os.Getenv(kv[0])
		t.Setenv(kv[0], kv[1])
		if o, err := oidcLogin(); err == nil {
			t.Fatalf("%s: accepted %+v", name, o)
		}
		t.Setenv(kv[0], old)
	}
	t.Setenv("MEMORY_OIDC_ALLOWED_DOMAINS", "")
	t.Setenv("MEMORY_OIDC_GROUP_ROLES", "")
	if _, err := oidcLogin(); err == nil {
		t.Fatal("sign-in that admits nobody accepted")
	}
}

func TestSignInAuditScope(t *testing.T) {
	clearOIDCEnv(t)
	if s, err := signInAuditScope(); err != nil || s.WorkspaceID != "default" || s.ProjectID != "default" {
		t.Fatal(s, err)
	}
	t.Setenv("MEMORY_SIGNIN_AUDIT_SCOPE", "acme/security")
	if s, err := signInAuditScope(); err != nil || s.WorkspaceID != "acme" || s.ProjectID != "security" {
		t.Fatal(s, err)
	}
	for _, bad := range []string{"acme", "acme/", "a/b/c"} {
		t.Setenv("MEMORY_SIGNIN_AUDIT_SCOPE", bad)
		if _, err := signInAuditScope(); err == nil {
			t.Fatal("bad scope accepted", bad)
		}
	}
}
