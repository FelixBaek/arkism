package main

import (
	"crypto/tls"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/FelixBaek/arkism/internal/memory"
)

// publicModeFromEnv reads ARKISM_PUBLIC and its settings (guide/public-mode.md).
// Off unless ARKISM_PUBLIC=on; on, it refuses to start without TLS or a
// TLS-terminating trusted proxy.
func publicModeFromEnv() (*memory.PublicMode, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ARKISM_PUBLIC"))) {
	case "", "off", "0", "false":
		return nil, nil
	case "on", "1", "true":
	default:
		return nil, daemonUsageError{"ARKISM_PUBLIC must be on or off"}
	}
	proxies, err := memory.ParseTrustedProxies(os.Getenv("ARKISM_TRUSTED_PROXIES"))
	if err != nil {
		return nil, err
	}
	local, err := memory.ParseLocalNetworks(os.Getenv("ARKISM_PUBLIC_LOCAL_NETWORKS"))
	if err != nil {
		return nil, err
	}
	p := &memory.PublicMode{TrustedProxies: proxies, LocalNetworks: local, ClientIPHeader: strings.TrimSpace(os.Getenv("ARKISM_CLIENT_IP_HEADER")),
		CertFile: os.Getenv("ARKISM_PUBLIC_TLS_CERT"), KeyFile: os.Getenv("ARKISM_PUBLIC_TLS_KEY"),
		AllowOwner: envOn("ARKISM_PUBLIC_ALLOW_OWNER")}
	for name, dst := range map[string]*int{"ARKISM_PUBLIC_RATE_IP": &p.IPPerMinute, "ARKISM_PUBLIC_RATE_KEY": &p.KeyPerMinute} {
		if *dst, err = envInt(name, 1, 100000); err != nil {
			return nil, err
		}
	}
	body, err := envInt("ARKISM_PUBLIC_MAX_BODY", 1024, 64<<20)
	if err != nil {
		return nil, err
	}
	p.MaxBody = int64(body)
	if routes := strings.TrimSpace(os.Getenv("ARKISM_PUBLIC_ROUTES")); routes != "" {
		for _, route := range strings.Split(routes, ",") {
			p.PublicRoutes = append(p.PublicRoutes, strings.TrimSpace(route))
		}
	}
	return p, p.Validate()
}

func envOn(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "on", "1", "true":
		return true
	}
	return false
}

// envInt reads an optional integer in [lo, hi]; unset is 0 (the default).
func envInt(name string, lo, hi int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		return 0, daemonUsageError{fmt.Sprintf("%s must be an integer from %d to %d", name, lo, hi)}
	}
	return n, nil
}

// publicListener terminates TLS when public mode carries its own certificate.
func publicListener(p *memory.PublicMode, listener net.Listener) (net.Listener, error) {
	if p == nil || p.CertFile == "" {
		return listener, nil
	}
	cert, err := tls.LoadX509KeyPair(p.CertFile, p.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("public mode TLS: %w", err)
	}
	return tls.NewListener(listener, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}), nil
}
