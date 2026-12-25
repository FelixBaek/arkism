package main

import (
	"context"
	"net/http"
	"os"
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
	source.failDeletion(t, deletions["failed"])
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

// failDeletion leaves a deletion as the worker leaves it after its last attempt.
func (s guideServer) failDeletion(t *testing.T, id string) {
	t.Helper()
	store, err := memory.NewPostgres(context.Background(), s.url(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	job, err := store.Get(context.Background(), "jobs", memory.Scope{WorkspaceID: "default", ProjectID: "default"}, id)
	if err != nil {
		t.Fatal(err)
	}
	job.PrivacyDeletion.State, job.Status = "failed", memory.JobStatusFailed
	job.Revision++
	if err = store.Replace(context.Background(), "jobs", job, job.Revision-1); err != nil {
		t.Fatal(err)
	}
}
