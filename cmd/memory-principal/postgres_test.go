package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
	"github.com/jackc/pgx/v5"
)

// With MEMORY_PRINCIPAL_TEST_ARGS set, the test binary runs main() with those
// arguments (a JSON array) as the memory-principal binary.
func TestMain(m *testing.M) {
	if raw, ok := os.LookupEnv("MEMORY_PRINCIPAL_TEST_ARGS"); ok {
		var args []string
		if json.Unmarshal([]byte(raw), &args) != nil {
			os.Exit(99)
		}
		os.Args = append([]string{"memory-principal"}, args...)
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runBinary(t *testing.T, env []string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	raw, _ := json.Marshal(args)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(append(os.Environ(), "MEMORY_PRINCIPAL_TEST_ARGS="+string(raw)), env...)
	var out, problem bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &problem
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out.String(), problem.String(), exit.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return out.String(), problem.String(), 0
}

// testDatabase creates an initialized database next to POSTGRES_TEST_DSN and returns its URL.
func testDatabase(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("POSTGRES_TEST_DSN is not set; local database not tested")
	}
	u, err := url.Parse(dsn)
	if err != nil || !strings.HasPrefix(strings.TrimPrefix(u.Path, "/"), "arkism_") || net.ParseIP(u.Hostname()) == nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		t.Fatal("requires an explicitly disposable loopback arkism_ database URL")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := pgx.Identifier{fmt.Sprintf("arkism_cmd_%d", time.Now().UnixNano())}
	if _, err = admin.Exec(ctx, "CREATE DATABASE "+name.Sanitize()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP DATABASE "+name.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Error("remove test database:", err)
		}
		_ = admin.Close(context.Background())
	})
	// A dbname or database query key would override the path and miss the new database.
	query := u.Query()
	query.Del("dbname")
	query.Del("database")
	u.Path, u.RawQuery = "/"+name[0], query.Encode()
	pg, err := memory.NewPostgres(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	if err = pg.Init(ctx); err != nil {
		t.Fatal(err)
	}
	return u.String()
}

func TestHelpAndParseErrors(t *testing.T) {
	if err := runArgs([]string{"-h"}, os.Getenv); err != nil {
		t.Fatal("help", err)
	}
	if err := runArgs([]string{"--no-such-flag"}, os.Getenv); err == nil {
		t.Fatal("unknown flag accepted")
	}
	noDB := func(key string) string {
		if key == "MEMORY_PRINCIPAL_TOKEN" {
			return "not-a-token"
		}
		return ""
	}
	if err := runArgs([]string{"--principal", "p"}, noDB); !errors.Is(err, memory.ErrInvalid) {
		t.Fatal("weak token accepted", err)
	}
	if err := runArgs([]string{"--revoke", "--principal", "p"}, noDB); !errors.Is(err, memory.ErrInvalid) {
		t.Fatal("revoke without a database", err)
	}
	if err := runArgs([]string{"--generate-token-file", t.TempDir() + "/missing/token"}, noDB); !errors.Is(err, memory.ErrUnavailable) {
		t.Fatal("token file in a missing directory", err)
	}
}

func TestBinaryExitCodes(t *testing.T) {
	if _, _, code := runBinary(t, nil, "-h"); code != 0 {
		t.Fatal("help exit", code)
	}
	if _, reason, code := runBinary(t, []string{"MEMORY_DATABASE_URL="}, "--revoke", "--principal", "p"); code != 1 || !strings.Contains(reason, "MEMORY_DATABASE_URL is not set") {
		t.Fatal("failure exit", code, reason)
	}
}

func TestProvisionStatusRotateAndRevoke(t *testing.T) {
	dsn := testDatabase(t)
	first, _ := memory.NewPrincipalToken()
	second, _ := memory.NewPrincipalToken()
	env := map[string]string{"MEMORY_DATABASE_URL": dsn, "MEMORY_PRINCIPAL_TOKEN": first}
	getenv := func(key string) string { return env[key] }
	grant := []string{"--principal", "svc-1", "--role", "service", "--organization", "w", "--project", "p", "--actions", "memory:read,memory:read"}
	if err := runArgs(grant, getenv); err != nil {
		t.Fatal("provision", err)
	}
	out, _, code := runBinary(t, []string{"MEMORY_DATABASE_URL=" + dsn, "MEMORY_PRINCIPAL_TOKEN=" + first}, "--token-status", "--principal", "svc-1")
	if code != 0 || strings.Contains(out, first) || !json.Valid([]byte(out)) {
		t.Fatal("status", code, out)
	}
	if !strings.Contains(out, `"days_left":89`) { // 90 days less the moment since it was issued
		t.Fatal("days left", out)
	}
	if err := runArgs([]string{"--rotate-token", "--principal", "svc-1", "--role", "agent"}, getenv); !errors.Is(err, memory.ErrInvalid) {
		t.Fatal("rotation changed the grant", err)
	}
	env["MEMORY_PREVIOUS_PRINCIPAL_TOKEN"], env["MEMORY_PRINCIPAL_TOKEN"] = first, second
	if err := runArgs([]string{"--rotate-token", "--principal", "svc-1"}, getenv); err != nil {
		t.Fatal("rotate", err)
	}
	if err := runArgs([]string{"--token-status", "--principal", "missing"}, getenv); err == nil {
		t.Fatal("status of an unknown principal")
	}
	if err := runArgs([]string{"--revoke", "--principal", "svc-1"}, getenv); err != nil {
		t.Fatal("revoke", err)
	}
}

// scopesFor counts the spaces where the row policies let a token do action.
func scopesFor(t *testing.T, conn *pgx.Conn, token, action string) (count int) {
	t.Helper()
	digest := sha256.Sum256([]byte(token))
	if _, err := conn.Exec(context.Background(), `SELECT set_config('arkism.token_hash',$1,false)`, hex.EncodeToString(digest[:])); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(context.Background(), `SELECT count(*) FROM arkism.permitted_scopes($1)`, action).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

// A principal registered with a list of permissions, as the guides show, must get past the row policies:
// they ask for db:read and db:write whatever the call is.
func TestAListOfPermissionsReachesTheDatabase(t *testing.T) {
	dsn := testDatabase(t)
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	token, _ := memory.NewPrincipalToken()
	env := map[string]string{"MEMORY_DATABASE_URL": dsn, "MEMORY_PRINCIPAL_TOKEN": token}
	if err := runArgs([]string{"--principal", "reader", "--role", "human", "--organization", "w", "--project", "p", "--actions", "read:memories,search:memories"}, func(key string) string { return env[key] }); err != nil {
		t.Fatal(err)
	}
	for action, want := range map[string]int{"db:read": 1, "db:write": 1, "read:memories": 1, "write:memories": 0} {
		if got := scopesFor(t, conn, token, action); got != want {
			t.Errorf("%s in %d spaces, want %d", action, got, want)
		}
	}
}

// The guide's read-only role opens the app: every list it loads after signing in answers, and nothing in the
// role can change anything.
func TestTheGuidesReadOnlyRoleOpensTheApp(t *testing.T) {
	guide, err := os.ReadFile("../../guide/sso.md")
	if err != nil {
		t.Fatal(err)
	}
	command := regexp.MustCompile(`memory-principal (--principal team:reader [^\\]+)\\\n +--actions '([^']+)'`).FindSubmatch(bytes.ReplaceAll(guide, []byte("\r\n"), []byte("\n"))) // a Windows checkout ends lines with CRLF
	if command == nil {
		t.Fatal("guide/sso.md does not show how to register the read-only role")
	}
	for action := range strings.SplitSeq(string(command[2]), ",") {
		if verb, _, _ := strings.Cut(action, ":"); !slices.Contains([]string{"context", "search", "retrieve", "read", "external"}, verb) {
			t.Errorf("%s does more than read", action)
		}
	}
	dsn := testDatabase(t)
	token, _ := memory.NewPrincipalToken()
	env := map[string]string{"MEMORY_DATABASE_URL": dsn, "MEMORY_PRINCIPAL_TOKEN": token}
	if err := runArgs(append(strings.Fields(string(command[1])), "--actions", string(command[2])), func(key string) string { return env[key] }); err != nil {
		t.Fatal(err)
	}
	store, err := memory.NewPostgres(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	auth, err := memory.NewPostgresAuthorizer(store)
	if err != nil {
		t.Fatal(err)
	}
	server := memory.Handler(&memory.Service{Repo: store, Auth: auth})
	const scope = "workspace_id=default&project_id=default"
	status := func(method, target, body string) int {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		return w.Code
	}
	const inScope = `{"scope":{"workspace_id":"default","project_id":"default"}`
	for _, list := range []string{
		"capabilities?", "memories?", "sources?", "entities?", "observations?", "mental-models?", "digests?kind=topic&", "digests?kind=user&",
		"wiki/pages?", "memory_usage?", "causal-links?", "code_reviews?", "agent_tools?", "skills?", "skills/usage?", "skills/trash?",
	} {
		if code := status("GET", "/v1/"+list+scope, ""); code != 200 {
			t.Errorf("GET /v1/%s answers %d", list, code)
		}
	}
	for _, list := range []string{"memories/query", "skills/query"} {
		if code := status("POST", "/v1/"+list, inScope+`,"limit":1}`); code != 200 {
			t.Errorf("POST /v1/%s answers %d", list, code)
		}
	}
	if code := status("POST", "/v1/sources", inScope+`,"kind":"note","text":"x"}`); code != 403 {
		t.Errorf("a read-only role added a source: %d", code)
	}
}

func TestALostTokenIsReplacedAndRefusalsSayWhy(t *testing.T) {
	dsn := testDatabase(t)
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	lost, _ := memory.NewPrincipalToken()
	next, _ := memory.NewPrincipalToken()
	last, _ := memory.NewPrincipalToken()
	run := func(token, previous string, args ...string) error {
		env := map[string]string{"MEMORY_DATABASE_URL": dsn, "MEMORY_PRINCIPAL_TOKEN": token, "MEMORY_PREVIOUS_PRINCIPAL_TOKEN": previous}
		return runArgs(args, func(key string) string { return env[key] })
	}
	refused := func(want string, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("accepted; want:", want)
		}
		if got := failureMessage(err); !strings.Contains(got, want) {
			t.Fatalf("%q does not say %q", got, want)
		}
	}
	grant := []string{"--principal", "person", "--role", "human", "--organization", "w", "--project", "p", "--actions", "read:memories"}
	refused("role must be", run(lost, "", "--principal", "person", "--role", "boss", "--organization", "w", "--project", "p", "--actions", "*"))
	refused("principal ID is missing", run(lost, "", "--role", "human", "--organization", "w", "--project", "p", "--actions", "*"))
	refused("organization or the project", run(lost, "", "--principal", "person", "--role", "human", "--organization", "w", "--actions", "*"))
	refused("an action or a user ID", run(lost, "", "--principal", "person", "--role", "human", "--organization", "w", "--project", "p"))
	refused("no principal has this ID", run(lost, "", "--reset-token", "--principal", "person"))
	refused("no principal has this ID", run("", "", "--revoke", "--principal", "person"))
	if err := run(lost, "", grant...); err != nil {
		t.Fatal(err)
	}
	if err := run("", "", "--revoke", "--principal", "person"); err != nil {
		t.Fatal(err)
	}
	refused("--reset-token", run(next, "", grant...))
	refused("is revoked", run(next, lost, "--rotate-token", "--principal", "person"))
	refused("not the current token", run(next, "", "--token-status", "--principal", "person"))
	if scopesFor(t, conn, lost, "read:memories") != 0 || scopesFor(t, conn, next, "read:memories") != 0 {
		t.Fatal("a revoked principal still has access")
	}
	// The reset needs no old token, keeps the grants and ends the revocation. Once is enough: a second run
	// changes nothing.
	if err := run(next, "", "--reset-token", "--principal", "person", "--expires-in", "1h"); err != nil {
		t.Fatal(err)
	}
	expiry := func() (at time.Time) {
		if err := conn.QueryRow(context.Background(), `SELECT t.expires_at FROM arkism.principals p JOIN arkism.principal_token_history t ON t.token_sha256=p.token_sha256 WHERE p.id='person' AND p.active`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	before := expiry()
	if err := run(next, "", "--reset-token", "--principal", "person"); err != nil || !expiry().Equal(before) {
		t.Fatal("a repeated reset changed the token", err)
	}
	if scopesFor(t, conn, lost, "read:memories") != 0 || scopesFor(t, conn, next, "read:memories") != 1 {
		t.Fatal("the new token does not have the grants, or the lost one still works")
	}
	refused("used before", run(lost, "", "--reset-token", "--principal", "person"))
	refused("previous token is not", run(last, lost, "--rotate-token", "--principal", "person"))
	if err := run(last, next, "--rotate-token", "--principal", "person"); err != nil {
		t.Fatal("rotation after a reset", err)
	}
	// Connected assistants and API keys keep their tokens in records of their own.
	refused("connected assistant or an API key", run(next, "", "--reset-token", "--principal", "app:key"))

	empty, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	empty.Path = "/postgres"
	refused("run memoryd --init-db", runArgs([]string{"--revoke", "--principal", "person"}, func(key string) string {
		return map[string]string{"MEMORY_DATABASE_URL": empty.String()}[key]
	}))
}

// A token file that is looked after always holds a token the server accepts, wherever a run was interrupted.
func TestATokenFileIsReplacedBeforeTheTokenEnds(t *testing.T) {
	dsn := testDatabase(t)
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	file := filepath.Join(t.TempDir(), "worker.token")
	pending := file + ".next"
	read := func(path string) string {
		t.Helper()
		token, err := readTokenFile(path)
		if err != nil {
			t.Fatal(path, err)
		}
		return token
	}
	run := func(env map[string]string, args ...string) error {
		return runArgs(append([]string{"--principal", "worker"}, args...), func(key string) string {
			if key == "MEMORY_DATABASE_URL" {
				return dsn
			}
			return env[key]
		})
	}
	renew := func(args ...string) error { return run(nil, append([]string{"--renew-token-file", file}, args...)...) }
	works := func(token string) bool { return scopesFor(t, conn, token, "read:memories") == 1 }
	if err := writeTokenFile(file); err != nil {
		t.Fatal(err)
	}
	first := read(file)
	if err := run(map[string]string{"MEMORY_PRINCIPAL_TOKEN": first}, "--role", "service", "--organization", "w", "--project", "p", "--actions", "*", "--expires-in", "48h"); err != nil {
		t.Fatal(err)
	}
	// Two days are left: a holder outside keeps the token until the last one, the server's own is replaced.
	if err := renew("--renew-within", "25h"); err != nil || read(file) != first {
		t.Fatal("replaced too early", err)
	}
	if err := renew(); err != nil {
		t.Fatal(err)
	}
	second := read(file)
	if second == first || works(first) || !works(second) {
		t.Fatal("the file does not hold the one token that works")
	}
	if err := renew(); err != nil || read(file) != second {
		t.Fatal("a new token was replaced again", err)
	}

	// Interrupted before the database took the next token: it is dropped, and nothing else changes.
	if err := writeTokenFile(pending); err != nil {
		t.Fatal(err)
	}
	if err := renew(); err != nil || read(file) != second || !works(second) {
		t.Fatal("an unused next token was taken", err)
	}
	// Interrupted after it: the next run puts the token in its place.
	third := read(pending)
	if err := run(map[string]string{"MEMORY_PRINCIPAL_TOKEN": third, "MEMORY_PREVIOUS_PRINCIPAL_TOKEN": second}, "--rotate-token"); err != nil {
		t.Fatal(err)
	}
	if err := renew(); err != nil || read(file) != third || !works(third) {
		t.Fatal("the interrupted replacement was not finished", err)
	}

	// Replaced somewhere else: the file is left as it is until somebody asks for a new token.
	elsewhere, _ := memory.NewPrincipalToken()
	if err := run(map[string]string{"MEMORY_PRINCIPAL_TOKEN": elsewhere}, "--reset-token"); err != nil {
		t.Fatal(err)
	}
	if err := renew("--renew-within", "2160h"); err == nil || !strings.Contains(failureMessage(err), "--reset-token") || read(file) != third {
		t.Fatal("a token of somebody else was replaced", err)
	}
	if err := renew("--reset-token"); err != nil || works(elsewhere) || !works(read(file)) {
		t.Fatal("no new token", err)
	}
	// Revoked is revoked: only the explicit command lets the principal in again.
	last := read(file)
	if err := run(nil, "--revoke"); err != nil {
		t.Fatal(err)
	}
	if err := renew("--renew-within", "2160h"); err != nil || read(file) != last || works(last) {
		t.Fatal("a revoked principal got a token", err)
	}
	if entries, err := os.ReadDir(filepath.Dir(file)); err != nil || len(entries) != 1 {
		t.Fatal("files left behind", entries, err)
	}
}

// A project the worker has no grant in works but is never indexed: every grant there says so, with the command
// that mends it, until a worker is registered.
func TestGrantNamesTheMissingWorker(t *testing.T) {
	dsn := testDatabase(t)
	tokens := map[string]string{}
	register := func(principal, role, project, actions string) string {
		t.Helper()
		if tokens[principal] == "" {
			tokens[principal], _ = memory.NewPrincipalToken()
		}
		out, notes, code := runBinary(t, []string{"MEMORY_DATABASE_URL=" + dsn, "MEMORY_PRINCIPAL_TOKEN=" + tokens[principal]},
			"--principal", principal, "--role", role, "--organization", "w", "--project", project, "--actions", actions)
		if code != 0 || out != "" {
			t.Fatal(principal, project, code, out, notes)
		}
		for _, token := range tokens {
			if strings.Contains(notes, token) {
				t.Fatal("a token was printed")
			}
		}
		return notes
	}
	wantNote := func(notes, worker, project string) {
		t.Helper()
		if !strings.Contains(notes, "No worker has access to project \""+project+"\"") ||
			!strings.Contains(notes, "--principal '"+worker+"' --role service --organization 'w' --project '"+project+"' --actions '*'") {
			t.Fatalf("missing worker not named: %q", notes)
		}
	}
	wantNote(register("owner", "human", "first", "*"), "worker", "first")
	if notes := register("indexer", "service", "first", "*"); notes != "" {
		t.Fatal("the worker's own registration complained", notes)
	}
	if notes := register("owner", "human", "first", "*"); notes != "" {
		t.Fatal("a project with a worker complained", notes)
	}
	// The next project names the worker this server already has.
	wantNote(register("owner", "human", "second", "*"), "indexer", "second")
	// Another service principal, such as the reviewer, is no worker.
	wantNote(register("reviewer", "service", "second", "db:read,db:write,review:memory_candidates"), "indexer", "second")
	if notes := register("indexer", "service", "second", "db:read,db:write,embed:document,external:transfer"); notes != "" {
		t.Fatal("a worker with listed actions complained", notes)
	}
	if _, _, code := runBinary(t, []string{"MEMORY_DATABASE_URL=" + dsn}, "--revoke", "--principal", "indexer"); code != 0 {
		t.Fatal("revoke")
	}
	wantNote(register("owner", "human", "second", "*"), "worker", "second")
}
