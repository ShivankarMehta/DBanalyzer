package analyzer

import (
	"context"
	"strings"
	"testing"
)

func TestFinancialDraftSavesValidatedReports(t *testing.T) {
	source := inspection{Engine: "demo-postgresql"}
	c, err := inspect(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	c.SourceID = sourceIdentity(source)
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	c, err = state.saveCatalog(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	model := func(_ context.Context, messages []message) (string, error) {
		if !strings.Contains(messages[1].Content, "amount_cents") {
			t.Fatal("financial measure missing from schema")
		}
		return `{"title":"Invoice dashboard","widgets":[{"label":"Monthly invoice amount (cents)","plan":{"table":"invoices","operation":"sum","group":"billing_month","measure":"amount_cents","date_group":"month","chart":"line","filters":[{"field":"billing_month","operator":"lte","type":"text","value":"2026-03"}]}},{"label":"Invoices per month","plan":{"table":"invoices","operation":"count","group":"billing_month","chart":"bar"}}]}`, nil
	}
	draft, err := draftFinancialDashboard(t.Context(), c, "Track invoice amount in cents and count by billing month", nil, model)
	if err != nil || len(draft.Widgets) != 2 || !strings.HasPrefix(draft.Widgets[0].SQL, "SELECT ") {
		t.Fatalf("invalid draft: %+v %v", draft, err)
	}
	saved, err := state.saveFinancialDashboard(t.Context(), c.SnapshotID, draft)
	if err != nil || len(saved.Reports) != 2 {
		t.Fatalf("dashboard not saved: %+v %v", saved, err)
	}
	items, err := state.workspaceItems(t.Context(), c.SnapshotID)
	if err != nil || len(items) != 3 {
		t.Fatalf("dashboard bundle missing: %+v %v", items, err)
	}
	report, err := buildReport(t.Context(), reportInput{inspection: source, reportPlan: draft.Widgets[0].Plan})
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := financialSummary([]reportData{report}, false)
	if err != nil || len(evidence) != 1 || evidence[0].ReturnedTotal != "27400" ||
		len(evidence[0].FirstPeriod) != 2 || len(evidence[0].LastPeriod) != 2 ||
		evidence[0].FirstPeriod[0] != "2026-01-01" || evidence[0].LastPeriod[0] != "2026-03-01" {
		t.Fatalf("unexpected invoice evidence: %+v %v", evidence, err)
	}
	draft.Widgets[1].Plan.Group = "unavailable_column"
	if _, err := state.saveFinancialDashboard(t.Context(), c.SnapshotID, draft); err == nil {
		t.Fatal("dashboard persisted an invalid report")
	}
	items, err = state.workspaceItems(t.Context(), c.SnapshotID)
	if err != nil || len(items) != 3 {
		t.Fatal("invalid draft left partially saved reports")
	}
}

func TestFinancialExplanationUsesAllReturnedBucketsAndOmitsLabels(t *testing.T) {
	reports := []reportData{
		{Title: "Amounts", Operation: "sum", Headers: []string{"client", "amount"}, ChartRows: 1, Limited: true,
			Rows: [][]any{{"private name", 0.1}, {"another name", 0.2}, {"third name", 100}}},
		{Title: "Group averages", Operation: "avg", Headers: []string{"region", "value"}, Rows: [][]any{{"x", 20}, {"y", 40}}},
		{Title: "Ledger detail", Operation: "detail", Headers: []string{"customer"}, Rows: [][]any{{"raw record"}}},
	}
	answer, err := explainFinancialDashboard(t.Context(), reports, false, func(_ context.Context, messages []message) (string, error) {
		text := messages[1].Content
		for _, term := range []string{"100.3", "results_truncated", "Group averages", "Ledger detail"} {
			if !strings.Contains(text, term) {
				t.Fatalf("missing %q in evidence", term)
			}
		}
		if strings.Contains(text, "private name") || strings.Contains(text, "raw record") {
			t.Fatal("private labels or raw detail values reached the model")
		}
		return "Checked all three returned reports.", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	evidence := answer["evidence"].([]financialEvidence)
	if evidence[0].Rows != 3 || evidence[1].ReturnedTotal != "" || evidence[2].Rows != 1 {
		t.Fatalf("unexpected evidence: %+v", evidence)
	}
}
