package skills

import (
	"slices"
	"testing"
)

func TestLocalToolMatchingUsesWords(t *testing.T) {
	audio := localTool{kind: "mcp", name: "AbletonMCP"}
	timeline := localTool{kind: "plugin", name: "clip-editor", desc: "Edit the recording with markers"}
	router := localTool{kind: "mcp", name: "skill-router"}
	github := localTool{kind: "mcp", name: "GitHubMCP"}
	others := []localTool{audio, timeline, router, github}
	for _, tc := range []struct {
		q    string
		want []localTool
	}{
		{"I want to build a new hosted team website with durable records. Which skill explains how to persist data and set up sign-in?", nil},
		{"Use Ableton to work on music", []localTool{audio}},
		{"AbletonMCP에서 확인", []localTool{audio}},
		{"add markers", []localTool{timeline}},
		{"open a PR on GitHub", []localTool{github}}, {"market news", nil}, {"check skill-router", []localTool{router}},
	} {
		if got := matchTools(tc.q, others, 3); !slices.Equal(tc.want, got) {
			t.Errorf("%q: got %+v", tc.q, got)
		}
	}
	if got := matchTools("recording with Ableton", []localTool{timeline, audio}, 1); !slices.Equal(got, []localTool{audio}) {
		t.Errorf("named tool displaced by description: %+v", got)
	}
}
