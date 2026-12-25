package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const restoreGuide = "../../guide/backup-restore.md"

// guideRecovery is where the guide starts memoryd --recovery; a test uses a free port instead.
const guideRecovery = "127.0.0.1:8092"

// guide/backup-restore.md, run as an owner runs it: a server with the roles of tools/roles.sql is backed
// up and restored by the commands printed there, and a server started as arkism_app must then hold
// everything but what was deleted after the backup. A command that stops working fails here and not at
// somebody's restore.
func TestRestoreGuideEndsInAServerWithAllData(t *testing.T) {
	o := newGuideOwner(t)
	source := o.newServer(t, "source")
	erased := source.erase(t)
	data := source.fill(t)
	o.pack(t, source, erased)
	source.forget(t, data)
	blocks := guideBlocks(t, "### Restore")
	o.setValues(t, blocks[0], source)
	for i, block := range blocks {
		if strings.Contains(block, "--restored-dump") { // the way without a bundle has its own test
			blocks[i] = ""
		}
	}
	o.bash(t, atFreeAddress(t, strings.Join(blocks[1:], "\n")))
	restored := guideServer{owner: o, database: o.values["NEW_DATABASE"], blobs: filepath.Join(o.work, "restore", "files"), token: source.token}
	restored.check(t, source, data)
}

// The same steps for a plain dump and a copy of the file folder, which have no bundle to unpack.
func TestRestoreGuideWithoutABundle(t *testing.T) {
	o := newGuideOwner(t)
	source := o.newServer(t, "source")
	data := source.fill(t)
	restore := filepath.Join(o.work, "restore")
	o.run(t, "mkdir", restore)
	o.run(t, "pg_dump", "-Fc", "-f", filepath.Join(o.work, "old.dump"), source.url(t, ""))
	o.run(t, "cp", filepath.Join(o.work, "old.dump"), filepath.Join(restore, "database.archive"))
	o.run(t, "cp", "-r", source.blobs, filepath.Join(restore, "files"))
	source.forget(t, data)
	blocks := guideBlocks(t, "### Restore")
	o.setValues(t, blocks[0], source)
	var steps []string
	adopt := ""
	for _, block := range blocks[1:] {
		switch {
		case strings.Contains(block, "backup-archive decrypt"):
		case strings.Contains(block, "--restored-dump"):
			adopt = strings.TrimSpace(block)
		default:
			steps = append(steps, block)
		}
	}
	script := strings.Replace(strings.Join(steps, "\n"), "memoryd --adopt-restored-blobs\n", adopt+"\n", 1)
	if adopt == "" || !strings.Contains(script, adopt) {
		t.Fatal("the guide no longer has the adoption without a bundle")
	}
	o.bash(t, atFreeAddress(t, script))
	restored := guideServer{owner: o, database: o.values["NEW_DATABASE"], blobs: filepath.Join(restore, "files"), token: source.token}
	restored.check(t, source, data)
}

// atFreeAddress moves the guide's recovery server to a port that nothing on this computer uses.
func atFreeAddress(t *testing.T, script string) string {
	t.Helper()
	if !strings.Contains(script, guideRecovery) {
		t.Fatal("the guide no longer starts the recovery server at", guideRecovery)
	}
	return strings.ReplaceAll(script, guideRecovery, freeAddress(t))
}

// guideBlocks returns the bash blocks of one section of the guide in order, up to the next heading of its level.
func guideBlocks(t *testing.T, heading string) []string {
	t.Helper()
	raw, err := os.ReadFile(restoreGuide)
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(raw), "\n"+heading+"\n")
	if !ok {
		t.Fatalf("%s has no section %q", restoreGuide, heading)
	}
	level, _, _ := strings.Cut(heading, " ")
	if end := regexp.MustCompile(fmt.Sprintf(`(?m)^#{1,%d} `, len(level))).FindStringIndex(section); end != nil {
		section = section[:end[0]]
	}
	var blocks []string
	for _, match := range regexp.MustCompile("(?ms)^ *```bash\n(.*?)^ *```$").FindAllStringSubmatch(section, -1) {
		blocks = append(blocks, match[1])
	}
	if len(blocks) == 0 {
		t.Fatalf("%s, %q: no bash block", restoreGuide, heading)
	}
	return blocks
}

// guideOwner is the person following the guide: a folder with a copy of tools/roles.sql, the programs in
// PATH, and the values the guide asks for.
type guideOwner struct {
	work, dsn string
	values    map[string]string
}

func newGuideOwner(t *testing.T) *guideOwner {
	t.Helper()
	tools := os.Getenv("POSTGRES_TEST_PG_BINDIR")
	if tools == "" {
		t.Skip("POSTGRES_TEST_PG_BINDIR is not set; psql, pg_dump and pg_restore are needed")
	}
	o := &guideOwner{work: t.TempDir(), dsn: newTestDB(t, false).url, values: map[string]string{}}
	bin := filepath.Join(o.work, "bin")
	for _, dir := range []string{bin, filepath.Join(o.work, "tools"), filepath.Join(o.work, "home")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("go", "build", "-o", bin+"/", "../memoryd", "../arkism", "../memory-principal").CombinedOutput(); err != nil {
		t.Fatalf("build the programs: %v: %s", err, out)
	}
	o.values["PATH"] = bin + ":" + tools + ":" + os.Getenv("PATH")
	o.values["HOME"] = filepath.Join(o.work, "home")
	o.values["ARKISM_URL"] = "http://127.0.0.1:9" // nothing here may reach a real server
	o.values["ARKISM_TOKEN_FILE"] = filepath.Join(o.work, "owner-token")
	raw, err := os.ReadFile("../../tools/roles.sql")
	if err != nil {
		t.Fatal(err)
	}
	// The two roles belong to the whole test cluster, so their passwords stay as they are.
	roles := regexp.MustCompile(`(?m)^ALTER ROLE \w+ PASSWORD .*$`).ReplaceAll(raw, nil)
	if bytes.Equal(roles, raw) {
		t.Fatal("tools/roles.sql no longer sets the passwords where this test expects it")
	}
	if err = os.WriteFile(filepath.Join(o.work, "tools", "roles.sql"), roles, 0o600); err != nil {
		t.Fatal(err)
	}
	return o
}

// roleURL opens a database as one of the shipped roles: with a login of its own where the cluster
// trusts it, else as the role the administrator's session takes before its first statement.
func (o *guideOwner) roleURL(t *testing.T, database, role string) string {
	t.Helper()
	u, err := url.Parse(o.dsn)
	if err != nil {
		t.Fatal(err)
	}
	if role != "" {
		login := *u
		login.User = url.User(role)
		if conn, err := pgx.Connect(context.Background(), login.String()); err == nil {
			_ = conn.Close(context.Background())
			u = &login
		} else {
			query := u.Query()
			query.Set("options", "-c role="+role)
			u.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
		}
	}
	u.Path = "/" + database
	return u.String()
}

// setValues fills in what the guide's first block asks for, and fails when that block asks for more. The
// two addresses that go on a command line hold no password, as in the guide.
func (o *guideOwner) setValues(t *testing.T, block string, old guideServer) {
	t.Helper()
	database := fmt.Sprintf("arkism_restored_%d", time.Now().UnixNano())
	t.Cleanup(func() { o.sql(t, o.dsn, "DROP DATABASE IF EXISTS "+database+" WITH (FORCE)") })
	admin, err := url.Parse(o.dsn)
	if err != nil {
		t.Fatal(err)
	}
	password, _ := admin.User.Password()
	open := strings.NewReplacer(admin.User.String()+"@", url.User(admin.User.Username()).String()+"@")
	mine := map[string]string{"NEW_DATABASE": database, "INIT_PASSWORD": "unused", "APP_PASSWORD": "unused", "ADMIN_PASSWORD": password, "PGPASSWORD": password,
		"ADMIN_DATABASE_URL": open.Replace(admin.String()), "INIT_DATABASE_URL": open.Replace(o.roleURL(t, database, "arkism_init")),
		"APP_DATABASE_URL": o.roleURL(t, database, "arkism_app"), "OLD_DATABASE_URL": old.url(t, "arkism_init"),
		"MEMORY_WORKER_TOKEN": o.read(t, "worker-token"), "MEMORY_SESSION_ARCHIVE_KEY": o.read(t, "archive-key")}
	for _, name := range regexp.MustCompile(`\b([A-Z][A-Z_]+)=`).FindAllStringSubmatch(block, -1) {
		if _, known := mine[name[1]]; !known {
			t.Fatalf("the guide asks for %s, which this test does not set", name[1])
		}
	}
	maps.Copy(o.values, mine)
}

func (o *guideOwner) env(extra map[string]string) []string {
	var env []string
	for name, value := range o.values {
		if _, replaced := extra[name]; !replaced {
			env = append(env, name+"="+value)
		}
	}
	for name, value := range extra {
		env = append(env, name+"="+value)
	}
	return env
}

func (o *guideOwner) bash(t *testing.T, script string) {
	t.Helper()
	o.runWith(t, nil, "bash", "-euo", "pipefail", "-c", script)
}

func (o *guideOwner) run(t *testing.T, args ...string) { t.Helper(); o.runWith(t, nil, args...) }

func (o *guideOwner) runWith(t *testing.T, extra map[string]string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	program := args[0]
	for _, dir := range filepath.SplitList(o.values["PATH"]) {
		if info, err := os.Stat(filepath.Join(dir, args[0])); err == nil && !info.IsDir() {
			program = filepath.Join(dir, args[0])
			break
		}
	}
	cmd := exec.CommandContext(ctx, program, args[1:]...)
	cmd.Dir, cmd.Env = o.work, o.env(extra)
	var out, diagnostics bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	// A script that fails may leave the server it started: that must not outlive the test.
	cmd.SysProcAttr, cmd.WaitDelay = &syscall.SysProcAttr{Setpgid: true}, 5*time.Second
	err := cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if err != nil {
		t.Fatalf("%s: %v\n%s\n%s", args[0], err, out.String(), diagnostics.String())
	}
	return out.String()
}

func (o *guideOwner) read(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(o.work, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func (o *guideOwner) sql(t *testing.T, dsn, statement string) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), dsn)
	if err == nil {
		defer conn.Close(context.Background())
		_, err = conn.Exec(context.Background(), statement)
	}
	if err != nil {
		t.Error(err)
	}
}

// guideServer is one database with its file folder, served as arkism_app.
type guideServer struct {
	owner                  *guideOwner
	database, blobs, token string
}

func (s guideServer) url(t *testing.T, role string) string {
	t.Helper()
	return s.owner.roleURL(t, s.database, role)
}

// newServer installs an Arkism by hand as guide/server.md says: roles, schema, one owner and one worker token.
func (o *guideOwner) newServer(t *testing.T, name string) guideServer {
	t.Helper()
	u, err := url.Parse(o.dsn)
	if err != nil {
		t.Fatal(err)
	}
	s := guideServer{owner: o, database: strings.TrimPrefix(u.Path, "/"), blobs: filepath.Join(o.work, name+"-files")}
	if err = os.Mkdir(s.blobs, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"arkism_init", "arkism_app"} { // another test process may be creating them too
		o.sql(t, o.dsn, "DO $$ BEGIN CREATE ROLE "+role+" LOGIN NOSUPERUSER NOBYPASSRLS; EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL; END $$")
	}
	o.run(t, "psql", o.dsn, "-q", "-v", "ON_ERROR_STOP=1", "-f", "tools/roles.sql")
	owner := map[string]string{"MEMORY_DATABASE_URL": s.url(t, "arkism_init")}
	o.runWith(t, owner, "memoryd", "--init-db")
	for _, principal := range [][3]string{{"owner-token", "management:owner", "human"}, {"worker-token", "worker", "service"}} {
		o.run(t, "memory-principal", "--generate-token-file", principal[0])
		owner["MEMORY_PRINCIPAL_TOKEN"] = o.read(t, principal[0])
		o.runWith(t, owner, "memory-principal", "--principal", principal[1], "--role", principal[2], "--organization", "default", "--project", "default", "--actions", "*")
	}
	s.token = o.read(t, "owner-token")
	if err = os.WriteFile(filepath.Join(o.work, "archive-key"), []byte(strings.Repeat("5a", 32)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return s
}

// serve runs the API as arkism_app while use talks to it.
func (s guideServer) serve(t *testing.T, use func(base string)) {
	t.Helper()
	address := freeAddress(t)
	env := map[string]string{"MEMORY_DATABASE_URL": s.url(t, "arkism_app"), "MEMORY_BLOB_DIRECTORY": s.blobs, "MEMORY_WORKER_TOKEN": s.owner.read(t, "worker-token"),
		"MEMORY_SESSION_ARCHIVE_KEY": s.owner.read(t, "archive-key")}
	served := false
	code := serveUntilSIGTERM(t, env, func(string) bool {
		response, err := http.Get("http://" + address + "/healthz")
		if err != nil {
			return false
		}
		_ = response.Body.Close()
		if response.StatusCode == http.StatusOK && !served {
			served = true
			use("http://" + address)
		}
		return served
	}, "-listen", address)
	if code != 0 {
		t.Fatal("the server stopped with", code)
	}
}

func (s guideServer) request(t *testing.T, method, address, contentType string, body []byte, want int) []byte {
	t.Helper()
	request, err := http.NewRequest(method, address, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+s.token)
	request.Header.Set("Idempotency-Key", fmt.Sprintf("restore-guide-%d", time.Now().UnixNano()))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != want {
		t.Fatalf("%s %s: %d %v %s", method, address, response.StatusCode, err, raw)
	}
	return raw
}

func (s guideServer) post(t *testing.T, address string, body map[string]any, want int) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err = json.Unmarshal(s.request(t, http.MethodPost, address, "application/json", raw, want), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

const guideMemory, guideFile = "The deploy window is Tuesday morning.", "attached file bytes\n"

// The texts of three doomed records: a memory, a suggestion, and a suggestion that is approved before it goes.
const guideDoomedMemory, guideDoomedSuggestion, guideDoomedOpen = "The gate code is on the blue card.", "The fence should be green.", "The spare key is under the third stone."

var guideScope = map[string]any{"workspace_id": "default", "project_id": "default", "user_id": "", "agent_id": ""}

const guideQuery = "?workspace_id=default&project_id=default&user_id=&agent_id="

// guideData is what the server holds when it is backed up. The doomed records are deleted after that; open is
// a suggestion that is approved first, so what is deleted is a memory with its id.
type guideData struct {
	memory, file string // the memory's id and the file's address
	doomed       struct{ memory, candidate, open, source, fromSource, work string }
}

func (s guideServer) fill(t *testing.T) (d guideData) {
	t.Helper()
	s.serve(t, func(base string) {
		d.memory, _ = s.remember(t, base, guideMemory)
		d.file = s.attach(t, base)
		d.doomed.memory, _ = s.remember(t, base, guideDoomedMemory)
		var members []any
		for _, id := range []string{d.memory, d.doomed.memory} {
			members = append(members, map[string]any{"collection": "memories", "id": id, "revision": s.revision(t, base+"/v1/memories/"+id)})
		}
		s.post(t, base+"/v1/digests/proposals", map[string]any{"scope": guideScope, "kind": "topic", "title": "House", "body": guideMemory + " " + guideDoomedMemory, "members": members}, http.StatusOK)
		candidate, _ := s.propose(t, base, guideDoomedSuggestion)
		d.doomed.candidate = candidate["id"].(string)
		candidate, _ = s.propose(t, base, guideDoomedOpen)
		d.doomed.open = candidate["id"].(string)
		d.doomed.fromSource, d.doomed.source = s.remember(t, base, "The appointment is on the ninth.")
		d.doomed.work = s.post(t, base+"/v1/work-checkpoints/save", map[string]any{"scope": guideScope, "id": "restore-guide", "event_id": "restore-guide-1",
			"expected_revision": 0, "package": map[string]any{"title": "sample work", "goal": "sample goal", "repository": "https://example.test/repo", "origin": "test"}}, http.StatusOK)["id"].(string)
	})
	return d
}

// forget deletes the doomed records as a person does, after the backup, and of the memory that stays only
// the suggestion it came from. The deletions of the source and the work record stay unfinished: the server
// is stopped before a worker comes to them.
func (s guideServer) forget(t *testing.T, d guideData) {
	t.Helper()
	s.serve(t, func(base string) {
		s.approve(t, base, d.doomed.open)
		for _, path := range []string{"/v1/memories/" + d.doomed.memory, "/v1/memory_candidates/" + d.doomed.candidate, "/v1/memories/" + d.doomed.open, "/v1/memory_candidates/" + d.memory} {
			s.delete(t, base+path)
		}
		for kind, id := range map[string]string{"source_event": d.doomed.source, "work_checkpoint": d.doomed.work} {
			s.post(t, base+"/v1/privacy/deletions", map[string]any{"scope": guideScope, "target_type": kind, "target_ids": []string{id},
				"reason": "owner_request", "idempotency_key": "restore-guide-" + kind}, http.StatusAccepted)
		}
	})
}

// propose saves a source with a memory candidate drawn from it.
func (s guideServer) propose(t *testing.T, base, text string) (candidate map[string]any, sourceID string) {
	t.Helper()
	source := s.post(t, base+"/v1/sources", map[string]any{"scope": guideScope, "kind": "document", "text": text, "origin_product": "brain",
		"source_ref": "restore-guide", "collected_at": "2026-01-01T00:00:00Z", "idempotency_key": fmt.Sprintf("source-%d", time.Now().UnixNano())}, http.StatusCreated)
	return s.post(t, base+"/v1/memory_candidates", map[string]any{"scope": guideScope, "kind": "decision", "text": text,
		"sources": []any{map[string]any{"source_id": source["id"], "locator": "original", "span": map[string]any{"content_hash": source["content_hash"], "start": 0, "end": len(text)}}}}, http.StatusCreated), source["id"].(string)
}

func (s guideServer) remember(t *testing.T, base, text string) (memoryID, sourceID string) {
	t.Helper()
	candidate, sourceID := s.propose(t, base, text)
	return s.approve(t, base, candidate["id"].(string)), sourceID
}

func (s guideServer) approve(t *testing.T, base, candidate string) (memoryID string) {
	t.Helper()
	address := base + "/v1/memory_candidates/" + candidate
	return s.post(t, address+"/review", map[string]any{"scope": guideScope, "expected_revision": s.revision(t, address), "action": "approve"}, http.StatusOK)["id"].(string)
}

func (s guideServer) revision(t *testing.T, address string) int64 {
	t.Helper()
	var record struct{ Revision int64 }
	if err := json.Unmarshal(s.request(t, http.MethodGet, address+guideQuery, "", nil, http.StatusOK), &record); err != nil {
		t.Fatal(err)
	}
	return record.Revision
}

// delete removes a memory or a suggestion as a person does.
func (s guideServer) delete(t *testing.T, address string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"scope": guideScope, "expected_revision": s.revision(t, address)})
	if err != nil {
		t.Fatal(err)
	}
	s.request(t, http.MethodDelete, address, "application/json", body, http.StatusAccepted)
}

func (s guideServer) attach(t *testing.T, base string) string {
	t.Helper()
	metadata, err := json.Marshal(map[string]any{"source": map[string]any{"scope": guideScope, "kind": "document", "origin_product": "brain", "source_ref": "restore-guide-file",
		"collected_at": "2026-01-01T00:00:00Z", "sensitivity": "public", "idempotency_key": "restore-guide-file"}, "artifact": map[string]any{"kind": "tool_output", "mime": "text/plain"}})
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, part := range []struct{ disposition, mime, text string }{
		{`form-data; name="metadata"`, "application/json", string(metadata)},
		{`form-data; name="file"; filename="a.txt"`, "text/plain", guideFile},
	} {
		w, err := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {part.disposition}, "Content-Type": {part.mime}})
		if err == nil {
			_, err = io.WriteString(w, part.text)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	var out struct{ Source, Artifact struct{ ID string } }
	if err = json.Unmarshal(s.request(t, http.MethodPost, base+"/v1/sources/ingest", form.FormDataContentType(), body.Bytes(), http.StatusCreated), &out); err != nil {
		t.Fatal(err)
	}
	return "/v1/sources/" + out.Source.ID + "/artifacts/" + out.Artifact.ID + guideQuery
}

// erase deletes a source and runs the worker until only a backup can still hold it.
func (s guideServer) erase(t *testing.T) (deletionID string) {
	t.Helper()
	s.serve(t, func(base string) {
		_, source := s.propose(t, base, "The old address is on the red card.")
		deletionID = s.post(t, base+"/v1/privacy/deletions", map[string]any{"scope": guideScope, "target_type": "source_event", "target_ids": []string{source},
			"reason": "owner_request", "idempotency_key": "restore-guide-before"}, http.StatusAccepted)["id"].(string)
	})
	s.finish(t, deletionID)
	time.Sleep(time.Second) // the name of an archive counts whole seconds
	return deletionID
}

// finish runs the worker until a deletion only waits for the backups that may still hold the data.
func (s guideServer) finish(t *testing.T, deletionID string) {
	t.Helper()
	env := map[string]string{"MEMORY_DATABASE_URL": s.url(t, "arkism_app"), "MEMORY_WORKER_TOKEN": s.owner.read(t, "worker-token"),
		"MEMORY_SESSION_ARCHIVE_KEY": s.owner.read(t, "archive-key"), "MEMORY_EMBEDDER": "none"}
	waits := func(string) bool { return s.deletionState(t, deletionID) == "waiting_for_retention_or_backup" }
	if code := serveUntilSIGTERM(t, env, waits, "-worker"); code != 0 {
		t.Fatal("the worker stopped with", code)
	}
}

func (s guideServer) deletionState(t *testing.T, id string) string {
	t.Helper()
	return s.value(t, "SELECT doc->'privacy_deletion'->>'state' FROM arkism.memory_records WHERE collection='jobs' AND id=$1", id)
}

// value reads one text from the database as its administrator, past row security.
func (s guideServer) value(t *testing.T, query, argument string) (value string) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), s.url(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if err = conn.QueryRow(context.Background(), query, argument).Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

// pack backs the server up with the guide's own commands for a server without containers.
func (o *guideOwner) pack(t *testing.T, s guideServer, erased string) {
	t.Helper()
	services := filepath.Join(o.work, "services")
	if err := os.WriteFile(filepath.Join(o.work, "bin", "sudo"), []byte("#!/bin/sh\necho \"$*\" >>'"+services+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	o.values["ADMIN_DATABASE_URL"], o.values["MEMORY_BLOB_DIRECTORY"], o.values["TMPDIR"] = s.url(t, ""), s.blobs, o.work
	o.bash(t, guideBlocks(t, "## Server")[0]) // the key pair
	blocks := guideBlocks(t, "### Back up a server without containers")
	o.bash(t, blocks[0])
	delete(o.values, "MEMORY_BLOB_DIRECTORY")
	if calls := o.read(t, "services"); calls != "systemctl stop arkism-worker arkism-api\nsystemctl start arkism-api arkism-worker" {
		t.Error("the server is not stopped and started again:", calls)
	}
	archives, err := filepath.Glob(filepath.Join(o.work, "backups", "arkism-prod-pg-*.cms"))
	if err != nil || len(archives) != 1 {
		t.Fatal("archives", archives, err)
	}
	// The cleanup counts the archive, and no older one can hold what was erased before it.
	o.values["MEMORY_DATABASE_URL"], o.values["MEMORY_WORKER_TOKEN"] = s.url(t, "arkism_app"), o.read(t, "worker-token")
	o.bash(t, blocks[1])
	delete(o.values, "MEMORY_DATABASE_URL")
	if report := o.read(t, "retention.json"); !strings.Contains(report, `"retained": 1, "excluded": 0`) {
		t.Error("the cleanup does not know the archive:", report)
	}
	if state := s.deletionState(t, erased); state != "verifying" { // the worker's last step
		t.Error("the deletion does not go on after the cleanup:", state)
	}
	o.run(t, "mv", archives[0], "X.cms")
}

// check starts the restored server and reads everything back; its schema, row policies and rights must be the source's.
func (s guideServer) check(t *testing.T, source guideServer, d guideData) {
	t.Helper()
	if got, want := s.schema(t), source.schema(t); got != want {
		t.Error("the restored schema, policies or rights differ from the source's:\n" + firstDifference(got, want))
	}
	for _, text := range []string{guideDoomedMemory, guideDoomedSuggestion, guideDoomedOpen} { // nor may anything written from it keep a copy; the document it was found in stays
		if kept := s.value(t, "SELECT coalesce(string_agg(collection || '/' || id, ' '), '') FROM arkism.memory_records WHERE collection <> 'sources' AND strpos(doc::text, $1) > 0", text); kept != "" {
			t.Errorf("%q was deleted after the backup and is still in %s", text, kept)
		}
	}
	s.serve(t, func(base string) {
		var memory struct{ Text string }
		if err := json.Unmarshal(s.request(t, http.MethodGet, base+"/v1/memories/"+d.memory+guideQuery, "", nil, http.StatusOK), &memory); err != nil || memory.Text != guideMemory {
			t.Error("restored memory", memory.Text, err)
		}
		if got := s.request(t, http.MethodGet, base+d.file, "", nil, http.StatusOK); string(got) != guideFile {
			t.Errorf("restored file %q", got)
		}
		for _, path := range []string{"/v1/memories/" + d.doomed.memory, "/v1/memory_candidates/" + d.doomed.candidate, "/v1/memories/" + d.doomed.open, "/v1/memory_candidates/" + d.doomed.open,
			"/v1/memory_candidates/" + d.memory, "/v1/sources/" + d.doomed.source, "/v1/memories/" + d.doomed.fromSource} {
			s.request(t, http.MethodGet, base+path+guideQuery, "", nil, http.StatusNotFound) // deleted after the backup
		}
		s.post(t, base+"/v1/work-checkpoints/get", map[string]any{"scope": guideScope, "id": d.doomed.work}, http.StatusNotFound)
		s.remember(t, base, "A memory saved after the restore.")
	})
}

// schema is the database's definition as pg_dump prints it, without its per-run marker lines.
func (s guideServer) schema(t *testing.T) string {
	t.Helper()
	return regexp.MustCompile(`(?m)^\\(un)?restrict .*$`).ReplaceAllString(s.owner.runWith(t, nil, "pg_dump", "-s", s.url(t, "")), "")
}

func firstDifference(got, want string) string {
	a, b := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return "restored: " + a[i] + "\nsource:   " + b[i]
		}
	}
	return fmt.Sprintf("%d restored lines, %d source lines", len(a), len(b))
}
