package crewrun

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type versionedStore struct {
	*fakeStore
	versions []CrewItem
	err      error
}

func (s *versionedStore) CrewVersions(context.Context, string) ([]CrewItem, error) {
	return s.versions, s.err
}

// A run goes on with the workflow it started with, whatever was saved while it waited for a person.
func TestEditedWorkflowFinishesItsWaitingRun(t *testing.T) {
	says := func(text string) *Graph {
		return &Graph{Nodes: []Node{node("start", "start"), node("ok", "approval"), node("say", "code", "lang", "sh", "code", "echo "+text), node("end", "end")},
			Edges: []Edge{edge("start", "ok"), edge("ok", "say", "approve"), edge("say", "end")}}
	}
	first, second := wf("a", says("one")), wf("a", says("two"))
	second.Revision = 2
	for name, c := range map[string]struct {
		live     []CrewItem
		versions []CrewItem
		err      error
		status   string
		summary  string
	}{
		"saved again":        {[]CrewItem{second}, []CrewItem{second, first}, nil, "succeeded", "one"},
		"not in the cache":   {nil, []CrewItem{first}, nil, "succeeded", "one"},
		"saved many times":   {[]CrewItem{second}, []CrewItem{second}, nil, "failed", "시작할 때의 워크플로우를 찾지 못해"},
		"put away":           {nil, nil, &APIError{404, "not_found"}, "failed", "시작할 때의 워크플로우를 찾지 못해"},
		"server not reached": {[]CrewItem{second}, nil, errors.New("connection refused"), "waiting", ""},
	} {
		t.Run(name, func(t *testing.T) {
			fs := newFakeStore(first)
			e := testEngine(t, fs)
			e.Store = &versionedStore{fakeStore: fs, versions: c.versions, err: c.err}
			r := runOnce(t, e, "a", nil)
			fs.decide(t, r.ID, "ok", true)
			fs.crew = c.live
			if err := e.LoadCrew(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := e.Drive(t.Context(), r.ID); (err != nil) != (c.status == "waiting") {
				t.Fatal(err)
			}
			if r, _ = fs.GetRun(t.Context(), r.ID); r.State.Status != c.status || !strings.HasPrefix(r.State.Summary, c.summary) {
				t.Fatal(r.State.Status, r.State.Summary)
			}
		})
	}
}
