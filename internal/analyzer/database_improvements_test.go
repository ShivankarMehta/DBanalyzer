package analyzer

import (
	"context"
	"strings"
	"testing"
)

func TestDatabaseImprovementsUsesCompletedSnapshotAnalysis(t *testing.T) {
	ctx := context.Background()
	entry := job{Kind: "analysis", Status: "done", Snapshot: "snapshot-a", Progress: analysisEvent{Report: "The invoices table declares a customer_id foreign key."}}
	calls := 0
	ask := func(_ context.Context, messages []message) (string, error) {
		calls++
		if !strings.Contains(messages[1].Content, entry.Progress.Report) {
			t.Fatal("provider did not receive the saved analysis")
		}
		return `[{"title":"Review index coverage","priority":"low","evidence":"invoices.customer_id is a foreign key.","change":"Check whether the workload benefits from a supporting index.","verification":"Compare query plans in staging.","rollback":"Revert the migration if the new index degrades writes."},{"title":"Confirm relationship","priority":"medium","evidence":"The invoices table declares a customer foreign key.","change":"Confirm the join is appropriate for billing reports.","verification":"Review join cardinality with report owners.","rollback":"Retain the existing join if cardinality differs."}]`, nil
	}
	if _, err := suggestDatabaseImprovements(ctx, "other-snapshot", entry, ask); err == nil || calls != 0 {
		t.Fatal("mismatched snapshot should be rejected before contacting the provider")
	}
	items, err := suggestDatabaseImprovements(ctx, entry.Snapshot, entry, ask)
	if err != nil || len(items) != 2 || items[0].Priority != "medium" || calls != 1 {
		t.Fatalf("expected two prioritized suggestions, got %v, %v, %d calls", items, err, calls)
	}
}
