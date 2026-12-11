package analyzer

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"sort"
	"testing"
)

// Set ANALYZER_ACCURACY_MODEL to an installed Ollama model to run this evaluation.
func TestLiveReportAccuracy(t *testing.T) {
	model := os.Getenv("ANALYZER_ACCURACY_MODEL")
	if model == "" {
		t.Skip("set ANALYZER_ACCURACY_MODEL to evaluate a live local model")
	}
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	source := inspection{Engine: "demo"}
	catalog, err := inspect(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err = state.saveCatalog(t.Context(), catalog)
	if err != nil {
		t.Fatal(err)
	}
	config := aiConfig{Provider: "ollama", Model: model}
	ask := func(ctx context.Context, prompt []message) (string, error) {
		return generateWith(ctx, config, "", prompt)
	}
	canonical := func(rows [][]any) []string {
		values := make([]string, 0, len(rows))
		for _, row := range rows {
			value, _ := json.Marshal(row)
			values = append(values, string(value))
		}
		sort.Strings(values)
		return values
	}
	for _, example := range []struct {
		name, question, sql, chart string
	}{
		{"status counts", "How many payment records are there in each payment status? Use a bar chart.",
			"SELECT status, COUNT(*) FROM order_payments GROUP BY status", "bar"},
		{"filtered amounts", "Using order_payments, sum amount_cents by payment method for settled payments only. Show a table.",
			"SELECT method, SUM(amount_cents) FROM order_payments WHERE status = 'settled' GROUP BY method", "table"},
		{"monthly trend", "Count orders by calendar month using orders.placed_at. Show a line chart.",
			"SELECT strftime('%Y-%m-01', placed_at), COUNT(*) FROM orders GROUP BY 1", "line"},
		{"detail rows", "List the order ID and total in cents from order_totals for order IDs 1 through 4. Use the columns order_id and total_cents.",
			"SELECT order_id, total_cents FROM order_totals WHERE order_id BETWEEN 1 AND 4", "table"},
		{"declared join", "Count orders with order ID at most 4 by customer name. Join the orders table to customers through orders.customer_id. Show a bar chart.",
			"SELECT customers.name, COUNT(*) FROM orders JOIN customers ON orders.customer_id = customers.id WHERE orders.id <= 4 GROUP BY customers.name", "bar"},
	} {
		t.Run(example.name, func(t *testing.T) {
			ctx := t.Context()
			retrieved, _, err := state.retrieveCatalog(ctx, catalog.SnapshotID, example.question, "")
			if err != nil {
				t.Fatal(err)
			}
			draft, err := draftReport(withOutputBudget(ctx, draftOutputTokens), reportDraftInput{Schema: retrieved, Description: example.question}, ask)
			if err != nil || draft.Plan == nil {
				t.Fatalf("no executable draft: %v %s", err, draft.Clarification)
			}
			input := reportInput{inspection: source, reportPlan: *draft.Plan, Snapshot: catalog.SnapshotID}
			if err := bindReport(ctx, state, &input); err != nil {
				t.Fatal(err)
			}
			report, err := buildReport(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			var expected runnerResult
			workbenchSQL(ctx, source, "query", example.sql, &expected)
			if len(expected.Headers) != 2 || len(expected.Rows) == 0 {
				t.Fatalf("baseline query failed: %s", expected.Status)
			}
			var draftSQL runnerResult
			workbenchSQL(ctx, source, "query", draft.SQL, &draftSQL, draft.Parameters...)
			for name, actual := range map[string][][]any{"report": report.Rows, "runner": draftSQL.Rows} {
				want, got := canonical(expected.Rows), canonical(actual)
				if !slices.Equal(got, want) {
					t.Errorf("%s disagrees with baseline: got %d rows, want %d; plan=%+v", name, len(got), len(want), *draft.Plan)
				}
			}
			if report.Chart != example.chart || report.ChartRows != min(len(expected.Rows), chartLimits[example.chart]) {
				t.Errorf("chart %s has %d points, expected %s with %d points", report.Chart, report.ChartRows,
					example.chart, min(len(expected.Rows), chartLimits[example.chart]))
			}
			t.Logf("baseline: %v", canonical(expected.Rows))
		})
	}
}
