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
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const restoreGuide = "../../guide/backup-restore.md"

// guide/backup-restore.md, run as an owner runs it: a server with the roles of tools/roles.sql is backed
// up and restored by the commands printed there, and a server started as arkism_app must then hold
// everything. A command that stops working fails here and not at somebody's restore.
func TestRestoreGuideEndsInAServerWithAllData(t *testing.T) {
	o := newGuideOwner(t)
	source := o.newServer(t, "source")
	memoryID, file := source.fill(t)
	o.pack(t, source)
	blocks := guideBlocks(t, "### Restore")
	o.setValues(t, blocks[0])
	for i, block := range blocks {
		if strings.Contains(block, "--restored-dump") { // the way without a bundle has its own test
			blocks[i] = ""
		}
	}
	o.bash(t, strings.Join(blocks[1:], "\n"))
	restored := guideServer{owner: o, database: o.values["NEW_DATABASE"], blobs: filepath.Join(o.work, "restore", "files"), token: source.token}
	restored.check(t, source, memoryID, file)
}

// The same steps for a plain dump and a copy of the file folder, which have no bundle to unpack.
func TestRestoreGuideWithoutABundle(t *testing.T) {
	o := newGuideOwner(t)
	source := o.newServer(t, "source")
	memoryID, file := source.fill(t)
	restore := filepath.Join(o.work, "restore")
	o.run(t, "mkdir", restore)
	o.run(t, "pg_dump", "-Fc", "-f", filepath.Join(o.work, "old.dump"), source.url(t, ""))
	o.run(t, "cp", filepath.Join(o.work, "old.dump"), filepath.Join(restore, "database.archive"))
	o.run(t, "cp", "-r", source.blobs, filepath.Join(restore, "files"))
	blocks := guideBlocks(t, "### Restore")
	o.setValues(t, blocks[0])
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
	o.bash(t, script)
	restored := guideServer{owner: o, database: o.values["NEW_DATABASE"], blobs: filepath.Join(restore, "files"), token: source.token}
	restored.check(t, source, memoryID, file)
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

// setValues fills in what the guide's first block asks for, and fails when that block asks for more.
func (o *guideOwner) setValues(t *testing.T, block string) {
	t.Helper()
	database := fmt.Sprintf("arkism_restored_%d", time.Now().UnixNano())
	t.Cleanup(func() { o.sql(t, o.dsn, "DROP DATABASE IF EXISTS "+database+" WITH (FORCE)") })
	mine := map[string]string{"ADMIN_DATABASE_URL": o.dsn, "NEW_DATABASE": database, "INIT_PASSWORD": "unused", "APP_PASSWORD": "unused",
		"INIT_DATABASE_URL": o.roleURL(t, database, "arkism_init"), "APP_DATABASE_URL": o.roleURL(t, database, "arkism_app"), "MEMORY_WORKER_TOKEN": o.read(t, "worker-token")}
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
	if err := cmd.Run(); err != nil {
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
	return s
}

// serve runs the API as arkism_app while use talks to it.
func (s guideServer) serve(t *testing.T, use func(base string)) {
	t.Helper()
	address := freeAddress(t)
	env := map[string]string{"MEMORY_DATABASE_URL": s.url(t, "arkism_app"), "MEMORY_BLOB_DIRECTORY": s.blobs, "MEMORY_WORKER_TOKEN": s.owner.read(t, "worker-token")}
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

var guideScope = map[string]any{"workspace_id": "default", "project_id": "default", "user_id": "", "agent_id": ""}

const guideQuery = "?workspace_id=default&project_id=default&user_id=&agent_id="

// fill saves one approved memory and one file, and returns the memory's id and the file's address.
func (s guideServer) fill(t *testing.T) (memoryID, file string) {
	t.Helper()
	s.serve(t, func(base string) { memoryID, file = s.remember(t, base, guideMemory), s.attach(t, base) })
	return memoryID, file
}

func (s guideServer) remember(t *testing.T, base, text string) string {
	t.Helper()
	source := s.post(t, base+"/v1/sources", map[string]any{"scope": guideScope, "kind": "document", "text": text, "origin_product": "brain",
		"source_ref": "restore-guide", "collected_at": "2026-01-01T00:00:00Z", "idempotency_key": fmt.Sprintf("source-%d", time.Now().UnixNano())}, http.StatusCreated)
	candidate := s.post(t, base+"/v1/memory_candidates", map[string]any{"scope": guideScope, "kind": "decision", "text": text,
		"sources": []any{map[string]any{"source_id": source["id"], "locator": "original", "span": map[string]any{"content_hash": source["content_hash"], "start": 0, "end": len(text)}}}}, http.StatusCreated)
	memory := s.post(t, base+"/v1/memory_candidates/"+candidate["id"].(string)+"/review", map[string]any{"scope": guideScope, "expected_revision": candidate["revision"], "action": "approve"}, http.StatusOK)
	return memory["id"].(string)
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

// pack backs the server up with the guide's own commands for a server without containers.
func (o *guideOwner) pack(t *testing.T, s guideServer) {
	t.Helper()
	services := filepath.Join(o.work, "services")
	if err := os.WriteFile(filepath.Join(o.work, "bin", "sudo"), []byte("#!/bin/sh\necho \"$*\" >>'"+services+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	o.values["ADMIN_DATABASE_URL"], o.values["MEMORY_BLOB_DIRECTORY"], o.values["TMPDIR"] = s.url(t, ""), s.blobs, o.work
	o.bash(t, guideBlocks(t, "## Server")[0]) // the key pair
	o.bash(t, guideBlocks(t, "### Back up a server without containers")[0])
	delete(o.values, "MEMORY_BLOB_DIRECTORY")
	if calls := o.read(t, "services"); calls != "systemctl stop arkism-worker arkism-api\nsystemctl start arkism-api arkism-worker" {
		t.Error("the server is not stopped and started again:", calls)
	}
	archives, err := filepath.Glob(filepath.Join(o.work, "backups", "arkism-prod-pg-*.cms"))
	if err != nil || len(archives) != 1 {
		t.Fatal("archives", archives, err)
	}
	o.run(t, "mv", archives[0], "X.cms")
}

// check starts the restored server and reads everything back; its schema, row policies and rights must be the source's.
func (s guideServer) check(t *testing.T, source guideServer, memoryID, file string) {
	t.Helper()
	if got, want := s.schema(t), source.schema(t); got != want {
		t.Error("the restored schema, policies or rights differ from the source's:\n" + firstDifference(got, want))
	}
	s.serve(t, func(base string) {
		var memory struct{ Text string }
		if err := json.Unmarshal(s.request(t, http.MethodGet, base+"/v1/memories/"+memoryID+guideQuery, "", nil, http.StatusOK), &memory); err != nil || memory.Text != guideMemory {
			t.Error("restored memory", memory.Text, err)
		}
		if got := s.request(t, http.MethodGet, base+file, "", nil, http.StatusOK); string(got) != guideFile {
			t.Errorf("restored file %q", got)
		}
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
