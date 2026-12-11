package analyzer

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func workflowSource(t *testing.T) (*appState, inspection, catalog) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
  CREATE TABLE customers (id INTEGER PRIMARY KEY);
  CREATE TABLE profiles (id INTEGER PRIMARY KEY, customer_id INTEGER UNIQUE REFERENCES customers(id));
  CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER REFERENCES customers(id),
   placed_at TEXT, status TEXT, amount INTEGER, region TEXT);
  INSERT INTO customers VALUES (1),(2);
  INSERT INTO orders VALUES
   (1,1,'2024-01-01','completed',12,'east'),(2,1,'2024-01-31','completed',9,'west'),
   (3,1,'2024-01-15','pending',999,'east'),(4,2,'2024-02-01','completed',15,'east'),
   (5,2,NULL,'completed',7,'east'),(6,2,'2024-01-23','completed',11,'east'),
   (7,2,'2024-01-01','other',1,'south');
 `)
	if closeErr := db.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.db.Close() })
	source := inspection{Engine: "sqlite", Config: connection{Path: path}}
	c, err := inspect(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	c.SourceID = sourceIdentity(source)
	c, err = state.saveCatalog(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return state, source, c
}

func TestRelationshipAndDashboardDrill(t *testing.T) {
	state, source, c := workflowSource(t)
	neighbors, err := state.reportCatalog(t.Context(), c.SnapshotID, "customers", true)
	if err != nil {
		t.Fatal(err)
	}
	joins := map[string]reportJoin{}
	for _, join := range declaredJoins(neighbors, "customers") {
		joins[join.Table] = join
	}
	if joins["profiles"].Cardinality != "one-to-one" || joins["profiles"].Fanout || joins["orders"].Cardinality != "one-to-many" || !joins["orders"].Fanout {
		t.Fatalf("wrong immediate relationships: %+v", joins)
	}
	input := reportInput{
		inspection: source, Snapshot: c.SnapshotID,
		reportPlan: reportPlan{Table: "orders", Operation: "sum", Measure: "amount", Group: "placed_at", DateGroup: "month", Chart: "bar",
			Filters: []reportFilter{{Field: "status", Operator: "eq", Type: "text", Value: "completed"}}},
		SharedFilters: []reportFilter{{Field: "region", Operator: "eq", Type: "text", Value: "east"}},
	}
	if err := bindReport(t.Context(), state, &input); err != nil {
		t.Fatal(err)
	}
	report, err := buildReport(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		category any
		count    int
	}{{nil, 1}, {"2024-01-01", 2}, {"2024-02-01", 1}} {
		found := false
		for i, row := range report.Rows {
			if row[0] != want.category {
				continue
			}
			found = true
			detail, err := state.drillReport(t.Context(), drillRequest{reportInput: input, Category: report.Categories[i]})
			if err != nil || len(detail.Rows) != want.count || !strings.Contains(detail.SQL, "status") || !strings.Contains(detail.SQL, "region") {
				t.Fatalf("bucket %v: wanted %d records, got %+v, %v", want.category, want.count, detail, err)
			}
		}
		if !found {
			t.Fatalf("category %v missing in %+v", want.category, report.Rows)
		}
	}
}

func TestQualityAndApprovedMetric(t *testing.T) {
	state, source, c := workflowSource(t)
	for _, test := range []struct {
		check qualityCheck
		count int64
	}{
		{qualityCheck{Table: "orders", Rule: "missing", Fields: []string{"placed_at"}}, 1},
		{qualityCheck{Table: "orders", Rule: "duplicate", Fields: []string{"customer_id", "region"}}, 5},
		{qualityCheck{Table: "orders", Rule: "unexpected", Fields: []string{"status"}, Allowed: []string{"completed", "pending"}}, 1},
		{qualityCheck{Table: "orders", Rule: "stale", Fields: []string{"placed_at"}, Days: 1}, 6},
	} {
		saved, err := state.saveWorkspaceItem(t.Context(), workspaceRequest{Snapshot: c.SnapshotID, Item: workspaceItem{Kind: "quality", Label: test.check.Rule, Quality: &test.check}})
		if err != nil || saved.ID == "" {
			t.Fatalf("save %s: %v", test.check.Rule, err)
		}
		result, err := state.runQuality(t.Context(), source, c.SnapshotID, test.check)
		if err != nil || result.Failing != test.count || int64(len(result.Rows)) != test.count {
			t.Fatalf("%s: got %+v, %v", test.check.Rule, result, err)
		}
	}
	metric := workspaceItem{Kind: "metric", Label: "Completed order revenue",
		Plan: &reportPlan{Table: "orders", Operation: "sum", Measure: "amount", Unit: "USD",
			Filters: []reportFilter{{Field: "status", Operator: "eq", Type: "text", Value: "completed"}}}}
	if _, err := state.saveWorkspaceItem(t.Context(), workspaceRequest{Snapshot: c.SnapshotID, Item: metric}); err != nil {
		t.Fatal(err)
	}
	glossary := state.relevantGlossary(t.Context(), c.SnapshotID, "Completed order revenue by region")
	draft, err := draftReport(t.Context(), reportDraftInput{Schema: c, Description: "Completed order revenue by region", Glossary: glossary},
		func(_ context.Context, messages []message) (string, error) {
			if !strings.Contains(messages[1].Content, "Completed order revenue") {
				t.Fatal("metric missing from the AI prompt")
			}
			return "{\"plan\":{\"table\":\"orders\",\"group\":\"region\",\"operation\":\"count\",\"chart\":\"bar\"}}", nil
		})
	if err != nil || draft.Plan == nil || draft.Plan.Operation != "sum" || draft.Plan.Measure != "amount" || draft.Plan.Unit != "USD" || len(draft.Plan.Filters) != 1 {
		t.Fatalf("approved metric was not enforced: %+v %v", draft, err)
	}
}

func TestServerMonitorAndHealthEvents(t *testing.T) {
	state, source, c := workflowSource(t)
	request := monitorRequest{inspection: source, Snapshot: c.SnapshotID, Enabled: true}
	if err := state.setHealthMonitor(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { request.Enabled = false; _ = state.setHealthMonitor(context.Background(), request) })
	var history record
	var err error
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		history, err = state.loadHealthHistory(t.Context(), c.SnapshotID)
		if err == nil && history["last_success"] != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil || history == nil || history["monitoring"] != true || history["last_success"] == "" {
		t.Fatalf("server check was not recorded: %+v %v", history, err)
	}
	request.Enabled = false
	if err := state.setHealthMonitor(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if _, err := state.setHealthPolicy(t.Context(), c.SnapshotID, HealthPolicy{Failures: 2}); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"unavailable", "unavailable", "unavailable", "reachable", "reachable"} {
		if _, err := state.recordHealth(t.Context(), c.SourceID, healthSample{Status: status, CheckedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	events, err := state.healthEvents(t.Context(), c.SourceID)
	if err != nil || len(events) != 2 || !strings.Contains(events[0].Message, "recovered") {
		t.Fatalf("expected one alert and one recovery: %+v %v", events, err)
	}
}
