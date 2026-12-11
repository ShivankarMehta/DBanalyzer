package analyzer

import (
	"slices"
	"testing"
)

func TestStoreConversationFixtures(t *testing.T) {
	db, err := openSQLFixtures(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cases, err := runConversationFixtures(t.Context(), db)
	if err != nil || len(cases) != 8 {
		t.Fatalf("cases=%+v err=%v", cases, err)
	}
	for _, c := range cases {
		if c["passed"] != true {
			t.Errorf("conversation check failed: %+v", c)
		}
	}
}

func TestStoreRevenueChoiceAndGlossary(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, c := testDemoCatalog(t, state)
	c.SourceID = scopedSourceIdentity(ctx, inspection{Engine: "demo"})
	c, err = state.saveCatalog(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	input := nlAnalyticsRequest{inspection: inspection{Engine: "demo"}, Snapshot: c.SnapshotID, Action: "plan",
		Question: "How much revenue did we make in March 2026 for customer 1?"}
	first, err := state.runNLAnalytics(ctx, input)
	if err != nil || first.Conversation == nil || first.Conversation.Status != "clarify" || len(first.Conversation.Choices) != 2 || first.Plan != nil {
		t.Fatalf("expected grounded choices: %+v, %v", first, err)
	}
	input.Session, input.ConversationChoice, input.Action = first.SessionID, "settled", "ask"
	next, err := state.runNLAnalytics(ctx, input)
	if err != nil || next.Conversation == nil || next.Plan == nil || next.SessionID != first.SessionID || len(next.Turns) != 2 || next.Evidence == nil {
		t.Fatalf("unexpected follow-up: %+v, %v", next, err)
	}
	for _, want := range []reportFilter{
		{Field: "paid_at", Operator: "gte", Type: "date", Value: "2026-03-01"},
		{Field: "paid_at", Operator: "lt", Type: "date", Value: "2026-04-01"},
		{Field: "status", Operator: "eq", Type: "text", Value: "settled"},
		{Field: joinedFieldPrefix + "customer_id", Operator: "eq", Type: "number", Value: "1"},
	} {
		if !slices.Contains(next.Plan.Filters, want) {
			t.Errorf("missing filter %+v in %+v", want, next.Plan.Filters)
		}
	}
	full, err := state.loadCatalog(ctx, c.SnapshotID)
	if err != nil {
		t.Fatal(err)
	}
	metric := workspaceItem{Label: "Revenue", Definition: "Settled payments only.", Plan: &reportPlan{Table: "order_payments", Operation: "sum", Measure: "amount_cents"}}
	defaulted, err := storeConversation(full, nil, []workspaceItem{metric}, input.Question, "")
	if err != nil || defaulted.Choice != "settled" || defaulted.Definition != metric.Definition {
		t.Fatalf("saved metric selection: %+v, %v", defaulted, err)
	}
	override, err := storeConversation(full, nil, []workspaceItem{metric}, input.Question, "gross")
	if err != nil || override.Choice != "gross" {
		t.Fatalf("metric override: %+v, %v", override, err)
	}
	textOnly, err := storeConversation(full, nil, []workspaceItem{{Label: "Revenue", Definition: "Gross order value."}}, input.Question, "")
	if err != nil || textOnly.Choice != "gross" {
		t.Fatalf("explicit glossary term: %+v, %v", textOnly, err)
	}
	if _, err := storeConversation(full, []string{"order_payment_summary"}, nil, input.Question, "settled"); err == nil {
		t.Fatal("selected a disallowed source")
	}
	input.Question, input.ConversationChoice = "How many orders were placed in March 2026 for customer 999999?", ""
	empty, err := state.runNLAnalytics(ctx, input)
	if err != nil || empty.Conversation == nil || empty.Conversation.Status != "empty" || empty.Evidence == nil {
		t.Fatalf("expected confirmed empty result: %+v, %v", empty, err)
	}
}
