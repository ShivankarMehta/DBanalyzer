package analyzer

import (
	"testing"
)

func TestFingerprintAndKnobs(t *testing.T) {
	c := catalog{Engine: "postgresql", SnapshotID: "snap-1", Objects: []object{
		{Name: "orders", Kind: "table", Fields: []record{{"name": "customer_id"}, {"name": "status"}, {"name": "total"}},
			References: []record{{"table": "customers", "column": "customer_id"}}, Indexes: []record{}},
		{Name: "customers", Kind: "table", Fields: []record{{"name": "id"}, {"name": "email"}}, Indexes: []record{{"name": "pk", "columns": []string{"id"}}}},
	}}
	count := 5000
	c.Objects[0].SampleCount = &count
	fp := fingerprintWorkload(c, "SELECT status, COUNT(*) FROM orders GROUP BY status")
	if fp.Label == "" || len(fp.HotTables) == 0 {
		t.Fatalf("fingerprint = %+v", fp)
	}
	knobs := adviseKnobs("postgresql", fp)
	if len(knobs) == 0 {
		t.Fatal("expected postgres knob recommendations")
	}
	indexes := adviseIndexes(c, fp, 10)
	if len(indexes) == 0 {
		t.Fatal("expected index advice")
	}
	views := adviseViews(c, fp, 10)
	if len(views) == 0 {
		t.Fatal("expected view advice")
	}
	// Demo / preset IDs must resolve to dialect knobs (not bare sqlite defaults).
	demoPG := adviseKnobs("demo-postgresql", fp)
	foundShared := false
	for _, k := range demoPG {
		if k.Name == "shared_buffers" || k.Name == "work_mem" {
			foundShared = true
			break
		}
	}
	if !foundShared {
		t.Fatalf("demo-postgresql should emit Postgres-family knobs: %+v", demoPG)
	}
	redis := adviseKnobs("redis", fp)
	if len(redis) == 0 {
		t.Fatal("expected redis knobs")
	}
	pine := adviseKnobs("pinecone", fp)
	if len(pine) == 0 {
		t.Fatal("expected vector-store knobs")
	}
}

func TestCardinalityRewriteAndDiagnosis(t *testing.T) {
	c := catalog{Engine: "demo", SnapshotID: "snap-2", Objects: []object{
		{Name: "orders", Kind: "table", Fields: []record{{"name": "id"}, {"name": "status"}, {"name": "total"}},
			References: []record{{"table": "customers", "column": "customer_id"}}},
		{Name: "customers", Kind: "table", Fields: []record{{"name": "id"}}},
	}}
	cards := estimateCardinalities(c, "SELECT * FROM orders WHERE status = 'open'", 20)
	if len(cards) == 0 {
		t.Fatal("expected cardinality estimates")
	}
	fp := fingerprintWorkload(c, "SELECT * FROM orders WHERE status = 'open' OR status = 'closed'")
	rewrites := rewriteSQLAdvice(c, "SELECT * FROM orders WHERE status = 'open' OR status = 'closed'", fp)
	if len(rewrites) == 0 || (!containsRewriteTechnique(rewrites, "column-pruning") && !containsRewriteTechnique(rewrites, "or-to-union")) {
		t.Fatalf("expected rewrite suggestions: %+v", rewrites)
	}
	anomalies := detectAnomalies(c, fp, "")
	if len(anomalies) == 0 {
		t.Fatal("expected anomalies")
	}
	anomalies, agents := diagnoseAnomalies(anomalies, c, fp)
	if len(agents) < 3 {
		t.Fatalf("expected multi-agent panel: %+v", agents)
	}
	repairs := suggestRepairs(anomalies, fp, c)
	if len(repairs) == 0 {
		t.Fatal("expected repairs")
	}
	design := continuousPhysicalDesign(c, fp, 10)
	if len(design) == 0 {
		t.Fatal("expected physical design proposals")
	}
	plan := buildDryRunPlan(repairs[0].PlaybookID, "", repairs, c, fp)
	if plan.Applied || plan.PlaybookID == "" || len(plan.Steps) == 0 {
		t.Fatalf("dry-run plan = %+v", plan)
	}
}

func containsRewriteTechnique(items []rewriteSuggestion, want string) bool {
	for _, item := range items {
		if item.Technique == want {
			return true
		}
	}
	return false
}

func TestAutonomousOpsOverview(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)
	result, err := state.runAutonomousOps(ctx, autonomousOpsRequest{
		Action: "overview", Snapshot: catalog.SnapshotID,
		SQL: "SELECT status, COUNT(*) FROM orders GROUP BY status",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Workload == nil || len(result.Knobs) == 0 || len(result.Indexes) == 0 {
		t.Fatalf("overview incomplete: %+v", result)
	}
	if len(result.Anomalies) == 0 || len(result.Agents) == 0 || len(result.Design) == 0 {
		t.Fatalf("overview missing diagnosis/design: summary=%s anomalies=%d agents=%d design=%d",
			result.Summary, len(result.Anomalies), len(result.Agents), len(result.Design))
	}
	hist, err := state.runAutonomousOps(ctx, autonomousOpsRequest{Action: "history"})
	if err != nil {
		t.Fatal(err)
	}
	if hist.Action != "history" {
		t.Fatalf("history action = %s", hist.Action)
	}
}

func TestAutonomousOpsActions(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)
	for _, action := range []string{"tune", "advise-indexes", "advise-views", "cardinality", "rewrite", "detect", "diagnose", "repair", "physical-design", "fingerprint", "dry-run", "loop", "re-measure"} {
		result, err := state.runAutonomousOps(ctx, autonomousOpsRequest{Action: action, Snapshot: catalog.SnapshotID})
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if result.Action != action {
			t.Fatalf("%s action mismatch: %s", action, result.Action)
		}
	}
	approved, err := state.runAutonomousOps(ctx, autonomousOpsRequest{
		Action: "approve", Snapshot: catalog.SnapshotID, Kind: "Knob", Title: "shared_buffers rehearsal",
		Payload: record{"name": "shared_buffers", "suggested": "256MB"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(approved.Decisions) == 0 || approved.Decisions[0].Decision != "approve" {
		t.Fatalf("approve = %+v", approved)
	}
	ignored, err := state.runAutonomousOps(ctx, autonomousOpsRequest{
		Action: "ignore", Snapshot: catalog.SnapshotID, Kind: "Index", Title: "skip low priority",
	})
	if err != nil {
		t.Fatal(err)
	}
	if ignored.Action != "ignore" {
		t.Fatalf("ignore action = %s", ignored.Action)
	}
	remeasure, err := state.runAutonomousOps(ctx, autonomousOpsRequest{Action: "re-measure", Snapshot: catalog.SnapshotID})
	if err != nil {
		t.Fatal(err)
	}
	if remeasure.ReMeasure == nil || remeasure.ReMeasure.ApprovedCount < 1 {
		t.Fatalf("re-measure = %+v", remeasure.ReMeasure)
	}
}
