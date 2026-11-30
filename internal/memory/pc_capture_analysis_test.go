package memory

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCaptureAnalysisRuntimeAndMonotonicMerge(t *testing.T) {
	f := newFixture(t)
	f.svc.CaptureRuntimeID = strings.Repeat("a", 64)
	f.auth.actors[f.work] = actor("pc-capture", "service", true, allVerbs...)
	h := Handler(f.svc)
	now := time.Now().UTC().Truncate(time.Second)
	call := func(token, runtime string, in captureAnalysisReport) int {
		raw, _ := json.Marshal(in)
		r := httptest.NewRequest("POST", "/v1/capture/analysis", bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+token)
		if runtime != "" {
			r.Header.Set(captureRuntimeHeader, runtime)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	in := captureAnalysisReport{Scope: scopeA, Analysis: PCCaptureAnalysis{Agent: "codex", At: &now, Jobs: 2}}
	if got := call(f.work, "", in); got != 409 {
		t.Fatalf("missing runtime: %d", got)
	}
	if got := call(f.work, strings.Repeat("b", 64), in); got != 409 {
		t.Fatalf("wrong runtime: %d", got)
	}
	if got := call(f.human, f.svc.CaptureRuntimeID, in); got != 403 {
		t.Fatalf("human: %d", got)
	}
	if got := call(f.work, f.svc.CaptureRuntimeID, in); got != 200 {
		t.Fatalf("report: %d", got)
	}
	older := now.Add(-time.Hour)
	in.Analysis.At = &older
	in.Analysis.Jobs = 1
	if got := call(f.work, f.svc.CaptureRuntimeID, in); got != 200 {
		t.Fatal(got)
	}
	empty := []PCCaptureAnalysis{}
	row, err := f.svc.ReportAgentTools(testCtx, f.human, AgentToolsReport{Scope: scopeA, PCCaptureAnalysis: &empty})
	if err != nil || row.AgentTools.PCCaptureAnalysis == nil || len(*row.AgentTools.PCCaptureAnalysis) != 1 || (*row.AgentTools.PCCaptureAnalysis)[0].Jobs != 2 {
		t.Fatalf("snapshot erased newer report: %+v %v", row.AgentTools, err)
	}
	other := scopeA
	other.ProjectID = "other-project"
	in.Scope = other
	if got := call(f.work, f.svc.CaptureRuntimeID, in); got != 200 {
		t.Fatal(got)
	}
	row, err = f.svc.AgentTools(testCtx, f.human, scopeA)
	if err != nil || (*row.AgentTools.PCCaptureAnalysis)[0].Jobs != 2 {
		t.Fatal("scope crossed", err)
	}
}

func TestValidPCCaptureAnalysis(t *testing.T) {
	now := time.Now().UTC()
	rows := []PCCaptureAnalysis{{Agent: "codex", At: &now, Jobs: 2, Failure: "login"}, {Agent: "zcode", Unknown: true},
		{Agent: "hermes", At: &now, Jobs: 1, Waiting: 1, Failure: "candidate_daily_limit"}}
	if !validPCCaptureAnalysis(nil) || !validPCCaptureAnalysis(&rows) {
		t.Fatal("valid rows rejected")
	}
	for _, bad := range [][]PCCaptureAnalysis{
		{{Agent: "codex"}}, {{Agent: "codex", Unknown: true, At: &now}},
		{{Agent: "codex", At: &now}, {Agent: "codex", At: &now}},
		{{Agent: "hermes", At: &now, Jobs: -1}}, {{Agent: "hermes", At: &now, Failure: "secret"}},
		{{Agent: "hermes", At: &now, Failure: "candidate_daily_limit"}},
	} {
		if validPCCaptureAnalysis(&bad) {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestPCCaptureAnalysisReportPreservesOmissionAndExplicitEmpty(t *testing.T) {
	f := newFixture(t)
	now := time.Now().UTC()
	rows := []PCCaptureAnalysis{{Agent: "codex", At: &now, Jobs: 1, Done: 1}}
	in := AgentToolsReport{Scope: scopeA, PCCaptureAnalysis: &rows}
	if _, err := f.svc.ReportAgentTools(testCtx, f.human, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ReportAgentTools(testCtx, f.human, AgentToolsReport{Scope: scopeA}); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.AgentTools(testCtx, f.human, scopeA)
	if err != nil || got.AgentTools == nil || got.AgentTools.PCCaptureAnalysis == nil || len(*got.AgentTools.PCCaptureAnalysis) != 1 {
		t.Fatalf("ordinary report dropped PC status: %+v, %v", got.AgentTools, err)
	}
	empty := []PCCaptureAnalysis{}
	if _, err := f.svc.ReportAgentTools(testCtx, f.human, AgentToolsReport{Scope: scopeA, PCCaptureAnalysis: &empty}); err != nil {
		t.Fatal(err)
	}
	got, err = f.svc.AgentTools(testCtx, f.human, scopeA)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got.AgentTools)
	if err != nil || !strings.Contains(string(raw), `"pc_capture_analysis":[]`) {
		t.Fatalf("empty report lost on read: %s, %v", raw, err)
	}
}

func TestWindowsExtractorReport(t *testing.T) {
	var report AgentToolsReport
	raw := []byte(`{"extractor":{"pc":true,"transport":"native","model":"codex","cli":"codex","state":"configured"}}`)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&report); err != nil || !validExtractor(report.Extractor) {
		t.Fatal("Windows report rejected", err)
	}
	report.Extractor.PC = nil
	if validExtractor(report.Extractor) {
		t.Fatal("accepted PC-only status without PC reporter")
	}
	report.Extractor.State = "ready"
	report.Extractor.Transport = "unknown"
	if validExtractor(report.Extractor) {
		t.Fatal("accepted unknown transport")
	}
}
