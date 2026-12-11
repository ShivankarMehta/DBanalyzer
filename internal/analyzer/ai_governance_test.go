package analyzer

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestAIAuditHonorsAccountAndWorkspace(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	scope := func(user, workspace string) context.Context {
		return context.WithValue(t.Context(), workspaceScopeKey{}, workspaceScope{state: state, user: user, id: workspace})
	}
	owner := scope("alice", "shared")
	logAIEvent(owner, "query.drafted", auditQueryDetail(reportCommand{SQL: "SELECT id FROM orders WHERE email = ?", Parameters: []any{"hidden@example.test"}}), "success")
	events, err := state.listAIAudit(owner)
	if err != nil || len(events) != 1 || strings.Contains(events[0]["detail"].(string), "hidden@example.test") {
		t.Fatalf("unexpected audit contents: %v, %v", events, err)
	}
	for _, other := range []context.Context{scope("bob", "shared"), scope("alice", "different")} {
		if events, err := state.listAIAudit(other); err != nil || len(events) != 0 {
			t.Fatalf("audit crossed identity scope: %v, %v", events, err)
		}
	}
}

func TestGovernedReportsApplyRowAndColumnPolicy(t *testing.T) {
	state, source, catalog := workflowSource(t)
	policy, err := json.Marshal([]governedReader{{Source: catalog.SourceID, Table: "orders",
		Columns: []string{"id", "region"}, RowField: "region", RowValue: "east"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANALYZER_DATA_POLICIES", string(policy))
	input := reportInput{inspection: source, Snapshot: catalog.SnapshotID,
		reportPlan: reportPlan{Table: "orders", Operation: "count", Group: "region", Chart: "table"}}
	if err := bindReport(t.Context(), state, &input); err != nil {
		t.Fatal(err)
	}
	report, err := buildReport(t.Context(), input)
	if err != nil || len(report.Rows) != 1 || report.Rows[0][0] != "east" || !strings.Contains(report.SQL, " = ?") {
		t.Fatalf("unexpected governed result: %+v, %v", report, err)
	}
	input.reportPlan = reportPlan{Table: "orders", Operation: "detail", Chart: "table", Columns: []string{"customer_id"}}
	input.SharedFilters = nil
	if err := bindReport(t.Context(), state, &input); err == nil {
		t.Fatal("restricted column admitted")
	}
	if permittedGovernedRoute("/database-runner") || permittedGovernedRoute("/table-page") {
		t.Fatal("unrestricted read route remains available")
	}
}

func TestModelEvidenceMaskingAndInferenceOrigin(t *testing.T) {
	raw := reportData{Headers: []string{"first_name", "notes", "count"}, Rows: [][]any{
		{"Alex", "Contact alex@example.test or 555-321-0000", float64(5)},
	}}
	safe := maskReportEvidence(raw)
	if safe.Rows[0][0] != "[redacted]" || safe.Rows[0][1] != "Contact [redacted] or [redacted]" ||
		safe.Rows[0][2] != float64(5) || raw.Rows[0][0] != "Alex" {
		t.Fatalf("unexpected masked evidence: %v", safe.Rows)
	}
	t.Setenv("ANALYZER_OLLAMA_URL", "https://inference.example.test")
	t.Setenv("ANALYZER_OLLAMA_TOKEN", "test-token")
	request, err := providerRequest(t.Context(), aiConfig{Provider: "ollama", Model: "local-test"}, "", nil)
	if err != nil || request.URL.String() != "https://inference.example.test/api/chat" || request.Header.Get("Authorization") != "Bearer test-token" {
		t.Fatalf("unexpected inference request: %v", err)
	}
	t.Setenv("ANALYZER_OLLAMA_URL", "http://inference.example.test")
	if _, err := inferenceEndpoint(); err == nil {
		t.Fatal("insecure managed endpoint was accepted")
	}
}
