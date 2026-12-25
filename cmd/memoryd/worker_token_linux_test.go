package main

import (
	"net/http"
	"strings"
	"testing"
)

// A token lasts at most 90 days. When the worker's has ended, a server says so instead of pointing at the file
// folder it opens with that token, and the command of guide/principal-tokens.md brings it back.
func TestAnExpiredWorkerTokenIsNamedAndReplaced(t *testing.T) {
	o := newGuideOwner(t)
	server := o.newServer(t, "server")
	o.sql(t, o.dsn, `UPDATE arkism.principal_token_history SET issued_at=now()-interval '91 days', expires_at=now()-interval '1 day'`)
	const named = "MEMORY_WORKER_TOKEN is not accepted: the token expired"
	env := map[string]string{"MEMORY_DATABASE_URL": server.url(t, "arkism_app"), "MEMORY_WORKER_TOKEN": o.read(t, "worker-token")}
	// Without a file folder such a server starts today, so it still does.
	if code := serveUntilSIGTERM(t, env, func(stderr string) bool { return strings.Contains(stderr, named) }, "-listen", freeAddress(t)); code != 0 {
		t.Fatal("exit", code)
	}
	env["MEMORY_BLOB_DIRECTORY"] = server.blobs
	stopped := newDaemon(env, "-listen", freeAddress(t))
	if err := stopped.cmd.Run(); exitCode(err) != 1 || !strings.Contains(stopped.stderr.String(), "memoryd stopped: "+named) {
		t.Fatal(exitCode(err), stopped.stderr.String())
	}
	for id, file := range map[string]string{"worker": "worker-token", "management:owner": "owner-token"} {
		o.runWith(t, map[string]string{"MEMORY_DATABASE_URL": server.url(t, "arkism_init")}, "memory-principal", "--principal", id, "--renew-token-file", file)
	}
	server.token = o.read(t, "owner-token")
	server.serve(t, func(base string) {
		server.request(t, http.MethodGet, base+"/v1/memories?workspace_id=default&project_id=default", "", nil, http.StatusOK)
	})
}
