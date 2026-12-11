package analyzer

import (
	"testing"
)

func TestPlanAndPrepClean(t *testing.T) {
	c := catalog{Engine: "demo", SnapshotID: "snap-dba", Objects: []object{
		{Name: "customers", Kind: "table", Fields: []record{
			{"name": "id", "type": "integer"},
			{"name": "email", "type": "text"},
			{"name": "phone", "type": "text"},
			{"name": "status", "type": "text"},
		}},
		{Name: "orders", Kind: "table", Fields: []record{
			{"name": "id", "type": "integer"},
			{"name": "total", "type": "numeric"},
			{"name": "created_at", "type": "timestamp"},
		}},
	}}
	plan, planner := planDataDBA("full", "customer email quality", c, []string{"customers"})
	if planner.Role != "planner" || len(plan) < 5 {
		t.Fatalf("plan incomplete: %+v agents=%+v", plan, planner)
	}
	prep, agents := proposePrepClean(c, "customer email quality", 12, true)
	if len(prep) == 0 {
		t.Fatal("expected prep/clean proposals")
	}
	foundEmail := false
	for _, p := range prep {
		if p.Column == "email" && p.QuestionAware {
			foundEmail = true
			break
		}
	}
	if !foundEmail {
		t.Fatalf("expected question-aware email proposal: %+v", prep)
	}
	if len(agents) < 2 {
		t.Fatalf("expected prep+clean workers: %+v", agents)
	}
}

func TestDataDBAAgentsRunAndApprove(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)

	planOnly, err := state.runDataDBAAgents(ctx, dataDBARequest{
		Action: "plan", Snapshot: catalog.SnapshotID, Mode: "full",
		Question: "orders status and email quality",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(planOnly.Plan) == 0 || len(planOnly.Agents) == 0 {
		t.Fatalf("plan = %+v", planOnly)
	}

	prep, err := state.runDataDBAAgents(ctx, dataDBARequest{
		Action: "prep", Snapshot: catalog.SnapshotID,
		Question: "customer email",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(prep.Prep) == 0 {
		t.Fatalf("prep = %+v", prep)
	}

	full, err := state.runDataDBAAgents(ctx, dataDBARequest{
		Action: "run", Snapshot: catalog.SnapshotID, Mode: "full",
		Question: "orders",
	})
	if err != nil {
		t.Fatal(err)
	}
	if full.RunID == "" || len(full.Agents) < 3 || full.Report == "" {
		t.Fatalf("full run incomplete: summary=%s run=%s agents=%d report_len=%d prep=%d ops=%v",
			full.Summary, full.RunID, len(full.Agents), len(full.Report), len(full.Prep), full.Ops != nil)
	}

	approved, err := state.runDataDBAAgents(ctx, dataDBARequest{
		Action: "approve", Snapshot: catalog.SnapshotID, Kind: "prep", Title: "normalize_email customers.email",
		Payload: record{"action": "normalize_email", "table": "customers", "column": "email"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(approved.Decisions) == 0 || approved.Decisions[0].Decision != "approve" {
		t.Fatalf("approve = %+v", approved)
	}

	hist, err := state.runDataDBAAgents(ctx, dataDBARequest{Action: "history"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist.History) == 0 {
		t.Fatalf("history empty: %+v", hist)
	}
}
