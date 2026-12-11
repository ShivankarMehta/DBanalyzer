package analyzer

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQLiteHealthUsesReadOnlyPageStats(t *testing.T) {
	path := filepath.Join(t.TempDir(), "health.sqlite")
	if err := seedScaleSQLite(t.Context(), path, 100, 0); err != nil {
		t.Fatal(err)
	}
	sample, err := checkHealth(t.Context(), inspection{Engine: "sqlite", Config: connection{Path: path}})
	if err != nil || sample.Status != "reachable" || !sample.StatsAvailable ||
		sample.Stats["page_count"] == 0 || sample.Stats["page_size"] == 0 {
		t.Fatalf("unexpected health result: %+v %v", sample, err)
	}
	missing, err := checkHealth(t.Context(), inspection{Engine: "sqlite", Config: connection{Path: path + ".missing"}})
	if err != nil || missing.Status != "unavailable" || missing.StatsAvailable {
		t.Fatalf("unexpected missing database result: %+v %v", missing, err)
	}
}

func TestHealthExplanationReceivesOnlyAllowedMetrics(t *testing.T) {
	sample := healthSample{Engine: "postgresql", Status: "reachable", LatencyMS: 12, StatsAvailable: true,
		Stats: map[string]int64{"deadlocks": 2}}
	asked := 0
	mock := func(ctx context.Context, messages []message) (string, error) {
		asked++
		if outputBudget(ctx) != 900 || !strings.Contains(messages[1].Content, `"deadlocks":2`) {
			t.Fatal("explanation omitted the requested health evidence")
		}
		return "The snapshot shows two cumulative deadlocks.", nil
	}
	result, err := explainHealth(t.Context(), []healthSample{sample}, mock)
	if err != nil || result["answer"] == "" || asked != 1 {
		t.Fatalf("unexpected explanation: %+v %v", result, err)
	}
	sample.Stats["unrecognized"] = 1
	if _, err := explainHealth(t.Context(), []healthSample{sample}, mock); err == nil || asked != 1 {
		t.Fatal("an unrecognized metric reached the AI provider")
	}
}
