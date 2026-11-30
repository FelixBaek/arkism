package memory

import (
	"context"
	"testing"
	"time"
)

func TestWrittenReplySearchPostgres(t *testing.T) {
	p, scope := openPostgresListsTest(t)
	now := time.Now().UTC()
	for id, body := range map[string]string{
		"ko":        "한국어 사용을 선호한다",
		"ja":        "일본어 사용을 선호한다",
		"formal":    "존댓말 사용을 선호한다",
		"unrelated": "답변은 작성해 주세요",
	} {
		insertPGRecords(t, p, colMemories, Record{ID: id, Scope: scope, Kind: "semantic", Status: "active", Revision: 1, ApprovedBy: "reviewer", Text: body, CreatedAt: now, UpdatedAt: now})
	}
	for _, trial := range []struct{ q, id string }{
		{"답변은 한국어로 작성해 주세요", "ko"},
		{"응답을 일본어로 써 주세요", "ja"},
		{"대답을 존댓말로 작성해주십시오", "formal"},
	} {
		hits, err := p.pgLane(context.Background(), colMemories, scope, SearchCriteria{}, now, searchQueryTerms(trial.q), "fts", "", "", 5)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, h := range hits {
			ids = append(ids, h.ID)
		}
		t.Logf("expected %s; found %v", trial.id, ids)
		if len(ids) != 1 || ids[0] != trial.id {
			t.Errorf("wanted only %s", trial.id)
		}
	}
}
