package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

type sqlFixture struct {
	id, question, purpose, reference, counterexample string
	expected                                         [][]any
}

var storeSQLFixtures = []sqlFixture{
	{"payment-grain", "Sum settled_cents and group by customer_id from order_payment_summary.", "Two line items must not duplicate a settled order amount. Pending payments must not contribute.",
		"SELECT customer_id, SUM(settled_cents) FROM order_payment_summary GROUP BY customer_id ORDER BY customer_id",
		"SELECT p.customer_id, SUM(p.settled_cents) FROM order_payment_summary p JOIN order_items i USING(order_id) GROUP BY p.customer_id ORDER BY p.customer_id",
		[][]any{{1, 10000}, {2, 6000}, {3, 0}}},
	{"customer-grain", "List customer_id and order_count from customer_order_counts.", "Keep the customer with zero orders and count orders once per customer.",
		"SELECT customer_id, order_count FROM customer_order_counts ORDER BY customer_id",
		"SELECT customer_id, COUNT(*) FROM orders GROUP BY customer_id ORDER BY customer_id",
		[][]any{{1, 3}, {2, 1}, {3, 1}, {4, 0}}},
	{"date-boundary", "Count orders, group by customer_id, from 2026-01-01 through 2026-03-31.", "Include January 1 and March 31. Exclude December 31 and April 1.",
		"SELECT customer_id, COUNT(*) FROM orders WHERE placed_at >= '2026-01-01' AND placed_at < '2026-04-01' GROUP BY customer_id ORDER BY customer_id",
		"SELECT customer_id, COUNT(*) FROM orders WHERE placed_at >= '2026-01-01' AND placed_at <= '2026-04-01' GROUP BY customer_id ORDER BY customer_id",
		[][]any{{1, 2}, {3, 1}}},
	{"ranking-ties", "Top 2: count orders, group by customer_id.", "Rank by count descending and use ascending customer ID to break a tie.",
		"SELECT customer_id, COUNT(*) FROM orders GROUP BY customer_id ORDER BY COUNT(*) DESC, customer_id LIMIT 2",
		"SELECT customer_id, COUNT(*) FROM orders GROUP BY customer_id ORDER BY COUNT(*) DESC, customer_id DESC LIMIT 2",
		[][]any{{1, 3}, {2, 1}}},
	{"null-average", "Average amount_cents, group by status from order_payments.", "Missing amounts are excluded from the average. A zero amount is included.",
		"SELECT status, AVG(amount_cents) FROM order_payments GROUP BY status ORDER BY status",
		"SELECT status, AVG(COALESCE(amount_cents,0)) FROM order_payments GROUP BY status ORDER BY status",
		[][]any{{"pending", 5000}, {"settled", 16000.0 / 3}}},
}

// Synthetic rows deliberately include edge cases beyond the demo's stricter payment constraints.
const storeSQLFixtureSeed = `
CREATE TABLE customers(id INTEGER PRIMARY KEY, name TEXT);
CREATE TABLE orders(id INTEGER PRIMARY KEY, customer_id INTEGER REFERENCES customers(id), placed_at TEXT);
CREATE TABLE products(id INTEGER PRIMARY KEY, price_cents INTEGER);
CREATE TABLE order_items(order_id INTEGER REFERENCES orders(id), product_id INTEGER REFERENCES products(id), quantity INTEGER, PRIMARY KEY(order_id,product_id));
CREATE TABLE order_payments(id INTEGER PRIMARY KEY, order_id INTEGER REFERENCES orders(id), status TEXT, amount_cents INTEGER, paid_at TEXT);
CREATE TABLE order_returns(id INTEGER PRIMARY KEY, order_id INTEGER, product_id INTEGER, quantity INTEGER, requested_on TEXT, status TEXT,
 FOREIGN KEY(order_id,product_id) REFERENCES order_items(order_id,product_id));
INSERT INTO customers VALUES (1,'Aster'),(2,'Birch'),(3,'Cedar'),(4,'Dogwood');
INSERT INTO orders VALUES (1,1,'2026-01-01'),(2,1,'2026-03-31'),(3,2,'2026-04-01'),(4,3,'2026-03-31'),(5,1,'2025-12-31');
INSERT INTO products VALUES (1,6000),(2,4000);
INSERT INTO order_items VALUES (1,1,1),(1,2,1),(2,1,1),(3,1,1),(4,2,2),(5,2,1);
INSERT INTO order_payments VALUES (1,1,'settled',10000,'2026-03-10'),(2,2,'settled',0,'2026-04-01'),(3,3,'settled',6000,'2026-04-02'),(4,4,'pending',5000,NULL),(5,4,'pending',NULL,NULL);
INSERT INTO order_returns VALUES (1,1,2,1,'2026-03-31','refunded'),(2,2,1,1,'2026-03-30','received'),(3,4,2,1,'2026-04-01','refunded');
CREATE VIEW order_totals AS
SELECT i.order_id, SUM(i.quantity * p.price_cents) AS total_cents FROM order_items i JOIN products p ON p.id=i.product_id GROUP BY i.order_id;
CREATE VIEW order_payment_summary AS
SELECT o.id AS order_id, o.customer_id, t.total_cents, COALESCE(SUM(CASE WHEN p.status='settled' THEN p.amount_cents END),0) AS settled_cents, o.placed_at
FROM orders o JOIN order_totals t ON t.order_id=o.id LEFT JOIN order_payments p ON p.order_id=o.id GROUP BY o.id,o.customer_id,t.total_cents,o.placed_at;
CREATE VIEW customer_order_counts AS
SELECT c.id AS customer_id, c.name AS customer_name, COUNT(o.id) AS order_count FROM customers c LEFT JOIN orders o ON o.customer_id=c.id GROUP BY c.id,c.name;
`

type sqlFixtureResult struct {
	ID            string  `json:"id"`
	Question      string  `json:"question"`
	Purpose       string  `json:"purpose"`
	Expected      [][]any `json:"expected"`
	Actual        [][]any `json:"actual"`
	SQL           string  `json:"sql,omitempty"`
	Parameters    []any   `json:"parameters,omitempty"`
	Status        string  `json:"status"`
	ElapsedMS     int64   `json:"elapsed_ms"`
	Clarification string  `json:"clarification,omitempty"`
}

func openSQLFixtures(ctx context.Context) (*sql.DB, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, storeSQLFixtureSeed+"\nPRAGMA query_only=ON;"); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func (f sqlFixture) evaluate(ctx context.Context, db *sql.DB, query string, args []any, started time.Time) sqlFixtureResult {
	r := sqlFixtureResult{ID: f.id, Question: f.question, Purpose: f.purpose, Expected: f.expected, SQL: query, Parameters: args, Status: "error"}
	actual, err := querySQLRows(ctx, db, query, args...)
	r.ElapsedMS = time.Since(started).Milliseconds()
	if err != nil {
		return r
	}
	r.Actual, r.Status = actual, "failed"
	encode := func(rows [][]any) []string {
		encoded := make([]string, 0, len(rows))
		for _, row := range rows {
			data, _ := json.Marshal(row)
			encoded = append(encoded, string(data))
		}
		if f.id != "ranking-ties" {
			slices.Sort(encoded)
		}
		return encoded
	}
	if slices.Equal(encode(f.expected), encode(actual)) {
		r.Status = "passed"
	}
	return r
}

func sqlFixtureCatalog(ctx context.Context, db *sql.DB) (catalog, error) {
	c := catalog{Engine: "sqlite"}
	objects, err := querySQLRows(ctx, db, "SELECT name, type FROM sqlite_schema WHERE type IN ('table','view') ORDER BY name")
	if err != nil {
		return c, err
	}
	for _, entry := range objects {
		name, kind := fmt.Sprint(entry[0]), fmt.Sprint(entry[1])
		columns, err := querySQLRows(ctx, db, "SELECT name, type FROM pragma_table_info(?) ORDER BY cid", name)
		if err != nil {
			return c, err
		}
		obj := newObject(name, kind)
		for _, col := range columns {
			obj.Fields = append(obj.Fields, record{"name": col[0], "type": col[1]})
		}
		keys, err := querySQLRows(ctx, db, `SELECT "table", "from", "to", id FROM pragma_foreign_key_list(?)`, name)
		if err != nil {
			return c, err
		}
		for _, key := range keys {
			obj.References = append(obj.References, record{"target_table": key[0], "column_name": key[1], "target_column": key[2], "constraint_id": key[3]})
		}
		c.Objects = append(c.Objects, obj)
	}
	return c, nil
}

func compareSQLFixtureModels(ctx context.Context, proposed string) (record, error) {
	proposed = strings.TrimSpace(proposed)
	config, key, err := selectedCredentialsFor(ctx)
	if err != nil {
		return nil, err
	}
	config = queryAIConfig(ctx, config)
	if !modelPattern.MatchString(proposed) || (config.Provider == "gemini" && !geminiModelPattern.MatchString(proposed)) {
		return nil, fmt.Errorf("enter a valid comparison model for the workspace provider")
	}
	if proposed == config.Model {
		return nil, fmt.Errorf("choose a model different from the current query model")
	}
	db, err := openSQLFixtures(ctx)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	c, err := sqlFixtureCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	results := make([]record, 0, 2)
	for _, model := range []string{config.Model, proposed} {
		config.Model = model
		cases := make([]sqlFixtureResult, 0, len(storeSQLFixtures))
		passed, clarifications, failures := 0, 0, 0
		var elapsed int64
		for _, f := range storeSQLFixtures {
			start := time.Now()
			intent, _ := extractNLIntent(f.question, start)
			result := sqlFixtureResult{ID: f.id, Question: f.question, Purpose: f.purpose, Expected: f.expected, Status: "error"}
			draft, err := draftReport(withOutputBudget(ctx, draftOutputTokens), reportDraftInput{
				Schema: c, Description: f.question, RowLimit: intent.rowLimit,
				PreviousRequest: fixtureDateHint(intent),
			}, func(ctx context.Context, messages []message) (string, error) {
				return generateWith(ctx, config, key, messages)
			})
			switch {
			case err != nil:
				failures++
			case draft.Plan == nil:
				result.Status, result.Clarification = "clarified", draft.Clarification
				clarifications++
			default:
				join, err := validateReportCatalog(c, *draft.Plan)
				if err == nil {
					result = f.evaluatePlan(ctx, db, *draft.Plan, join, start)
				}
				switch result.Status {
				case "passed":
					passed++
				case "error":
					failures++
				}
			}
			result.ElapsedMS = time.Since(start).Milliseconds()
			elapsed += result.ElapsedMS
			cases = append(cases, result)
		}
		results = append(results, record{"model": model, "passed": passed, "clarifications": clarifications, "errors": failures,
			"total": len(cases), "elapsed_ms": elapsed, "cases": cases})
	}
	return record{"models": results}, nil
}

func fixtureDateHint(intent nlIntent) string {
	if intent.start == "" {
		return ""
	}
	return "Use a date filter greater than or equal to " + intent.start + " and strictly before " + intent.end + " on the same date field."
}

func findStoreSQLFixture(question string) *sqlFixture {
	normalized := func(text string) string {
		return strings.ToLower(strings.TrimRight(strings.Join(strings.Fields(text), " "), ".?!"))
	}
	for _, fixture := range storeSQLFixtures {
		if normalized(question) == normalized(fixture.question) {
			return &fixture
		}
	}
	return nil
}

func (f sqlFixture) evaluatePlan(ctx context.Context, db *sql.DB, plan reportPlan, join *reportJoin, started time.Time) sqlFixtureResult {
	query := reportStatementForLimit(reportInput{inspection: inspection{Engine: "sqlite"}, reportPlan: plan, join: join}, maxReportRows)
	return f.evaluate(ctx, db, query.Query, query.Args, started)
}

func differentFixtureDefinitions(first, second reportPlan) bool {
	if first.Table != second.Table || first.Operation != second.Operation || first.Measure != second.Measure ||
		first.Group != second.Group || first.Join != second.Join || first.DateGroup != second.DateGroup ||
		!slices.Equal(first.Columns, second.Columns) {
		return true
	}
	filterSet := func(filters []reportFilter) map[reportFilter]bool {
		set := make(map[reportFilter]bool, len(filters))
		for _, f := range filters {
			if f.Type == "" {
				f.Type = "text"
			}
			set[f] = true
		}
		return set
	}
	return !reflect.DeepEqual(filterSet(first.Filters), filterSet(second.Filters))
}

func compareFixtureAlternative(ctx context.Context, db *sql.DB, fixture sqlFixture, intent nlIntent,
	input reportDraftInput, allowed []string, first reportPlan) (sqlFixtureResult, bool) {
	start := time.Now()
	input.PreviousRequest = mergeDraftContext(input.PreviousRequest,
		"Produce one independent alternative plan for the same question. Preserve all explicit conditions.")
	alternate, err := draftConfigured(ctx, input)
	if err != nil || alternate.Plan == nil || enforceAllowedTables(alternate.Plan, allowed, input.Schema.Objects) != nil {
		return sqlFixtureResult{ID: fixture.id, Question: fixture.question, Purpose: fixture.purpose, Expected: fixture.expected,
			Status: "unavailable", ElapsedMS: time.Since(start).Milliseconds()}, false
	}
	join, err := validateReportCatalog(input.Schema, *alternate.Plan)
	checks := checkNLIntent(intent, input.Description, *alternate.Plan, join)
	if err != nil || slices.ContainsFunc(checks, func(check nlIntentCheck) bool { return !check.Passed }) {
		return sqlFixtureResult{ID: fixture.id, Question: fixture.question, Purpose: fixture.purpose, Expected: fixture.expected,
			Status: "intent_mismatch", ElapsedMS: time.Since(start).Milliseconds()}, false
	}
	result := fixture.evaluatePlan(ctx, db, *alternate.Plan, join, start)
	return result, result.Status == "passed" && differentFixtureDefinitions(first, *alternate.Plan)
}

func runSQLFixtureReferences(ctx context.Context) (record, error) {
	db, err := openSQLFixtures(ctx)
	if err != nil {
		return nil, fmt.Errorf("could not initialize SQL fixtures: %w", err)
	}
	defer db.Close()
	cases := make([]record, 0, len(storeSQLFixtures))
	for _, f := range storeSQLFixtures {
		cases = append(cases, record{
			"reference":      f.evaluate(ctx, db, f.reference, nil, time.Now()),
			"counterexample": f.evaluate(ctx, db, f.counterexample, nil, time.Now()),
		})
	}
	conversations, err := runConversationFixtures(ctx, db)
	if err != nil {
		return nil, err
	}
	enterprise, err := runEnterpriseFixtures(ctx, db)
	if err != nil {
		return nil, err
	}
	return record{"cases": cases, "fixture_sql": storeSQLFixtureSeed, "conversations": conversations, "enterprise": enterprise,
		"native": runNativeQueryFixtures(ctx)}, nil
}
