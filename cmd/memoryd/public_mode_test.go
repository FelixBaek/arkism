package main

import "testing"

func TestPublicModeFromEnv(t *testing.T) {
	t.Setenv("ARKISM_PUBLIC", "")
	if p, err := publicModeFromEnv(); p != nil || err != nil {
		t.Fatal("off by default", p, err)
	}
	t.Setenv("ARKISM_PUBLIC", "on")
	if _, err := publicModeFromEnv(); err == nil {
		t.Fatal("public mode without TLS or a proxy started")
	}
	t.Setenv("ARKISM_TRUSTED_PROXIES", "127.0.0.1,172.16.0.0/12")
	t.Setenv("ARKISM_PUBLIC_RATE_IP", "30")
	t.Setenv("ARKISM_PUBLIC_ROUTES", "POST /v1/webhooks/git")
	t.Setenv("ARKISM_PUBLIC_LOCAL_NETWORKS", "172.30.91.2")
	p, err := publicModeFromEnv()
	if err != nil || len(p.TrustedProxies) != 2 || len(p.LocalNetworks) != 1 || p.IPPerMinute != 30 || p.AllowOwner || len(p.PublicRoutes) != 1 {
		t.Fatal(p, err)
	}
	for name, bad := range map[string]string{"ARKISM_PUBLIC": "maybe", "ARKISM_PUBLIC_RATE_KEY": "0", "ARKISM_PUBLIC_MAX_BODY": "x", "ARKISM_TRUSTED_PROXIES": "proxy.local", "ARKISM_PUBLIC_LOCAL_NETWORKS": "lan"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, bad)
			if _, err := publicModeFromEnv(); err == nil {
				t.Fatal("accepted", bad)
			}
		})
	}
}
