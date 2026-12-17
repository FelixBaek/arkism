package memory

import (
	"errors"
	"html"
	"net/http"
)

// Kept beside the routes so the shared policy table needs no edit. The OAuth
// callback is public: the provider's redirect carries no bearer token, and the
// one-time state is what binds it to the owner who started it.
func init() {
	human := []string{roleHuman}
	for pattern, p := range map[string]routePolicy{
		"GET /v1/connectors":                        {action: "write:connectors", scope: routeQuery, roles: human},
		"GET /v1/connectors/{provider}":             {action: "write:connectors", scope: routeQuery, roles: human},
		"PATCH /v1/connectors/{provider}":           {action: "write:connectors", scope: routeJSON, limit: 16 << 10, roles: human},
		"POST /v1/connectors/{provider}/authorize":  {action: "write:connectors", scope: routeJSON, limit: 16 << 10, roles: human},
		"POST /v1/connectors/{provider}/sync":       {action: "write:connectors", scope: routeJSON, limit: 16 << 10, roles: human},
		"POST /v1/connectors/{provider}/disconnect": {action: "write:connectors", scope: routeJSON, limit: 16 << 10, roles: human},
		"GET /v1/connectors/oauth/callback":         {scope: routePublic},
	} {
		httpRoutePolicies[pattern] = p
	}
}

func registerConnectorsCoreHTTP(mux routeRegistrar, s *Service) {
	mux.HandleFunc("GET /v1/connectors", func(w http.ResponseWriter, r *http.Request) {
		out, e := s.ListConnectors(r.Context(), bearer(r), scopeQuery(r))
		respond(w, out, e)
	})
	mux.HandleFunc("GET /v1/connectors/{provider}", func(w http.ResponseWriter, r *http.Request) {
		out, e := s.GetConnector(r.Context(), bearer(r), scopeQuery(r), r.PathValue("provider"))
		respond(w, out, e)
	})
	mux.HandleFunc("PATCH /v1/connectors/{provider}", func(w http.ResponseWriter, r *http.Request) {
		var in ConnectorInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.UpdateConnector(r.Context(), bearer(r), r.PathValue("provider"), in)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/connectors/{provider}/authorize", func(w http.ResponseWriter, r *http.Request) {
		var in WikiScopeInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.AuthorizeConnector(r.Context(), bearer(r), r.PathValue("provider"), in)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/connectors/{provider}/sync", func(w http.ResponseWriter, r *http.Request) {
		var in ConnectorSyncInput
		if !decode(w, r, &in) {
			return
		}
		out, e := s.SyncConnector(r.Context(), bearer(r), r.PathValue("provider"), in)
		respond(w, out, e)
	})
	mux.HandleFunc("POST /v1/connectors/{provider}/disconnect", func(w http.ResponseWriter, r *http.Request) {
		var in ConnectorDisconnect
		if !decode(w, r, &in) {
			return
		}
		out, e := s.DisconnectConnector(r.Context(), bearer(r), r.PathValue("provider"), in)
		respond(w, out, e)
	})
	mux.HandleFunc("GET /v1/connectors/oauth/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		_, err := s.CompleteConnector(r.Context(), q.Get("state"), q.Get("code"), q.Get("error"))
		writeConnectorCallback(w, err)
	})
}

// connectorErrorResponse gives the connector errors their own codes.
func connectorErrorResponse(e error) (string, int) {
	for _, c := range []struct {
		err    error
		status int
	}{{errConnectorUnknown, http.StatusNotFound}, {errConnectorNotConfigured, http.StatusServiceUnavailable}, {errConnectorNotConnected, http.StatusConflict},
		{errConnectorAuth, http.StatusConflict}, {errConnectorRateLimit, http.StatusTooManyRequests}, {errConnectorProvider, http.StatusBadGateway},
		{errConnectorBusy, http.StatusTooManyRequests}} {
		if errors.Is(e, c.err) {
			return c.err.Error(), c.status
		}
	}
	return "", 0
}

// writeConnectorCallback is the page the owner's browser lands on. It names no
// space, provider account or error detail.
func writeConnectorCallback(w http.ResponseWriter, err error) {
	status, title, body := http.StatusOK, "Connected · 연결됨", "Arkism is connected. You can close this window and return to the app. 연결되었습니다. 이 창을 닫고 앱으로 돌아가세요."
	if err != nil {
		status, title, body = http.StatusBadRequest, "Not connected · 연결 실패", "Arkism could not finish connecting. Start again from the app. 연결을 마치지 못했습니다. 앱에서 다시 시작하세요."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(status)
	_, _ = w.Write([]byte("<!doctype html><meta charset=utf-8><title>" + html.EscapeString(title) + "</title><body style=\"font-family:sans-serif;margin:3em\"><h1>" +
		html.EscapeString(title) + "</h1><p>" + html.EscapeString(body) + "</p></body>"))
}
