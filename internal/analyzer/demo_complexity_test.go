package analyzer

import (
	"testing"
)

func TestComplexStoreDemoKnownAnswers(t *testing.T) {
	_, db, err := openSQLite(t.Context(), inspection{Engine: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var customers, profiles, channels, promotions, reviews int
	if err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT COUNT(*) FROM customers),
		(SELECT COUNT(*) FROM customer_profiles),
		(SELECT COUNT(*) FROM order_channels),
		(SELECT COUNT(*) FROM order_promotions),
		(SELECT COUNT(*) FROM product_reviews)`).Scan(&customers, &profiles, &channels, &promotions, &reviews); err != nil {
		t.Fatal(err)
	}
	if customers != 253 || profiles != 253 || channels != 10004 {
		t.Fatalf("store dimensions customers=%d profiles=%d channels=%d", customers, profiles, channels)
	}
	if promotions == 0 || reviews == 0 {
		t.Fatalf("expected promotions and reviews, got %d and %d", promotions, reviews)
	}

	var topName string
	var topOrders, topRevenue int
	if err := db.QueryRowContext(t.Context(), `
		SELECT customer_name, order_count, revenue_cents
		FROM customer_order_counts
		ORDER BY order_count DESC, revenue_cents DESC, customer_id
		LIMIT 1`).Scan(&topName, &topOrders, &topRevenue); err != nil {
		t.Fatal(err)
	}
	if topName == "" || topOrders < 100 || topRevenue <= 0 {
		t.Fatalf("unexpected top customer %q orders=%d revenue=%d", topName, topOrders, topRevenue)
	}

	var regions int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM revenue_by_region`).Scan(&regions); err != nil || regions != 6 {
		t.Fatalf("expected 6 regions with revenue, got %d: %v", regions, err)
	}

	var holidayOrders int
	if err := db.QueryRowContext(t.Context(), `
		SELECT COUNT(*) FROM orders
		WHERE placed_at >= '2026-11-01' AND placed_at < '2027-01-01'`).Scan(&holidayOrders); err != nil {
		t.Fatal(err)
	}
	if holidayOrders < 1500 {
		t.Fatalf("expected a dense holiday season cluster, got %d orders", holidayOrders)
	}

	var violations int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&violations); err != nil || violations != 0 {
		t.Fatalf("foreign key violations: %d %v", violations, err)
	}
}

func TestComplexInventoryAndSubscriptionFixtures(t *testing.T) {
	for _, engine := range []string{"demo-mysql", "demo-postgresql"} {
		t.Run(engine, func(t *testing.T) {
			_, db, err := openSQLite(t.Context(), inspection{Engine: engine})
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var violations int
			if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&violations); err != nil || violations != 0 {
				t.Fatalf("foreign key violations: %d %v", violations, err)
			}
			switch engine {
			case "demo-mysql":
				var lots, stockouts int
				if err := db.QueryRowContext(t.Context(), `
					SELECT (SELECT COUNT(*) FROM inventory_lots),
					       (SELECT COUNT(*) FROM stockout_events)`).Scan(&lots, &stockouts); err != nil || lots == 0 || stockouts == 0 {
					t.Fatalf("lots=%d stockouts=%d err=%v", lots, stockouts, err)
				}
			case "demo-postgresql":
				var meters, churn, plans int
				if err := db.QueryRowContext(t.Context(), `
					SELECT (SELECT COUNT(*) FROM usage_meters),
					       (SELECT COUNT(*) FROM churn_signals),
					       (SELECT COUNT(*) FROM plans)`).Scan(&meters, &churn, &plans); err != nil {
					t.Fatal(err)
				}
				if meters == 0 || churn == 0 || plans < 4 {
					t.Fatalf("meters=%d churn=%d plans=%d", meters, churn, plans)
				}
			}
		})
	}
}

func TestComplexEventDemoFields(t *testing.T) {
	_, db, err := openSQLite(t.Context(), inspection{Engine: "demo-mongodb"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var events, countries, purchases int
	if err := db.QueryRowContext(t.Context(), `
		SELECT COUNT(*),
		       COUNT(DISTINCT "geo.country"),
		       SUM(CASE WHEN event_type='purchase' THEN 1 ELSE 0 END)
		FROM events`).Scan(&events, &countries, &purchases); err != nil {
		t.Fatal(err)
	}
	if events != 10008 || countries < 5 || purchases == 0 {
		t.Fatalf("events=%d countries=%d purchases=%d", events, countries, purchases)
	}
	var sessions int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM event_sessions`).Scan(&sessions); err != nil || sessions != 2500 {
		t.Fatalf("sessions=%d err=%v", sessions, err)
	}
}
