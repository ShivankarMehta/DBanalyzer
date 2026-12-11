package analyzer

import (
	"context"
	"strings"
	"testing"
)

func TestDataChatUsesReadOnlyReportResults(t *testing.T) {
	state, source, catalog := workflowSource(t)
	input := dataChatInput{inspection: source, Snapshot: catalog.SnapshotID, Question: "How many orders are in each region?"}
	calls := 0
	ask := func(_ context.Context, messages []message) (string, error) {
		calls++
		if calls == 1 {
			return `{"plan":{"table":"orders","operation":"count","group":"region","chart":"table","order":"value"}}`, nil
		}
		if !strings.Contains(messages[1].Content, `["east",5]`) {
			t.Fatalf("model did not receive the expected database result: %s", messages[1].Content)
		}
		return "East has five orders.", nil
	}
	answer, err := state.analyzeDataQuestion(t.Context(), input, ask, ask)
	if err != nil || answer["answer"] != "East has five orders." || calls != 2 {
		t.Fatalf("unexpected data answer: %+v, %v, %d model calls", answer, err, calls)
	}
	evidence := answer["evidence"].(reportData)
	if len(evidence.Rows) != 3 || evidence.Limited || len(evidence.Categories) != len(evidence.Rows) ||
		answer["rows_examined"] != 3 || !strings.Contains(evidence.SQL, "SELECT") ||
		answer["evidence_plan"].(reportPlan).Table != "orders" {
		t.Fatalf("unexpected evidence: %+v", evidence)
	}
	input.inspection = inspection{Engine: "demo"}
	if _, err := state.analyzeDataQuestion(t.Context(), input, ask, ask); err == nil || calls != 2 {
		t.Fatal("a mismatched source must be rejected before calling the model")
	}
}

func TestDataChatRejectsUnsupportedModelOutput(t *testing.T) {
	state, source, catalog := workflowSource(t)
	input := dataChatInput{inspection: source, Snapshot: catalog.SnapshotID, Question: "Count orders by region."}
	calls := 0
	_, err := state.analyzeDataQuestion(t.Context(), input, func(context.Context, []message) (string, error) {
		calls++
		return `{"plan":{"table":"orders","operation":"count","group":"region","chart":"table","sql":"unsupported"}}`, nil
	}, func(context.Context, []message) (string, error) {
		t.Error("the explanation model was called after the planner failed")
		return "", nil
	})
	if err == nil || calls != 1 {
		t.Fatalf("unexpected unsupported output result: %v, %d calls", err, calls)
	}
}
