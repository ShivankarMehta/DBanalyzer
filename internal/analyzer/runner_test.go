package analyzer

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestRunnerSQLiteUpdateAndRollback(t *testing.T) {
	ctx := context.Background()
	create := func(label string, initial string) (runnerTarget, *sql.DB) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "items.db")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if _, err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL CHECK(name != 'blocked'))"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO items VALUES (1, ?)", initial); err != nil {
			t.Fatal(err)
		}
		return runnerTarget{inspection: inspection{Engine: "sqlite", Config: connection{Path: path}}, Label: label}, db
	}
	first, firstDB := create("First", "original first")
	second, secondDB := create("Second", "original second")
	input := runnerRequest{Targets: []runnerTarget{first, second}, Table: "items", Key: "id", KeyValue: "1", Column: "name", NewValue: "blocked"}
	run := func(action string) *runnerResponse {
		t.Helper()
		input.Action = action
		output, err := executeRunner(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		return output
	}
	check := func(db *sql.DB, expected string) {
		t.Helper()
		var value string
		if err := db.QueryRow("SELECT name FROM items WHERE id=1").Scan(&value); err != nil || value != expected {
			t.Fatalf("got %q (%v), want %q", value, err, expected)
		}
	}

	if got := run("compare").Outcomes[1].Status; got != "Schema matches" {
		t.Fatal(got)
	}
	samples := run("browse").Outcomes
	if len(samples[0].Rows) != 1 || len(samples[1].Rows) != 1 || samples[0].Rows[0][1] != "original first" {
		t.Fatalf("unexpected samples: %+v", samples)
	}
	review := run("preview")
	if review.ReviewToken == "" || review.Outcomes[0].Current != "original first" {
		t.Fatalf("unexpected preview: %+v", review)
	}
	input.Review, input.Confirm = review.ReviewToken, "APPLY"
	if got := run("apply").Outcomes[0].Status; got != "Update rejected; transaction rolled back" {
		t.Fatal(got)
	}
	check(firstDB, "original first")
	check(secondDB, "original second")

	input.NewValue = "new value's literal"
	input.Review = run("preview").ReviewToken
	if _, err := secondDB.Exec("UPDATE items SET name='changed after review'"); err != nil {
		t.Fatal(err)
	}
	if got := run("apply").Outcomes[0].Status; got != "Preview is stale; transaction rolled back" {
		t.Fatal(got)
	}
	check(firstDB, "original first")
	check(secondDB, "changed after review")

	input.Review = run("preview").ReviewToken
	for _, result := range run("apply").Outcomes {
		if result.Status != "Committed" {
			t.Fatal(result)
		}
	}
	check(firstDB, input.NewValue)
	check(secondDB, input.NewValue)
	if _, err := secondDB.Exec("ALTER TABLE items ADD COLUMN note TEXT"); err != nil {
		t.Fatal(err)
	}
	if got := run("compare").Outcomes[1].Status; got != "Schema differs" {
		t.Fatal(got)
	}
}
