package analyzer

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"database-analyzer/internal/domain"

	"net/url"
)

func TestBoundedReadSQLiteReturnsRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orders.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE orders (id INTEGER, status TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO orders VALUES (1, 'open'), (2, 'closed')"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	sample := readBounded(context.Background(), inspection{Engine: "sqlite", Config: connection{Path: path}}, "orders", 1)
	if !sample.Executed || sample.Status != "read" || len(sample.Rows) != 1 || sample.Language != "SQL" {
		t.Fatalf("%+v", sample)
	}
}

func TestExplainOnSQLiteShowsTheCurrentPlanTwice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orders.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE orders (id INTEGER, status TEXT)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	before, after, note := measureHintPlan(context.Background(), inspection{Engine: "sqlite", Config: connection{Path: path}},
		"SELECT id FROM orders", "SET enable_seqscan = off;")
	if before == "" || before != after || !strings.Contains(note, "not applied") {
		t.Fatalf("before=%q after=%q note=%q", before, after, note)
	}
}

func TestSchemaChangeNamesTheSavedReport(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	sales := newObject("sales", "table")
	sales.Fields = []record{{"name": "amount", "type": "integer"}}
	before, err := state.saveCatalog(t.Context(), catalog{Engine: "sqlite", Database: "fixture", SourceID: "sales-source", Objects: []object{sales}})
	if err != nil {
		t.Fatal(err)
	}
	plan := reportPlan{Table: "sales", Operation: "count", Group: "amount", Chart: "bar"}
	if _, err := state.saveWorkspaceItem(t.Context(), workspaceRequest{Snapshot: before.SnapshotID,
		Item: workspaceItem{Kind: "report", Label: "Sales by amount", Plan: &plan}}); err != nil {
		t.Fatal(err)
	}
	if err := state.rememberQuestion(t.Context(), "workspace", before.SourceID, "How many sales", []string{"sales"}); err != nil {
		t.Fatal(err)
	}
	sales.Fields = []record{{"name": "amount", "type": "numeric"}}
	after, err := state.saveCatalog(t.Context(), catalog{Engine: "sqlite", Database: "fixture", SourceID: "sales-source", Objects: []object{sales}})
	if err != nil {
		t.Fatal(err)
	}
	diff, err := state.compareSchemas(t.Context(), url.Values{"from": {before.SnapshotID}, "to": {after.SnapshotID}})
	if err != nil {
		t.Fatal(err)
	}
	impacts, _ := diff["impacts"].([]domain.WorkImpact)
	foundReport, foundQuestion := false, false
	for _, impact := range impacts {
		if impact.Kind == "report" && impact.Label == "Sales by amount" {
			foundReport = true
		}
		if impact.Kind == "question" && impact.Label == "How many sales" {
			foundQuestion = true
		}
	}
	if !foundReport || !foundQuestion {
		t.Fatalf("%+v", diff)
	}
}
