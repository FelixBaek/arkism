package backup

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// fakeRecovery is memoryd --recovery on a restored database, as far as replay-deletions uses it.
type fakeRecovery struct {
	status, identity string               // /healthz status; identity "" = the server cannot say which database it holds
	present          map[string]bool      // records of the backup, as "collection/id"; false: locked by a deletion, so nobody can read it
	known            map[string][2]string // privacy deletions of the backup: state and legal hold
	spaces           []string             // projects of workspace w that the token opens there; nil: p and other
	elsewhere        int                  // the answer for any other project
	refuse           map[string]int       // "METHOD path" -> status code
	changes          []string             // everything that was not a GET, in order
	reads            int
	tokens           map[string]bool
}

func (f *fakeRecovery) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.tokens[r.Header.Get("Authorization")] = true
	raw, _ := io.ReadAll(r.Body)
	var body struct {
		Scope            map[string]string
		ExpectedRevision int64    `json:"expected_revision"`
		TargetType       string   `json:"target_type"`
		TargetIDs        []string `json:"target_ids"`
		Reason           string
		IdempotencyKey   string `json:"idempotency_key"`
	}
	_ = json.Unmarshal(raw, &body)
	record := strings.TrimPrefix(r.URL.Path, "/v1/")
	project := body.Scope["project_id"] + r.URL.Query().Get("project_id")
	if r.Method == http.MethodGet {
		f.reads++
	}
	code, answer := http.StatusNotFound, map[string]any{"code": "not_found"}
	switch path := r.URL.Path; {
	case f.refuse[r.Method+" "+path] != 0:
		code, answer = f.refuse[r.Method+" "+path], map[string]any{"code": "refused_here"}
	case project != "" && !slices.Contains(f.spaces, project):
		f.changes = append(f.changes, "asked in "+project)
		code = f.elsewhere
	case path == "/recovery-spaces":
		spaces := []map[string]string{}
		for _, project := range f.spaces {
			spaces = append(spaces, map[string]string{"workspace_id": "w", "project_id": project})
		}
		code, answer = http.StatusOK, map[string]any{"spaces": spaces}
	case path == "/healthz":
		code, answer = http.StatusOK, map[string]any{"status": f.status}
	case path == "/recovery-identity" && f.identity != "":
		code, answer = http.StatusOK, map[string]any{"restored_identity": f.identity}
	case path == "/recovery-identity":
		code = http.StatusServiceUnavailable
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/v1/privacy/deletions/"):
		if known, ok := f.known[strings.TrimPrefix(path, "/v1/privacy/deletions/")]; ok {
			code, answer = http.StatusOK, map[string]any{"privacy_deletion": map[string]any{"state": known[0], "legal_hold_status": known[1]}}
		}
	case r.Method == http.MethodGet && f.present[record]:
		code, answer = http.StatusOK, map[string]any{"revision": 7}
	case r.Method == http.MethodDelete && f.present[record] && body.ExpectedRevision == 7:
		f.changes = append(f.changes, "delete "+project+" "+record)
		delete(f.present, record)
		code, answer = http.StatusAccepted, map[string]any{}
	case path == "/v1/privacy/deletions" && body.TargetType == "source_event" && !f.holds("sources/"+body.TargetIDs[0]):
	case path == "/v1/privacy/deletions" && body.Reason == "restore_replay" && restoreKey(body.IdempotencyKey):
		f.changes = append(f.changes, "ask "+project+" "+body.TargetType+" "+strings.Join(body.TargetIDs, ","))
		code, answer = http.StatusAccepted, map[string]any{}
	case path == "/v1/session-archives/expire":
		f.changes = append(f.changes, "expire "+project)
		code, answer = http.StatusOK, map[string]any{"expired": []string{}}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(answer)
}

func (f *fakeRecovery) holds(record string) bool {
	_, ok := f.present[record]
	return ok
}

// restoreKey is the form in which memoryd --inspect-restored-recovery finds a repeated deletion.
func restoreKey(key string) bool {
	for _, kind := range []string{"restore-source-", "restore-work-", "restore-request-"} {
		if hash, ok := strings.CutPrefix(key, kind); ok && len(hash) == 64 {
			return true
		}
	}
	return false
}

const deletionLists = `{"version":3,"source_identity":"db-1","ledgers":[
 {"version":2,"scope":{"workspace_id":"w","project_id":"p","user_id":"","agent_id":""},
  "targets":[{"collection":"sources","id":"s1"},{"collection":"work_checkpoints","id":"w1"},{"collection":"memories","id":"m1"},
             {"collection":"memories","id":"newer"},{"collection":"memory_candidates","id":"c1"}],
  "privacy_requests":[
   {"id":"p1","target_type":"source_event","target_ids":["s1","s2"],"state":"quarantined","legal_hold_status":"none"},
   {"id":"p2","target_type":"work_checkpoint","target_ids":["w2"],"state":"quarantined","legal_hold_status":"none"},
   {"id":"p3","target_type":"trace","target_ids":["t1"],"state":"completed","legal_hold_status":"none"},
   {"id":"asked-before","target_type":"work_checkpoint","target_ids":["w3"],"state":"completed","legal_hold_status":"none"},
   {"id":"cancelled","target_type":"work_checkpoint","target_ids":["w4"],"state":"cancelled","legal_hold_status":"none"}]},
 {"version":2,"scope":{"workspace_id":"w","project_id":"other","user_id":"","agent_id":""},"targets":[{"collection":"memories","id":"m2"}],"privacy_requests":[]}]}`

// replayDeletions runs the command against f and returns its exit code, its answer and its messages.
func replayDeletions(t *testing.T, f *fakeRecovery, list string, args ...string) (int, map[string]any, string) {
	t.Helper()
	f.tokens = map[string]bool{}
	if f.status == "" {
		f.status = "recovery"
	}
	if f.spaces == nil {
		f.spaces = []string{"p", "other"}
	}
	server := httptest.NewServer(f)
	defer server.Close()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "deleted.json"), list)
	write(t, filepath.Join(dir, "token"), "the-token\n")
	code, out, messages := run(t, append([]string{"replay-deletions", "--input", filepath.Join(dir, "deleted.json"), "--url", server.URL, "--token-file", filepath.Join(dir, "token")}, args...))
	var answer map[string]any
	if out != "" {
		if err := json.Unmarshal([]byte(out), &answer); err != nil {
			t.Fatal(err, out)
		}
	}
	return code, answer, messages
}

func backupRecords() map[string]bool {
	return map[string]bool{"memories/m1": true, "memories/m2": true, "memories/kept": true, "memory_candidates/c1": true, "sources/s1": true, "sources/s2": true}
}

// Each kind goes to the route that deletes it, memories before the sources that would lock them; what the
// backup does not hold, what was asked for before it and what was cancelled is left alone.
func TestReplayDeletionsDeletesEachKindOnItsOwnRoute(t *testing.T) {
	f := &fakeRecovery{identity: "db-1", present: backupRecords(), known: map[string][2]string{"asked-before": {"quarantined", "none"}}}
	code, answer, messages := replayDeletions(t, f, deletionLists, "--execute")
	want := []string{"delete p memories/m1", "delete p memory_candidates/c1", "ask p source_event s1", "ask p source_event s2", "ask p work_checkpoint w2", "ask p trace t1",
		"ask p work_checkpoint w1", "expire p", "delete other memories/m2", "expire other"}
	if code != 0 || messages != "" || !reflect.DeepEqual(f.changes, want) {
		t.Errorf("exit %d, %q\ngot  %v\nwant %v", code, messages, f.changes, want)
	}
	if !f.present["memories/kept"] {
		t.Error("a memory that nobody deleted is gone")
	}
	deleted := map[string]any{"memories": 2.0, "memory_candidates": 1.0, "sources": 2.0, "work_checkpoints": 2.0, "execution_traces": 1.0, "subjects": 0.0}
	if !reflect.DeepEqual(answer, map[string]any{"mode": "execute", "deleted": deleted, "already_gone": 1.0, "expired_sessions": 0.0, "not_done": 0.0}) {
		t.Errorf("answer %v", answer)
	}
}

func TestReplayDeletionsPreviewChangesNothing(t *testing.T) {
	f := &fakeRecovery{identity: "db-1", present: backupRecords()}
	code, answer, _ := replayDeletions(t, f, deletionLists)
	if code != 0 || len(f.changes) != 0 || answer["mode"] != "preview" || answer["to_delete"].(map[string]any)["memories"] != 2.0 {
		t.Errorf("exit %d, changes %v, answer %v", code, f.changes, answer)
	}
}

// A suggestion keeps its id when it is approved. Approved after the backup and then deleted, it is a memory
// in the list and still an open suggestion, with the same text, in the backup. The other way round a deleted
// suggestion says nothing about the memory approved from it.
func TestReplayDeletionsFindsAMemoryThatWasStillASuggestion(t *testing.T) {
	list := `{"version":3,"source_identity":"db-1","ledgers":[{"version":2,"scope":{"workspace_id":"w","project_id":"p","user_id":"","agent_id":""},
	 "targets":[{"collection":"memory_candidates","id":"both"},{"collection":"memory_candidates","id":"kept"},{"collection":"memories","id":"approved-later"},
	            {"collection":"memories","id":"both"}],"privacy_requests":[]}]}`
	for _, args := range [][]string{nil, {"--execute"}} {
		f := &fakeRecovery{identity: "db-1", present: map[string]bool{"memory_candidates/approved-later": true, "memory_candidates/both": true,
			"memory_candidates/kept": true, "memories/kept": true}}
		code, answer, messages := replayDeletions(t, f, list, args...)
		counted, want := "to_delete", []string(nil)
		if args != nil {
			counted, want = "deleted", []string{"delete p memory_candidates/both", "delete p memory_candidates/kept", "delete p memory_candidates/approved-later", "expire p"}
		}
		if code != 0 || messages != "" || !reflect.DeepEqual(f.changes, want) || !f.present["memories/kept"] {
			t.Errorf("%v: exit %d, %q, changes %v, left %v", args, code, messages, f.changes, f.present)
		}
		if found, _ := answer[counted].(map[string]any); found["memory_candidates"] != 3.0 || found["memories"] != 0.0 || answer["already_gone"] != 0.0 {
			t.Errorf("%v: answer %v", args, answer)
		}
	}
}

// The backup knows a space that was renamed since under its old name only. Its deletions are not done, whether
// the token could act under the new name or not. That is said once for the space, before anything is asked
// there: a rename needs a name that nobody uses. A space without deletions is not worth a word.
func TestReplayDeletionsNamesASpaceThatTheBackupDoesNotHold(t *testing.T) {
	list := `{"version":3,"source_identity":"db-1","ledgers":[
	 {"version":2,"scope":{"workspace_id":"w","project_id":"new-name","user_id":"","agent_id":""},"targets":[{"collection":"memories","id":"m1"}],"privacy_requests":[]},
	 {"version":2,"scope":{"workspace_id":"w","project_id":"new-name","user_id":"u","agent_id":""},"targets":[],
	  "privacy_requests":[{"id":"p1","target_type":"work_checkpoint","target_ids":["w1"],"state":"completed","legal_hold_status":"none"}]},
	 {"version":2,"scope":{"workspace_id":"w","project_id":"nothing-deleted","user_id":"","agent_id":""},"targets":[],
	  "privacy_requests":[{"id":"p2","target_type":"work_checkpoint","target_ids":["w2"],"state":"cancelled","legal_hold_status":"none"}]},
	 {"version":2,"scope":{"workspace_id":"w","project_id":"other","user_id":"","agent_id":""},"targets":[{"collection":"memories","id":"m2"}],"privacy_requests":[]}]}`
	for _, elsewhere := range []int{http.StatusForbidden, http.StatusNotFound} {
		f := &fakeRecovery{identity: "db-1", present: backupRecords(), spaces: []string{"old-name", "other"}, elsewhere: elsewhere}
		code, answer, messages := replayDeletions(t, f, list, "--execute")
		if want := []string{"delete other memories/m2", "expire other"}; code != 1 || answer["not_done"] != 1.0 || !reflect.DeepEqual(f.changes, want) {
			t.Errorf("%d: exit %d, answer %v, changes %v", elsewhere, code, answer, f.changes)
		}
		if strings.Count(messages, "\n") != 1 || !strings.Contains(messages, "no space w/new-name that this token opens") || !strings.Contains(messages, "repeat the rename") {
			t.Errorf("%d: messages\n%s", elsewhere, messages)
		}
	}
}

// The answer of POST /v1/deletions/export names no database, and older ones have no requests.
const deletionListOfOneScope = `{"version":1,"scope":{"workspace_id":"w","project_id":"p"},"targets":[{"collection":"memories","id":"m1"},{"collection":"sources","id":"s1"}]}`

// Whoever knows that the list and the database belong together says so where nothing else can tell.
func TestReplayDeletionsWithoutTheIdentityCheck(t *testing.T) {
	for name, c := range map[string]struct{ identity, list string }{
		"a list that names no database": {"db-1", deletionListOfOneScope}, "a server that names none": {"", deletionListOfOneScope},
	} {
		f := &fakeRecovery{identity: c.identity, present: backupRecords()}
		code, _, messages := replayDeletions(t, f, c.list, "--execute", "--no-identity-check")
		if want := []string{"delete p memories/m1", "ask p source_event s1", "expire p"}; code != 0 || !reflect.DeepEqual(f.changes, want) {
			t.Errorf("%s: exit %d, %q, changes %v", name, code, messages, f.changes)
		}
	}
}

func TestReplayDeletionsRefusesTheWrongServerOrList(t *testing.T) {
	for name, c := range map[string]struct {
		server fakeRecovery
		list   string
		args   []string
		want   string
		quiet  bool // the token must not leave this computer's file
	}{
		"a server open to everyone": {fakeRecovery{status: "ok"}, deletionLists, nil, "is not memoryd --recovery; nothing was deleted", true},
		"another computer":          {fakeRecovery{}, deletionLists, []string{"--url", "http://192.0.2.1:8092"}, "listens on this computer only", true},
		"another database":          {fakeRecovery{identity: "db-2"}, deletionLists, nil, "another Arkism database", false},
		"another one all the same":  {fakeRecovery{identity: "db-2"}, deletionLists, []string{"--no-identity-check"}, "another Arkism database", false},
		"a server that names none":  {fakeRecovery{}, deletionLists, nil, "cannot say which database it holds; nothing was deleted", false},
		"a list that names none":    {fakeRecovery{identity: "db-1"}, deletionListOfOneScope, nil, "does not say which database it comes from; nothing was deleted", true},
		"the restored list":         {fakeRecovery{}, `{"version":4,"restored_identity":"db-1","ledgers":[]}`, nil, "the list of a restored database", true},
		"not a list":                {fakeRecovery{}, `{"memories":[]}`, nil, "is not a deletion list", true},
		"not JSON":                  {fakeRecovery{}, `deleted`, nil, "is not a deletion list", true},
		"a token of later":          {fakeRecovery{identity: "db-1", spaces: []string{}}, deletionLists, nil, "the token is not accepted", false},
		"no token":                  {fakeRecovery{identity: "db-1", refuse: map[string]int{"GET /recovery-spaces": http.StatusUnauthorized}}, deletionLists, nil, "the token is not accepted", false},
		"an older server":           {fakeRecovery{identity: "db-1", refuse: map[string]int{"GET /recovery-spaces": http.StatusNotFound}}, deletionLists, nil, "use the memoryd that came with this arkism", false},
	} {
		c.server.present = backupRecords()
		code, answer, messages := replayDeletions(t, &c.server, c.list, append(c.args, "--execute")...)
		if code != 1 || answer != nil || len(c.server.changes) != 0 || !strings.Contains(messages, c.want) {
			t.Errorf("%s: exit %d, changes %v, %q", name, code, c.server.changes, messages)
		}
		if c.quiet && c.server.tokens["Bearer the-token"] {
			t.Errorf("%s: the token was sent", name)
		}
	}
}

// What the command cannot do is said and ends in a failure, and the rest is deleted all the same.
func TestReplayDeletionsReportsWhatIsLeft(t *testing.T) {
	list := `{"version":3,"source_identity":"db-1","ledgers":[{"version":2,"scope":{"workspace_id":"w","project_id":"p","user_id":"","agent_id":""},
	 "targets":[{"collection":"memories","id":"m1"},{"collection":"memories","id":"m2"},{"collection":"memory_candidates","id":"c1"},{"collection":"later_kind","id":"x"}],
	 "privacy_requests":[
	  {"id":"held","target_type":"source_event","target_ids":["s1"],"state":"quarantined","legal_hold_status":"held"},
	  {"id":"held-since","target_type":"source_event","target_ids":["s2"],"state":"quarantined","legal_hold_status":"held"}]}]}`
	f := &fakeRecovery{identity: "db-1", present: backupRecords(), known: map[string][2]string{"held-since": {"quarantined", "none"}},
		refuse: map[string]int{"GET /v1/memories/m1": http.StatusForbidden, "DELETE /v1/memories/m2": http.StatusConflict}}
	code, answer, messages := replayDeletions(t, f, list, "--execute")
	if want := []string{"delete p memory_candidates/c1", "expire p"}; code != 1 || answer["not_done"] != 5.0 || !reflect.DeepEqual(f.changes, want) {
		t.Errorf("exit %d, answer %v, changes %v", code, answer, f.changes)
	}
	for _, part := range []string{"memories m1 in w/p//: the token may not act there", "memories m2 in w/p//: ", "refused_here", "later_kind x", "held in w/p// is on legal hold and was not repeated",
		"held-since in w/p// was put on legal hold after the backup"} {
		if !strings.Contains(messages, part) {
			t.Errorf("no %q in\n%s", part, messages)
		}
	}
}

// The server finishes what was asked for before the backup, but not a deletion that failed or is on legal
// hold: when the old server went on with one since, it is asked for again or left to the owner in words.
func TestReplayDeletionsFollowsDeletionsTheBackupKnows(t *testing.T) {
	list := `{"version":3,"source_identity":"db-1","ledgers":[{"version":2,"scope":{"workspace_id":"w","project_id":"p","user_id":"","agent_id":""},
	 "targets":[{"collection":"sources","id":"released"},{"collection":"sources","id":"failed"},{"collection":"sources","id":"running"}],
	 "privacy_requests":[
	  {"id":"a-later","target_type":"source_event","target_ids":["running"],"state":"completed","legal_hold_status":"none"},
	  {"id":"b-later","target_type":"source_event","target_ids":["failed"],"state":"completed","legal_hold_status":"none"},
	  {"id":"p-failed","target_type":"source_event","target_ids":["failed"],"state":"failed","legal_hold_status":"none"},
	  {"id":"p-failed-there-too","target_type":"source_event","target_ids":["stuck"],"state":"failed","legal_hold_status":"none"},
	  {"id":"p-held","target_type":"source_event","target_ids":["held"],"state":"held","legal_hold_status":"held"},
	  {"id":"p-released","target_type":"source_event","target_ids":["released"],"state":"completed","legal_hold_status":"released"},
	  {"id":"p-running","target_type":"source_event","target_ids":["running"],"state":"completed","legal_hold_status":"none"}]}]}`
	f := &fakeRecovery{identity: "db-1", present: map[string]bool{"sources/running": false, "sources/failed": false, "sources/stuck": false, "sources/held": false, "sources/released": false},
		known: map[string][2]string{"p-failed": {"failed", "none"}, "p-failed-there-too": {"failed", "none"}, "p-held": {"held", "held"}, "p-released": {"held", "held"}, "p-running": {"purging_runtime", "none"}}}
	code, answer, messages := replayDeletions(t, f, list, "--execute")
	if want := []string{"ask p source_event failed", "expire p"}; code != 1 || answer["not_done"] != 1.0 || answer["already_gone"] != 0.0 || !reflect.DeepEqual(f.changes, want) {
		t.Errorf("exit %d, answer %v, changes %v", code, answer, f.changes)
	}
	if want := "p-released in w/p// is still on legal hold here"; !strings.Contains(messages, want) || !strings.Contains(messages, "release the hold when the API runs") || strings.Count(messages, "\n") != 1 {
		t.Errorf("no %q in\n%s", want, messages)
	}
}

func TestReplayDeletionsNeedsItsFiles(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "deleted.json")
	if code, _, _ := run(t, []string{"replay-deletions"}); code != 2 {
		t.Error("exit without --input:", code)
	}
	if code, out, messages := run(t, []string{"replay-deletions", "--input", missing, "--token-file", missing}); code != 1 || out != "" || !strings.Contains(messages, "no such file") {
		t.Error(code, out, messages)
	}
}
