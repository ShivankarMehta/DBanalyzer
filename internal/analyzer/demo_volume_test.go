package analyzer

import "testing"

func TestBuiltInDemoVolume(t *testing.T) {
	fixtures := []struct {
		engine, table string
		records       int
	}{
		{"demo", "orders", 10004},
		{"demo", "order_items", 13338},
		{"demo-mysql", "inventory_movements", 10006},
		{"demo-postgresql", "invoices", 10006},
		{"demo-mongodb", "events", 10008},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.engine+"/"+fixture.table, func(t *testing.T) {
			_, db, err := openSQLite(t.Context(), inspection{Engine: fixture.engine})
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var count int
			if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+quoteReportIdentifier("sqlite", fixture.table)).Scan(&count); err != nil || count != fixture.records {
				t.Fatalf("expected %d synthetic records, got %d: %v", fixture.records, count, err)
			}
			var violations int
			if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil || violations != 0 {
				t.Fatalf("foreign key violations: %d, error: %v", violations, err)
			}
		})
	}
}

func TestBuiltInDemoRelationships(t *testing.T) {
	fixtures := []struct {
		engine, table, related string
		pairs                  int
	}{
		{"demo", "order_returns", "order_items", 2},
		{"demo", "product_categories", "categories", 1},
		{"demo-mysql", "bin_stock", "warehouse_bins", 2},
		{"demo-mysql", "purchase_order_lines", "supplier_items", 2},
		{"demo-postgresql", "subscription_events", "plans", 1},
		{"demo-postgresql", "invoice_payments", "invoices", 1},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.table, func(t *testing.T) {
			catalog, err := inspect(t.Context(), inspection{Engine: fixture.engine})
			if err != nil {
				t.Fatal(err)
			}
			for _, join := range declaredJoins(catalog, fixture.table) {
				if join.Table == fixture.related && len(join.Pairs) == fixture.pairs {
					return
				}
			}
			t.Fatalf("expected %d matching join fields between %s and %s", fixture.pairs, fixture.table, fixture.related)
		})
	}
}

func TestStoreDemoContainsKnownContactQualityIssues(t *testing.T) {
	_, db, err := openSQLite(t.Context(), inspection{Engine: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var duplicates, missing int
	err = db.QueryRowContext(t.Context(), `SELECT
		(SELECT COUNT(*) FROM customer_contacts WHERE email='shared@example.test'),
		(SELECT COUNT(*) FROM customer_contacts WHERE email IS NULL)`).Scan(&duplicates, &missing)
	if err != nil || duplicates != 8 || missing != 14 {
		t.Fatalf("duplicate and missing demo emails = %d and %d, %v", duplicates, missing, err)
	}
}
