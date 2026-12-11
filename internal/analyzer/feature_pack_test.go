package analyzer

import (
	"context"
	"strings"
	"testing"
)

func testDemoCatalog(t *testing.T, state *appState) (context.Context, catalog) {
	t.Helper()
	ctx := context.WithValue(context.Background(), workspaceScopeKey{}, workspaceScope{id: "ws", state: state, user: "tester"})
	c, err := inspect(ctx, inspection{Engine: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	c.SourceID = sourceIdentity(inspection{Engine: "demo"})
	c.WorkspaceID = "ws"
	c, err = state.saveCatalog(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, c
}

func TestParseScheduleCron(t *testing.T) {
	for _, expr := range []string{"hourly", "daily", "weekly", "every morning"} {
		if _, err := parseScheduleCron(expr); err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
	}
	if _, err := parseScheduleCron("cron-invalid"); err == nil {
		t.Fatal("expected invalid cron")
	}
}

func TestQualityGateJUnit(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)
	result, err := state.runQualityGate(ctx, qualityGateRequest{
		inspection: inspection{Engine: "demo"},
		Snapshot:   catalog.SnapshotID,
		Checks:     []qualityCheck{{Table: "orders", Rule: "missing", Fields: []string{"customer_id"}}},
		Thresholds: qualityGateThresholds{MaxFailing: 100000},
		Format:     "both",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.JUnit == "" || !strings.Contains(result.JUnit, "testsuite") {
		t.Fatalf("missing junit: %+v", result)
	}
}

func TestSourceCompareSchemaDiff(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, left := testDemoCatalog(t, state)
	rightCatalog, err := inspect(ctx, inspection{Engine: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	rightCatalog.SourceID = sourceIdentity(inspection{Engine: "demo"}) + "-b"
	rightCatalog.WorkspaceID = "ws"
	right, err := state.saveCatalog(ctx, rightCatalog)
	if err != nil {
		t.Fatal(err)
	}
	result, err := state.compareSources(ctx, sourceCompareRequest{LeftSnapshot: left.SnapshotID, RightSnapshot: right.SnapshotID})
	if err != nil {
		t.Fatal(err)
	}
	if result.LeftSource == "" || result.RightSource == "" {
		t.Fatalf("missing sources: %+v", result)
	}
}

func TestContextExportMasksSensitive(t *testing.T) {
	if !looksSensitiveColumn("user_password") || looksSensitiveColumn("order_id") {
		t.Fatal("sensitive column detection failed")
	}
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)
	_, err = state.saveWorkspaceItem(ctx, workspaceRequest{Snapshot: catalog.SnapshotID, Item: workspaceItem{
		Kind: "term", Label: "Revenue", Definition: "Total settled order value", Approval: "approved", Owner: "finance",
	}})
	if err != nil {
		t.Fatal(err)
	}
	pack, err := state.exportAIContext(ctx, contextExportRequest{Snapshot: catalog.SnapshotID, Format: "both"})
	if err != nil || pack.Markdown == "" || len(pack.Glossary) == 0 {
		t.Fatalf("pack = %+v, err = %v", pack, err)
	}
	if len(pack.PolicyBadges) == 0 {
		t.Fatalf("expected policy badges on export pack: %+v", pack)
	}
}

func TestCosineSimilarity(t *testing.T) {
	a := []float32{1, 0, 0}
	b := []float32{1, 0, 0}
	if cosineSimilarity(a, b) < 0.99 {
		t.Fatal("identical vectors should match")
	}
}

func TestTransferNormalizeEngine(t *testing.T) {
	if transferNormalizeEngine("PostgreSQL") != "postgresql" || transferNormalizeEngine("mariadb") != "mysql" {
		t.Fatal("engine normalize failed")
	}
}

func TestScheduleSaveAndList(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)
	item, err := state.saveWorkspaceItem(ctx, workspaceRequest{Snapshot: catalog.SnapshotID, Item: workspaceItem{
		Kind: "report", Label: "Orders by customer",
		Plan: &reportPlan{Table: "orders", Group: "customer_id", Operation: "count", Chart: "bar"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := state.scheduleAction(ctx, scheduleRequest{
		Action: "save", Snapshot: catalog.SnapshotID, ItemID: item.ID, Kind: "report", Cron: "daily", Label: "Morning orders",
	})
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := saved.(reportSchedule)
	if !ok || entry.ID == "" {
		t.Fatalf("saved = %#v", saved)
	}
	list, err := state.scheduleAction(ctx, scheduleRequest{Action: "list"})
	if err != nil {
		t.Fatal(err)
	}
	items, ok := list.([]reportSchedule)
	if !ok || len(items) != 1 {
		t.Fatalf("list = %#v", list)
	}
}
