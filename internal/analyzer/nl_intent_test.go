package analyzer

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNLIntentRejectsMissingRequirements(t *testing.T) {
	question := "Top 5: sum amount_cents, group by customer_id, join customers, status = 'settled' last quarter"
	intent, err := extractNLIntent(question, time.Date(2026, time.January, 15, 0, 0, 0, 0, time.UTC))
	if err != nil || intent.start != "2025-10-01" || intent.end != "2026-01-01" {
		t.Fatalf("previous quarter: %+v, %v", intent, err)
	}
	plan := reportPlan{Table: "orders", Operation: "sum", Measure: "amount_cents", Group: "customer_id", Order: "value", RowLimit: 5,
		Filters: []reportFilter{
			{Field: "status", Operator: "eq", Type: "text", Value: "settled"},
			{Field: "placed_at", Operator: "gte", Type: "date", Value: intent.start},
			{Field: "placed_at", Operator: "lt", Type: "date", Value: intent.end},
		}}
	join := &reportJoin{Table: "customers"}
	for _, check := range checkNLIntent(intent, question, plan, join) {
		if !check.Passed {
			t.Errorf("valid plan failed %q", check.Requirement)
		}
	}
	wrong := plan
	wrong.Operation, wrong.Measure, wrong.Group, wrong.Order, wrong.RowLimit, wrong.Filters = "count", "id", "status", "category", 0, nil
	checks := checkNLIntent(intent, question, wrong, nil)
	if len(checks) != 8 {
		t.Fatalf("expected eight checks, got %+v", checks)
	}
	for _, check := range checks {
		if check.Passed {
			t.Errorf("incorrect plan passed %q", check.Requirement)
		}
	}
}

func TestTopReportMatchesReferenceSQL(t *testing.T) {
	ctx := t.Context()
	source := inspection{Engine: "demo"}
	plan := reportPlan{Table: "orders", Group: "customer_id", Operation: "count", Order: "value", Chart: "bar", RowLimit: 5}
	result, err := buildReport(ctx, reportInput{inspection: source, reportPlan: plan})
	if err != nil {
		t.Fatal(err)
	}
	_, db, release, err := leaseSQLite(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	rows, err := db.QueryContext(ctx, `SELECT customer_id, COUNT(*) FROM orders GROUP BY customer_id ORDER BY COUNT(*) DESC, customer_id ASC LIMIT 5`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var want, got []string
	for rows.Next() {
		var customer, count int64
		if err := rows.Scan(&customer, &count); err != nil {
			t.Fatal(err)
		}
		want = append(want, fmt.Sprintf("%d:%d", customer, count))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, row := range result.Rows {
		got = append(got, fmt.Sprintf("%v:%v", row[0], row[1]))
	}
	if !reflect.DeepEqual(got, want) || result.Limited || !strings.HasSuffix(result.SQL, "LIMIT 5") {
		t.Fatalf("top-five report = %v, reference = %v, limited = %t, SQL = %s", got, want, result.Limited, result.SQL)
	}
}
