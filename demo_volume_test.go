package main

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
		{"demo-mongodb", "events", 10007},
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
