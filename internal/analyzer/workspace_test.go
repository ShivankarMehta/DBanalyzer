package analyzer

import (
	"bytes"
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestWorkspaceReportFeatures(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	source := inspection{Engine: "demo"}
	c, err := inspect(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	c.SourceID = sourceIdentity(source)
	c, err = state.saveCatalog(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	linked, err := state.reportCatalog(t.Context(), c.SnapshotID, "orders", true)
	if err != nil {
		t.Fatal(err)
	}
	joins := declaredJoins(linked, "orders")
	var customer reportJoin
	for _, join := range joins {
		if join.Table == "customers" {
			customer = join
		}
	}
	if customer.ID == "" || customer.Fanout {
		t.Fatalf("customers join missing: %+v", joins)
	}
	plan := reportPlan{Table: "orders", Operation: "count", Chart: "bar", Group: "placed_at", DateGroup: "week",
		Filters: []reportFilter{{Field: "customer_id", Operator: "gte", Type: "number", Value: "2"},
			{Field: "id", Operator: "lte", Type: "number", Value: "4"}}}
	input := reportInput{inspection: source, reportPlan: plan, Snapshot: c.SnapshotID}
	if err := bindReport(t.Context(), state, &input); err != nil {
		t.Fatal(err)
	}
	report, err := buildReport(t.Context(), input)
	if err != nil || len(report.Rows) != 1 || report.Rows[0][0] != "2025-12-29" || report.Rows[0][1] != float64(2) ||
		!strings.Contains(report.SQL, " >= ?") || len(report.Parameters) != 2 {
		t.Fatalf("unexpected date report: %+v %v", report, err)
	}
	if estimate, err := explainReportPlan(t.Context(), input); err != nil || estimate["plan"] == "" {
		t.Fatalf("estimate missing: %v %v", estimate, err)
	}
	joined := reportPlan{Table: "orders", Operation: "count", Group: "join:name", Chart: "bar", Join: customer.ID}
	input.reportPlan = joined
	if err := bindReport(t.Context(), state, &input); err != nil {
		t.Fatal(err)
	}
	byCustomer, err := buildReport(t.Context(), input)
	if err != nil || len(byCustomer.Rows) != 253 || !strings.Contains(byCustomer.SQL, "LEFT JOIN") {
		t.Fatalf("unexpected joined report: %+v %v", byCustomer, err)
	}
	reverse := declaredJoins(linked, "customers")
	for _, join := range reverse {
		if join.Table == "orders" && join.Fanout {
			_, err := validateReportCatalog(linked, reportPlan{Table: "customers", Operation: "count", Group: "name", Chart: "table", Join: join.ID})
			if err == nil {
				t.Fatal("fanout validation did not request confirmation")
			}
		}
	}
	saved, err := state.saveWorkspaceItem(t.Context(), workspaceRequest{Snapshot: c.SnapshotID,
		Item: workspaceItem{Kind: "report", Label: "Order trends", Plan: &plan}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.saveWorkspaceItem(t.Context(), workspaceRequest{Snapshot: c.SnapshotID,
		Item: workspaceItem{Kind: "dashboard", Label: "Sales dashboard", Reports: []string{saved.ID}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := state.saveWorkspaceItem(t.Context(), workspaceRequest{Snapshot: c.SnapshotID, Delete: true, Item: saved}); err == nil {
		t.Fatal("removal orphaned a dashboard's report")
	}
	if _, err := state.saveWorkspaceItem(t.Context(), workspaceRequest{Snapshot: c.SnapshotID,
		Item: workspaceItem{Kind: "term", Label: "Net sales", Definition: "Use the approved sales amount after discounts."}}); err != nil {
		t.Fatal(err)
	}
	if terms := state.relevantGlossary(t.Context(), c.SnapshotID, "Show net sales by region"); len(terms) != 1 {
		t.Fatalf("glossary term not found: %v", terms)
	}
	data, err := dashboardWorkbook([]reportData{report, byCustomer})
	if err != nil {
		t.Fatal(err)
	}
	file, err := excelize.OpenReader(bytes.NewReader(data.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if len(file.GetSheetList()) != 2 {
		t.Fatal("workbook did not contain both dashboard reports")
	}
}

func TestWorkspaceSchemaVersionsAndHealthAlerts(t *testing.T) {
	dir := t.TempDir()
	state, err := openAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.db.Close() }()
	fixture := newObject("sales", "table")
	fixture.Fields = append(fixture.Fields, record{"name": "amount", "type": "integer"})
	before, err := state.saveCatalog(t.Context(), catalog{Engine: "sqlite", Database: "fixture", SourceID: "test-health", Objects: []object{fixture}})
	if err != nil {
		t.Fatal(err)
	}
	fixture.Fields = []record{{"name": "amount", "type": "numeric"}, {"name": "created", "type": "date"}}
	fixture.Indexes = []record{{"name": "sales_created"}}
	after, err := state.saveCatalog(t.Context(), catalog{Engine: "sqlite", Database: "fixture", SourceID: "test-health", Objects: []object{fixture}})
	if err != nil {
		t.Fatal(err)
	}
	versions, err := state.schemaVersions(t.Context(), after.SnapshotID)
	if err != nil || len(versions) != 2 {
		t.Fatalf("unexpected versions: %+v %v", versions, err)
	}
	diff, err := state.compareSchemas(t.Context(), url.Values{"from": {before.SnapshotID}, "to": {after.SnapshotID}})
	if err != nil || diff["total"] != 3 {
		t.Fatalf("unexpected schema diff: %+v %v", diff, err)
	}
	if _, err := state.setHealthPolicy(t.Context(), after.SnapshotID, HealthPolicy{LatencyMS: 30, Failures: 2}); err != nil {
		t.Fatal(err)
	}
	for _, sample := range []healthSample{{Engine: "sqlite", Status: "reachable", LatencyMS: 35}, {Engine: "sqlite", Status: "unavailable"}, {Engine: "sqlite", Status: "unavailable"}} {
		sample.CheckedAt = time.Now()
		if _, err := state.recordHealth(t.Context(), after.SourceID, sample); err != nil {
			t.Fatal(err)
		}
	}
	if err := state.db.Close(); err != nil {
		t.Fatal(err)
	}
	state, err = openAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	history, err := state.loadHealthHistory(t.Context(), after.SnapshotID)
	if err != nil {
		t.Fatal(err)
	}
	samples := history["samples"].([]healthSample)
	if len(samples) != 3 || len(samples[0].Alerts) != 1 || len(samples[2].Alerts) != 1 {
		t.Fatalf("health policy or readings were lost: %+v", samples)
	}
}

func TestDraftUsesApprovedGlossaryAndDateFilters(t *testing.T) {
	c, err := inspect(t.Context(), inspection{Engine: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := draftReport(t.Context(), reportDraftInput{Schema: c, Description: "Approved orders in January", Glossary: []workspaceItem{{Label: "Approved orders", Definition: "Use the orders table."}}},
		func(_ context.Context, messages []message) (string, error) {
			if !strings.Contains(messages[1].Content, "Approved business definitions") {
				t.Fatal("glossary missing from model input")
			}
			return `{"plan":{"table":"orders","operation":"count","group":"placed_at","chart":"line","date_group":"month","filters":[{"field":"placed_at","operator":"gte","type":"date","value":"2026-01-01"}]}}`, nil
		})
	if err != nil || draft.Plan == nil || len(draft.Parameters) != 1 {
		t.Fatalf("unexpected draft: %+v %v", draft, err)
	}
}
