package analyzer

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkbenchRunsAndExplainsReadOnlySQL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workbench.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err = db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY, label TEXT); INSERT INTO items VALUES(1,'first')"); err != nil {
		t.Fatal(err)
	}
	input := runnerRequest{Targets: []runnerTarget{{inspection: inspection{Engine: "sqlite", Config: connection{Path: path}}, Label: "SQLite"}}}
	run := func(action, statement string) runnerResult {
		t.Helper()
		input.Action, input.SQL = action, statement
		response, err := executeRunner(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		return response.Outcomes[0]
	}
	result := run("query", "WITH sample AS (SELECT label FROM items) SELECT label FROM sample;")
	if len(result.Rows) != 1 || result.Rows[0][0] != "first" {
		t.Fatalf("unexpected query result: %+v", result)
	}
	result = run("explain", "SELECT label FROM items WHERE id=1")
	if len(result.Rows) == 0 || !strings.Contains(result.Status, "rows") {
		t.Fatalf("missing plan: %+v", result)
	}
	input.Parameters = []any{"first"}
	result = run("query", "SELECT label FROM items WHERE label = ?")
	if len(result.Rows) != 1 || result.Rows[0][0] != "first" {
		t.Fatalf("bound query did not find the row: %+v", result)
	}
	result = run("explain", "SELECT label FROM items WHERE label = ?")
	if len(result.Rows) == 0 {
		t.Fatalf("bound query returned no plan: %+v", result)
	}
	input.Parameters = []any{"first' OR '1'='1"}
	result = run("query", "SELECT label FROM items WHERE label = ?")
	if len(result.Headers) != 1 || len(result.Rows) != 0 {
		t.Fatalf("parameter did not stay a literal value: %+v", result)
	}
	input.Parameters = nil
	result = run("query", "WITH sample AS (SELECT 1) DELETE FROM items RETURNING label")
	if len(result.Rows) != 0 || !strings.HasPrefix(result.Status, "Query rejected") {
		t.Fatalf("write was not rejected: %+v", result)
	}
	result = run("query", "SELECT label FROM items")
	if len(result.Rows) != 1 || result.Rows[0][0] != "first" {
		t.Fatalf("row changed: %+v", result)
	}
	input.Table = "items"
	result = run("structure", "")
	if len(result.Rows) != 2 {
		t.Fatalf("missing columns: %+v", result)
	}
	result = run("health", "")
	if result.Status != "reachable" {
		t.Fatalf("health check failed: %+v", result)
	}
	for _, statement := range []string{"SELECT 1; DELETE FROM items", "SELECT 1 INTO OUTFILE 'output'", "SELECT 1 /* comment */", "INSERT INTO items VALUES(2,'second')"} {
		if _, err := workbenchStatement(statement); err == nil {
			t.Fatalf("accepted unsupported statement %q", statement)
		}
	}
}
