package analyzer

import (
	"context"
	"database/sql"
	"sort"
	"strings"
)

var demos = map[string]demoSpec{
	"demo": {
		Label: "SQLite demo · Store orders", Description: "Over 10,000 orders across 250+ named accounts with regions, segments, channels, promotions, payments, shipments, returns, reviews, and intentional contact-quality issues.",
		Reports: []demoReport{
			demoReport{Label: "Units sold by product", Plan: reportPlan{Table: "order_items", Group: "product_id", Measure: "quantity", Operation: "sum", Chart: "bar", Order: "value"}},
			demoReport{Label: "Orders by customer", Plan: reportPlan{Table: "orders", Group: "customer_id", Operation: "count", Chart: "pie", Order: "value"}},
			demoReport{Label: "Top customers by revenue", Plan: reportPlan{Table: "customer_order_counts", Group: "customer_name", Measure: "revenue_cents", Operation: "sum", Chart: "bar", Order: "value"}},
			demoReport{Label: "Revenue by region", Plan: reportPlan{Table: "revenue_by_region", Group: "region_name", Measure: "revenue_cents", Operation: "sum", Chart: "column", Order: "value"}},
			demoReport{Label: "Monthly channel revenue", Plan: reportPlan{Table: "monthly_channel_revenue", Group: "billing_month", Measure: "revenue_cents", Operation: "sum", Chart: "area", Order: "category"}},
			demoReport{Label: "Order totals", Plan: reportPlan{Table: "order_totals", Operation: "detail", Chart: "table", Columns: []string{"order_id", "total_cents"}}},
			demoReport{Label: "Payments by status", Plan: reportPlan{Table: "order_payments", Group: "status", Measure: "amount_cents", Operation: "sum", Chart: "bar", Order: "value"}},
			demoReport{Label: "Returned units by reason", Plan: reportPlan{Table: "order_returns", Group: "reason", Measure: "quantity", Operation: "sum", Chart: "lollipop", Order: "value"}},
			demoReport{Label: "Category unit sales", Plan: reportPlan{Table: "category_unit_sales", Group: "category", Measure: "units", Operation: "sum", Chart: "bar", Order: "value"}},
		},
		Prompt: "Which enterprise customers in the West region drove the most revenue, and through which channels?",
	},
	"demo-mysql": {
		Label: "MySQL example · Inventory", Description: "Over 10,000 stock movements with suppliers, bins, lots, stockouts, purchase-order fill rates, and ABC velocity. Served by local SQLite.",
		Reports: []demoReport{
			demoReport{Label: "Units moved by warehouse", Plan: reportPlan{Table: "inventory_movements", Group: "warehouse_code", Measure: "quantity", Operation: "sum", Chart: "column", Order: "value"}},
			demoReport{Label: "Movements by direction", Plan: reportPlan{Table: "inventory_movements", Group: "direction", Operation: "count", Chart: "doughnut", Order: "value"}},
			demoReport{Label: "Stock movement log", Plan: reportPlan{Table: "inventory_movements", Operation: "detail", Chart: "table", Columns: []string{"sku", "warehouse_code", "direction", "quantity", "movement_date"}}},
			demoReport{Label: "Current stock by warehouse", Plan: reportPlan{Table: "warehouse_stock_summary", Group: "warehouse_code", Measure: "on_hand", Operation: "sum", Chart: "bar", Order: "value"}},
			demoReport{Label: "Purchase orders by status", Plan: reportPlan{Table: "purchase_orders", Group: "status", Operation: "count", Chart: "dot", Order: "value"}},
			demoReport{Label: "SKU outbound velocity", Plan: reportPlan{Table: "abc_sku_velocity", Group: "sku", Measure: "units_out", Operation: "sum", Chart: "bar", Order: "value"}},
			demoReport{Label: "Warehouse fill rate", Plan: reportPlan{Table: "warehouse_fill_rate", Group: "warehouse_code", Measure: "fill_rate_pct", Operation: "avg", Chart: "column", Order: "value"}},
		},
		Prompt: "Which SKUs and warehouses show the highest outbound velocity and the weakest PO fill rates?",
	},
	"demo-postgresql": {
		Label: "PostgreSQL example · Subscriptions", Description: "Over 10,000 invoices with named accounts, plan tiers including enterprise, usage meters, churn signals, billing addresses, and retention cohorts. Served by local SQLite.",
		Reports: []demoReport{
			demoReport{Label: "Monthly revenue", Plan: reportPlan{Table: "monthly_revenue", Group: "billing_month", Measure: "amount_cents", Operation: "sum", Chart: "step", Order: "category"}},
			demoReport{Label: "Invoices by month", Plan: reportPlan{Table: "invoices", Group: "billing_month", Operation: "count", Chart: "area", Order: "category"}},
			demoReport{Label: "Invoice register", Plan: reportPlan{Table: "invoices", Operation: "detail", Chart: "table", Columns: []string{"id", "subscription_id", "billing_month", "amount_cents"}}},
			demoReport{Label: "Subscription lifecycle events", Plan: reportPlan{Table: "subscription_events", Group: "event_type", Operation: "count", Chart: "bar", Order: "value"}},
			demoReport{Label: "Invoice payments by status", Plan: reportPlan{Table: "invoice_payments", Group: "status", Measure: "amount_cents", Operation: "sum", Chart: "column", Order: "value"}},
			demoReport{Label: "MRR by plan", Plan: reportPlan{Table: "mrr_by_plan", Group: "plan_code", Measure: "mrr_cents", Operation: "sum", Chart: "bar", Order: "value"}},
			demoReport{Label: "Cohort retention", Plan: reportPlan{Table: "cohort_retention", Group: "cohort_month", Measure: "renewed", Operation: "sum", Chart: "area", Order: "category"}},
		},
		Prompt: "How do plan upgrades, churn signals, and invoice payment failures relate across cohorts?",
	},
	"demo-mongodb": {
		Label: "MongoDB example · Product events", Description: "Over 10,000 product analytics events with device, geo, session, SKU, and revenue fields plus funnel and country rollups.",
		Reports: []demoReport{
			demoReport{Label: "Events by type", Plan: reportPlan{Table: "events", Group: "event_type", Operation: "count", Chart: "doughnut", Order: "value"}},
			demoReport{Label: "Average duration by device", Plan: reportPlan{Table: "events", Group: "device.os", Measure: "duration_ms", Operation: "avg", Chart: "bar", Order: "value"}},
			demoReport{Label: "Events by country", Plan: reportPlan{Table: "events", Group: "geo.country", Operation: "count", Chart: "column", Order: "value"}},
			demoReport{Label: "Funnel averages", Plan: reportPlan{Table: "event_funnel", Group: "event_type", Measure: "avg_duration_ms", Operation: "avg", Chart: "bar", Order: "value"}},
			demoReport{Label: "Sample event rows", Plan: reportPlan{Table: "events", Operation: "detail", Chart: "table", Columns: []string{"_id", "event_type", "duration_ms", "device.os", "geo.country", "product_sku"}}},
		},
		Prompt: "Which countries and devices dominate checkout and purchase events?",
	},
}

const inventoryDemoSQL = `
	CREATE TABLE warehouses (code TEXT PRIMARY KEY, name TEXT NOT NULL);
	CREATE TABLE stock_items (sku TEXT PRIMARY KEY, name TEXT NOT NULL, category TEXT NOT NULL);
	CREATE TABLE inventory_movements (
		id INTEGER PRIMARY KEY, sku TEXT NOT NULL REFERENCES stock_items(sku),
		warehouse_code TEXT NOT NULL REFERENCES warehouses(code), direction TEXT NOT NULL CHECK(direction IN ('in','out')),
		quantity INTEGER NOT NULL CHECK(quantity > 0), movement_date TEXT NOT NULL);
	CREATE INDEX inventory_warehouse ON inventory_movements(warehouse_code,movement_date);
	INSERT INTO warehouses VALUES ('N','North Crossdock'),('E','East Fulfillment'),('W','West Reserve');
	INSERT INTO stock_items VALUES ('A','Industrial Beam Clamp','Hardware'),('B','Retail Drawer Handle','Hardware'),('C','Facility Wall Shelf','Fixtures');
	INSERT INTO inventory_movements VALUES
		(1,'A','N','in',30,'2026-01-05'),(2,'A','N','out',12,'2026-01-06'),
		(3,'B','E','in',45,'2026-01-06'),(4,'C','W','in',20,'2026-01-07'),
		(5,'C','W','out',8,'2026-01-08'),(6,'B','E','out',6,'2026-01-09');`

const subscriptionDemoSQL = `
	CREATE TABLE accounts (id INTEGER PRIMARY KEY, name TEXT NOT NULL, region TEXT NOT NULL);
	CREATE TABLE plans (code TEXT PRIMARY KEY, monthly_cents INTEGER NOT NULL);
	CREATE TABLE subscriptions (id INTEGER PRIMARY KEY, account_id INTEGER NOT NULL REFERENCES accounts(id),
		plan_code TEXT NOT NULL REFERENCES plans(code), started_on TEXT NOT NULL);
	CREATE TABLE invoices (id INTEGER PRIMARY KEY, subscription_id INTEGER NOT NULL REFERENCES subscriptions(id),
		billing_month TEXT NOT NULL, amount_cents INTEGER NOT NULL, UNIQUE(subscription_id,billing_month));
	CREATE INDEX invoices_month ON invoices(billing_month);
	CREATE VIEW monthly_revenue AS SELECT billing_month, SUM(amount_cents) AS amount_cents
		FROM invoices GROUP BY billing_month;
	INSERT INTO accounts VALUES (1,'Acme Analytics','East'),(2,'Studio North Design','West'),(3,'Orbit Logistics','East');
	INSERT INTO plans VALUES ('starter',1900),('team',5900),('enterprise',14900),('trial',0);
	INSERT INTO subscriptions VALUES (1,1,'team','2026-01-01'),(2,2,'starter','2026-02-01'),(3,3,'team','2026-03-01');
	INSERT INTO invoices VALUES (1,1,'2026-01',5900),(2,1,'2026-02',5900),(3,2,'2026-02',1900),
		(4,1,'2026-03',5900),(5,2,'2026-03',1900),(6,3,'2026-03',5900);`

var demoEvents = []record{
	{"_id": "evt-1", "event_type": "view", "duration_ms": int32(180), "device": record{"os": "Windows", "browser": "Chrome"},
		"geo": record{"country": "US", "region": "CA"}, "session_id": "sess-00001", "product_sku": "SKU-001"},
	{"_id": "evt-2", "event_type": "view", "duration_ms": int32(230), "device": record{"os": "Android", "browser": "Chrome"},
		"geo": record{"country": "US", "region": "TX"}, "session_id": "sess-00002", "product_sku": "SKU-014"},
	{"_id": "evt-3", "event_type": "search", "duration_ms": int32(470), "device": record{"os": "Android", "browser": "Firefox"},
		"filters": []any{"inventory", "in stock"}, "geo": record{"country": "CA", "region": "ON"},
		"session_id": "sess-00003", "product_sku": "SKU-022"},
	{"_id": "evt-4", "event_type": "add_to_cart", "duration_ms": int32(330), "device": record{"os": "iOS", "browser": "Safari"},
		"geo": record{"country": "GB", "region": "ENG"}, "session_id": "sess-00004", "product_sku": "SKU-008"},
	{"_id": "evt-5", "event_type": "checkout", "duration_ms": int32(920), "device": record{"os": "Windows", "browser": "Edge"},
		"geo": record{"country": "US", "region": "NY"}, "session_id": "sess-00005", "product_sku": "SKU-008", "revenue_cents": int32(4200)},
	{"_id": "evt-6", "event_type": "purchase", "duration_ms": int32(510), "device": record{"os": "Windows", "browser": "Chrome"},
		"geo": record{"country": "DE", "region": "BY"}, "session_id": "sess-00006", "product_sku": "SKU-031", "revenue_cents": int32(18900)},
	{"_id": "evt-7", "event_type": "export", "duration_ms": int32(880), "device": record{"os": "iOS", "browser": "Safari"},
		"geo": record{"country": "JP", "region": "13"}, "session_id": "sess-00007", "product_sku": "SKU-045"},
	{"_id": "evt-8", "event_type": "view", "device": record{"os": "iOS", "browser": "Safari"},
		"geo": record{"country": "AU", "region": "NSW"}, "session_id": "sess-00008", "product_sku": "SKU-002"},
}

func inspectDemoDocuments(ctx context.Context, request inspection) (string, []object, error) {
	demo := demos["demo-mongodb"]
	obj := newObject("events", "collection")
	count := len(demoEvents)
	obj.SampleCount = &count
	obj.Indexes = []record{
		{"name": "_id_", "keys": [][]any{{"_id", 1}}, "is_unique": true},
		{"name": "event_type_1", "keys": [][]any{{"event_type", 1}}, "is_unique": false},
	}
	observed := map[string]observedMongoField{}
	for _, document := range demoEvents {
		observeMongo(document, nil, observed)
	}
	for _, observedField := range observed {
		names := []string{}
		for name := range observedField.types {
			names = append(names, name)
		}
		sort.Strings(names)
		field := mongoField(observedField.path, "sample")
		field["type"] = strings.Join(names, " | ")
		obj.Fields = append(obj.Fields, field)
	}
	sort.Slice(obj.Fields, func(i, j int) bool { return obj.Fields[i]["name"].(string) < obj.Fields[j]["name"].(string) })
	_, fixtureObjects, err := inspectSQLite(ctx, request)
	if err != nil {
		return "", nil, err
	}
	objects := []object{obj}
	for _, fixtureObject := range fixtureObjects {
		if fixtureObject.Name != obj.Name {
			objects = append(objects, fixtureObject)
		}
	}
	return demo.Label, objects, nil
}

func seedDemoDocuments(ctx context.Context, db *sql.Tx) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE events (
		_id TEXT PRIMARY KEY, event_type TEXT NOT NULL, duration_ms INTEGER,
		"device.os" TEXT NOT NULL, "device.browser" TEXT, "geo.country" TEXT, "geo.region" TEXT,
		session_id TEXT, product_sku TEXT, revenue_cents INTEGER);
		CREATE INDEX event_type_1 ON events(event_type);
		CREATE INDEX events_country ON events("geo.country");`); err != nil {
		return err
	}
	for _, event := range demoEvents {
		device, _ := event["device"].(record)
		geo, _ := event["geo"].(record)
		if _, err := db.ExecContext(ctx, `INSERT INTO events VALUES (?,?,?,?,?,?,?,?,?,?)`,
			event["_id"], event["event_type"], event["duration_ms"],
			device["os"], device["browser"], geo["country"], geo["region"],
			event["session_id"], event["product_sku"], event["revenue_cents"]); err != nil {
			return err
		}
	}
	return nil
}
