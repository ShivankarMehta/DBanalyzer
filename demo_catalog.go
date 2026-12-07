package main

import (
	"context"
	"database/sql"
	"sort"
	"strings"
)

type demoSpec struct {
	Label       string       `json:"label"`
	Description string       `json:"description"`
	Reports     []demoReport `json:"reports"`
	Prompt      string       `json:"prompt"`
}

type demoReport struct {
	Label string     `json:"label"`
	Plan  reportPlan `json:"plan"`
}

var demos = map[string]demoSpec{
	"demo": {
		Label: "SQLite demo · Store orders", Description: "Over 10,000 orders with customers, nested product categories, payments, shipments, returns, and intentionally incomplete contacts.",
		Reports: []demoReport{
			{"Units sold by product", reportPlan{Table: "order_items", Group: "product_id", Measure: "quantity", Operation: "sum", Chart: "bar", Order: "value"}},
			{"Orders by customer", reportPlan{Table: "orders", Group: "customer_id", Operation: "count", Chart: "pie", Order: "value"}},
			{"Order totals", reportPlan{Table: "order_totals", Operation: "detail", Chart: "table", Columns: []string{"order_id", "total_cents"}}},
			{"Payments by status", reportPlan{Table: "order_payments", Group: "status", Measure: "amount_cents", Operation: "sum", Chart: "bar", Order: "value"}},
			{"Returned units by reason", reportPlan{Table: "order_returns", Group: "reason", Measure: "quantity", Operation: "sum", Chart: "lollipop", Order: "value"}},
		},
		Prompt: "How do customers, orders, and products relate?",
	},
	"demo-mysql": {
		Label: "MySQL example · Inventory", Description: "Over 10,000 stock movements, plus suppliers, warehouse bins, and purchase orders. Served by local SQLite.",
		Reports: []demoReport{
			{"Units moved by warehouse", reportPlan{Table: "inventory_movements", Group: "warehouse_code", Measure: "quantity", Operation: "sum", Chart: "column", Order: "value"}},
			{"Movements by direction", reportPlan{Table: "inventory_movements", Group: "direction", Operation: "count", Chart: "doughnut", Order: "value"}},
			{"Stock movement log", reportPlan{Table: "inventory_movements", Operation: "detail", Chart: "table", Columns: []string{"sku", "warehouse_code", "direction", "quantity", "movement_date"}}},
			{"Current stock by warehouse", reportPlan{Table: "warehouse_stock_summary", Group: "warehouse_code", Measure: "on_hand", Operation: "sum", Chart: "bar", Order: "value"}},
			{"Purchase orders by status", reportPlan{Table: "purchase_orders", Group: "status", Operation: "count", Chart: "dot", Order: "value"}},
		},
		Prompt: "Which tables show what moved and where?",
	},
	"demo-postgresql": {
		Label: "PostgreSQL example · Subscriptions", Description: "Over 10,000 invoices with account members, plan changes, payment attempts, and credits. Served by local SQLite.",
		Reports: []demoReport{
			{"Monthly revenue", reportPlan{Table: "monthly_revenue", Group: "billing_month", Measure: "amount_cents", Operation: "sum", Chart: "step", Order: "category"}},
			{"Invoices by month", reportPlan{Table: "invoices", Group: "billing_month", Operation: "count", Chart: "area", Order: "category"}},
			{"Invoice register", reportPlan{Table: "invoices", Operation: "detail", Chart: "table", Columns: []string{"id", "subscription_id", "billing_month", "amount_cents"}}},
			{"Subscription lifecycle events", reportPlan{Table: "subscription_events", Group: "event_type", Operation: "count", Chart: "bar", Order: "value"}},
			{"Invoice payments by status", reportPlan{Table: "invoice_payments", Group: "status", Measure: "amount_cents", Operation: "sum", Chart: "column", Order: "value"}},
		},
		Prompt: "How are subscription plans, accounts, and invoices linked?",
	},
	"demo-mongodb": {
		Label: "MongoDB example · Product events", Description: "Over 10,000 synthetic product events, with sample nested fields and local report results.",
		Reports: []demoReport{
			{"Events by type", reportPlan{Table: "events", Group: "event_type", Operation: "count", Chart: "doughnut", Order: "value"}},
			{"Average duration by device", reportPlan{Table: "events", Group: "device.os", Measure: "duration_ms", Operation: "avg", Chart: "bar", Order: "value"}},
			{"Sample event rows", reportPlan{Table: "events", Operation: "detail", Chart: "table", Columns: []string{"_id", "event_type", "duration_ms", "device.os"}}},
		},
		Prompt: "Which event fields are sampled, and what types are observed?",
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
	INSERT INTO warehouses VALUES ('N','North'),('E','East'),('W','West');
	INSERT INTO stock_items VALUES ('A','Clamp','Hardware'),('B','Handle','Hardware'),('C','Shelf','Fixtures');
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
	INSERT INTO accounts VALUES (1,'Acme','East'),(2,'Studio','West'),(3,'Orbit','East');
	INSERT INTO plans VALUES ('starter',1900),('team',5900);
	INSERT INTO subscriptions VALUES (1,1,'team','2026-01-01'),(2,2,'starter','2026-02-01'),(3,3,'team','2026-03-01');
	INSERT INTO invoices VALUES (1,1,'2026-01',5900),(2,1,'2026-02',5900),(3,2,'2026-02',1900),
		(4,1,'2026-03',5900),(5,2,'2026-03',1900),(6,3,'2026-03',5900);`

var demoEvents = []record{
	{"_id": "evt-1", "event_type": "view", "duration_ms": int32(180), "device": record{"os": "Windows"}},
	{"_id": "evt-2", "event_type": "view", "duration_ms": int32(230), "device": record{"os": "Android"}},
	{"_id": "evt-3", "event_type": "search", "duration_ms": int32(470), "device": record{"os": "Android"}, "filters": []any{"inventory", "in stock"}},
	{"_id": "evt-4", "event_type": "view", "duration_ms": int32(330), "device": record{"os": "iOS"}},
	{"_id": "evt-5", "event_type": "export", "duration_ms": int32(920), "device": record{"os": "Windows"}},
	{"_id": "evt-6", "event_type": "search", "duration_ms": int32(510), "device": record{"os": "Windows"}},
	{"_id": "evt-7", "event_type": "view", "device": record{"os": "iOS"}},
}

func inspectDemoDocuments(_ context.Context, _ inspection) (string, []object, error) {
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
	return demo.Label, []object{obj}, nil
}

func seedDemoDocuments(ctx context.Context, db *sql.Tx) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE events (_id TEXT PRIMARY KEY,event_type TEXT NOT NULL,duration_ms INTEGER,"device.os" TEXT NOT NULL);
		CREATE INDEX event_type_1 ON events(event_type)`); err != nil {
		return err
	}
	for _, event := range demoEvents {
		if _, err := db.ExecContext(ctx, `INSERT INTO events VALUES (?,?,?,?)`,
			event["_id"], event["event_type"], event["duration_ms"], event["device"].(record)["os"]); err != nil {
			return err
		}
	}
	return nil
}
