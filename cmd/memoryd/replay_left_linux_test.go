package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/memory"
)

// copied is this server as it is now, in a database of its own: what a backup restores.
func (s guideServer) copied(t *testing.T) guideServer {
	t.Helper()
	o := s.owner
	o.setValues(t, guideBlocks(t, "### Restore")[0], s)
	copied := s
	copied.database = o.values["NEW_DATABASE"]
	o.sql(t, os.Getenv("POSTGRES_TEST_DSN"), "CREATE DATABASE "+copied.database+" TEMPLATE "+s.database)
	o.run(t, "psql", copied.url(t, ""), "-q", "-v", "ON_ERROR_STOP=1", "-f", "tools/roles.sql")
	return copied
}

// replayWithRest runs the guide's step 4 and expects it to end with an error; it returns the answer and the messages.
func (o *guideOwner) replayWithRest(t *testing.T) (answer, messages string) {
	t.Helper()
	for _, block := range guideBlocks(t, "### Restore") {
		if command, _, ok := strings.Cut(block, "--execute\n"); ok {
			o.bash(t, atFreeAddress(t, command+"--execute > answer 2> messages && kill $! && exit 1\nkill $!"))
			return o.read(t, "answer"), o.read(t, "messages")
		}
	}
	t.Fatal("the guide no longer runs arkism replay-deletions")
	return "", ""
}

// replay runs the guide's step 4 as it stands.
func (o *guideOwner) replay(t *testing.T) {
	t.Helper()
	for _, block := range guideBlocks(t, "### Restore") {
		if strings.Contains(block, "arkism replay-deletions") {
			o.bash(t, atFreeAddress(t, block))
		}
	}
}

// The replay against a real server whose copy holds deletions in a state that the old one has left behind:
// one on legal hold, released since, and one that failed and was asked for again.
func TestReplayNamesWhatIsLeftToTheOwner(t *testing.T) {
	o := newGuideOwner(t)
	source := o.newServer(t, "source")
	sources, deletions := map[string]string{}, map[string]string{}
	ask := func(base, name, key string) {
		deletions[key] = source.post(t, base+"/v1/privacy/deletions", map[string]any{"scope": guideScope, "target_type": "source_event", "target_ids": []string{sources[name]},
			"reason": "owner_request", "idempotency_key": key}, http.StatusAccepted)["id"].(string)
	}
	hold := func(base, action string, revision int) {
		source.post(t, base+"/v1/privacy/deletions/"+deletions["held"]+action, map[string]any{"scope": guideScope, "expected_revision": revision, "reason": "review", "policy_ref": "owner_hold"}, http.StatusOK)
	}
	source.serve(t, func(base string) {
		for _, name := range []string{"held", "failed"} {
			_, sources[name] = source.remember(t, base, "The "+name+" note names a colour.")
			ask(base, name, name)
		}
		hold(base, "/hold", 1)
	})
	source.change(t, "jobs", deletions["failed"], func(r *memory.Record) { // as after the worker's last attempt
		r.PrivacyDeletion.State, r.Status = "failed", memory.JobStatusFailed
	})
	copied := source.copied(t)
	source.serve(t, func(base string) {
		hold(base, "/hold/release", 2)
		ask(base, "failed", "failed-again")
	})
	answer, messages := o.replayWithRest(t)
	if !strings.Contains(answer, `"sources": 1`) || !strings.Contains(answer, `"not_done": 1`) {
		t.Error("answer", answer)
	}
	if !strings.Contains(messages, deletions["held"]+" in default/default// is still on legal hold here") {
		t.Error("messages", messages)
	}
	if state := copied.deletionState(t, deletions["held"]); state != "held" {
		t.Error("the hold was released:", state)
	}
	copied.finish(t, copied.value(t, "SELECT id FROM arkism.memory_records WHERE collection='jobs' AND doc->'privacy_deletion'->'target_ids'->>0=$1 AND doc->'privacy_deletion'->>'idempotency_key' LIKE 'restore-%'", sources["failed"]))
}

// change edits a record of this stopped server in place, as its worker would.
func (s guideServer) change(t *testing.T, collection, id string, edit func(*memory.Record)) {
	t.Helper()
	store, err := memory.NewPostgres(context.Background(), s.url(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	record, err := store.Get(context.Background(), collection, memory.Scope{WorkspaceID: "default", ProjectID: "default"}, id)
	if err != nil {
		t.Fatal(err)
	}
	edit(&record)
	record.Revision++
	if err = store.Replace(context.Background(), collection, record, record.Revision-1); err != nil {
		t.Fatal(err)
	}
}

// A memory outlives the source it came from, and an ordinary read refuses it from then on. What was deleted
// after the backup is deleted again all the same, the expired source too.
func TestReplayDeletesAMemoryWhoseSourceHasExpired(t *testing.T) {
	o := newGuideOwner(t)
	source := o.newServer(t, "source")
	var memoryID, candidateID string
	var sources [2]string
	source.serve(t, func(base string) {
		memoryID, sources[0] = source.remember(t, base, guideDoomedMemory)
		candidate, from := source.propose(t, base, "A suggestion with a source of its own.")
		candidateID, sources[1] = candidate["id"].(string), from
	})
	copied := source.copied(t)
	source.serve(t, func(base string) {
		source.delete(t, base+"/v1/memories/"+memoryID)
		source.delete(t, base+"/v1/memory_candidates/"+candidateID)
		source.post(t, base+"/v1/privacy/deletions", map[string]any{"scope": guideScope, "target_type": "source_event", "target_ids": sources[1:],
			"reason": "owner_request", "idempotency_key": "expired"}, http.StatusAccepted)
	})
	for _, id := range sources {
		copied.change(t, "sources", id, func(r *memory.Record) { r.ExpiresAt = &r.CreatedAt })
	}
	o.replay(t)
	for _, id := range []string{memoryID, candidateID} {
		if left := copied.value(t, "SELECT count(*)::text FROM arkism.memory_records WHERE collection IN ('memories','memory_candidates') AND id=$1", id); left != "0" {
			t.Error("a deleted record is still there:", id)
		}
	}
	copied.finish(t, copied.value(t, "SELECT id FROM arkism.memory_records WHERE collection='jobs' AND doc->'privacy_deletion'->'target_ids'->>0=$1", sources[1]))
}

// A space that was renamed after the backup has its old name in the backup. The replay says so and leaves the
// new name alone, which must be free for the rename; once that is repeated as the guide says, it deletes.
func TestReplayAsksForTheRenameOfASpace(t *testing.T) {
	o := newGuideOwner(t)
	source := o.newServer(t, "source")
	var doomed string
	source.serve(t, func(base string) { doomed, _ = source.remember(t, base, guideDoomedMemory) })
	copied := source.copied(t)
	source.rename(t)
	source.serve(t, func(base string) {
		address := base + "/v1/memories/" + doomed
		var record struct{ Revision int64 }
		if err := json.Unmarshal(source.request(t, http.MethodGet, address+"?workspace_id=default&project_id=home", "", nil, http.StatusOK), &record); err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(map[string]any{"scope": map[string]any{"workspace_id": "default", "project_id": "home"}, "expected_revision": record.Revision})
		if err != nil {
			t.Fatal(err)
		}
		source.request(t, http.MethodDelete, address, "application/json", body, http.StatusAccepted)
	})
	answer, messages := o.replayWithRest(t)
	if !strings.Contains(answer, `"not_done": 1`) || !strings.Contains(messages, "no space default/home that this token opens") || strings.Contains(messages, "\n") {
		t.Error("answer", answer, "messages", messages)
	}
	copied.rename(t)
	o.replay(t)
	if left := copied.value(t, "SELECT count(*)::text FROM arkism.memory_records WHERE collection='memories' AND id=$1", doomed); left != "0" {
		t.Error("the memory deleted after the rename is still there")
	}
}

// rename runs the guide's command for a space on this stopped server.
func (s guideServer) rename(t *testing.T) {
	t.Helper()
	raw, err := os.ReadFile(restoreGuide)
	if err != nil {
		t.Fatal(err)
	}
	command := regexp.MustCompile("memoryd --space-rename execute --from [^`]*").FindString(string(raw))
	for placeholder, name := range map[string]string{"WORKSPACE/OLD_NAME": "default/default", "WORKSPACE/NEW_NAME": "default/home"} {
		if !strings.Contains(command, placeholder) {
			t.Fatalf("the guide's command for a rename has no %s: %q", placeholder, command)
		}
		command = strings.Replace(command, placeholder, name, 1)
	}
	s.owner.runWith(t, map[string]string{"MEMORY_DATABASE_URL": s.url(t, "")}, "bash", "-euc", command)
}
