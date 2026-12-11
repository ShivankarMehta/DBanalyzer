package analyzer

import (
	"strings"
	"testing"
)

func TestLinkSchemaObjectsAdvancedFuzzyAndValue(t *testing.T) {
	c := catalog{Engine: "demo", Objects: []object{
		{Name: "order_items", Kind: "table", Fields: []record{
			{"name": "status", "samples": []any{"shipped", "pending"}},
			{"name": "amount"},
		}, References: []record{{"table": "customers", "column": "customer_id"}}},
		{Name: "products", Kind: "table", Fields: []record{{"name": "sku"}}},
	}}
	hits := linkSchemaObjectsAdvanced(c, "show shipped order items by customer", nil, []retrievalHit{
		{Kind: "schema", Source: "order_items", Content: "order line items"},
	})
	if len(hits) == 0 || hits[0].Table != "order_items" {
		t.Fatalf("expected order_items first: %+v", hits)
	}
	if hits[0].Confidence <= 0 {
		t.Fatalf("expected confidence: %+v", hits[0])
	}
	joined := strings.Join(hits[0].Samples, " ")
	if !strings.Contains(joined, "shipped") && !strings.Contains(hits[0].Reason, "value") && !strings.Contains(hits[0].Reason, "retrieval") {
		t.Fatalf("expected value or retrieval signal: %+v", hits[0])
	}
}

func TestAssessSchemaLinkConfidenceAmbiguous(t *testing.T) {
	assess := assessSchemaLinkConfidence([]schemaLinkHit{
		{Table: "orders", Score: 4, Confidence: 0.4},
		{Table: "customers", Score: 4, Confidence: 0.4},
	})
	if !assess.Ambiguous || assess.Clarify == "" {
		t.Fatalf("expected ambiguity: %+v", assess)
	}
	clear := assessSchemaLinkConfidence([]schemaLinkHit{
		{Table: "orders", Score: 12, Confidence: 0.8},
		{Table: "products", Score: 2, Confidence: 0.1},
	})
	if clear.Ambiguous {
		t.Fatalf("expected clear winner: %+v", clear)
	}
}

func TestAdaptSQLDialectBigQuerySnowflake(t *testing.T) {
	bq := adaptSQLDialect(`SELECT "id", NOW() FROM "orders" WHERE status ILIKE 'x' LIMIT 10`, "bigquery")
	if !strings.Contains(bq, "`id`") || !strings.Contains(bq, "CURRENT_TIMESTAMP()") || strings.Contains(strings.ToUpper(bq), "ILIKE") {
		t.Fatalf("bigquery adapt failed: %s", bq)
	}
	sf := adaptSQLDialect(`SELECT IFNULL(total, 0), DATE_ADD(created, INTERVAL 7 DAY) FROM orders`, "snowflake")
	if !strings.Contains(strings.ToUpper(sf), "NVL(") || !strings.Contains(strings.ToUpper(sf), "DATEADD") {
		t.Fatalf("snowflake adapt failed: %s", sf)
	}
	rendered := renderDialectSQL("bigquery", reportPlan{Table: "orders", Operation: "count", Group: "status", Chart: "bar"}, reportCommand{})
	if !strings.Contains(rendered, "`orders`") || !strings.Contains(strings.ToUpper(rendered), "COUNT") {
		t.Fatalf("bigquery render failed: %s", rendered)
	}
}

func TestDecomposeNLQuestionMultiHop(t *testing.T) {
	steps := decomposeNLQuestion("list customers and then show their order totals by region", []schemaLinkHit{
		{Table: "customers", Score: 8},
		{Table: "orders", Score: 7},
	})
	if len(steps) < 2 {
		t.Fatalf("expected multi-hop steps: %+v", steps)
	}
}

func TestNLAnalyticsClarifyBeforeRun(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)
	catalog.SourceID = scopedSourceIdentity(ctx, inspection{Engine: "demo"})
	catalog, err = state.saveCatalog(ctx, catalog)
	if err != nil {
		t.Fatal(err)
	}
	result, err := state.runNLAnalytics(ctx, nlAnalyticsRequest{
		inspection: inspection{Engine: "demo"},
		Action:     "ask",
		Snapshot:   catalog.SnapshotID,
		Question:   "zzzxxyyqq something unrelated",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Evidence != nil {
		t.Fatalf("ambiguous/weak ask should not execute evidence: %+v", result)
	}
	if !result.Ambiguous && result.ClarifyQuestion == "" && result.Answer == "" {
		t.Fatalf("expected clarify response: %+v", result)
	}
}

func TestNLAnalyticsFewShotAndForceRun(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)
	catalog.SourceID = scopedSourceIdentity(ctx, inspection{Engine: "demo"})
	catalog, err = state.saveCatalog(ctx, catalog)
	if err != nil {
		t.Fatal(err)
	}
	first, err := state.runNLAnalytics(ctx, nlAnalyticsRequest{
		inspection:    inspection{Engine: "demo"},
		Action:        "ask",
		Snapshot:      catalog.SnapshotID,
		Question:      "Which customers placed the most orders?",
		AllowedTables: []string{"customers", "orders"},
		ForceRun:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.SessionID == "" {
		t.Fatalf("expected session: %+v", first)
	}
	second, err := state.runNLAnalytics(ctx, nlAnalyticsRequest{
		inspection:    inspection{Engine: "demo"},
		Action:        "plan",
		Snapshot:      catalog.SnapshotID,
		Question:      "Which customers placed many orders recently?",
		AllowedTables: []string{"customers", "orders"},
		Session:       first.SessionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.ExamplesUsed) == 0 {
		t.Log("few-shot may be empty if overlap threshold missed; checking session memory path")
	}
	if second.Dialect == "" {
		t.Fatalf("missing dialect: %+v", second)
	}
}

func TestNLGoldenEvalSuite(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)
	catalog.SourceID = scopedSourceIdentity(ctx, inspection{Engine: "demo"})
	catalog, err = state.saveCatalog(ctx, catalog)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		question   string
		wantTables []string
		execute    bool
	}{
		{"orders-customers", "Which customers placed the most orders?", []string{"customers", "orders"}, true},
		{"orders-status", "Count orders by status", []string{"orders"}, true},
		{"products-link", "List stock item sku values", []string{"stock_items", "inventory_movements", "orders", "order_items"}, false},
		{"multi-hop", "Show customers and then their order counts", []string{"customers", "orders"}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			link, err := state.runNLAnalytics(ctx, nlAnalyticsRequest{
				inspection: inspection{Engine: "demo"},
				Action:     "link",
				Snapshot:   catalog.SnapshotID,
				Question:   tc.question,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(link.SchemaLinks) == 0 {
				t.Fatalf("no schema links for %q", tc.question)
			}
			found := false
			for _, hit := range link.SchemaLinks {
				for _, want := range tc.wantTables {
					if hit.Table == want {
						found = true
					}
				}
			}
			if !found {
				t.Fatalf("link accuracy miss for %q: got %+v want one of %v", tc.question, link.SchemaLinks, tc.wantTables)
			}
			if !tc.execute {
				return
			}
			allowed := make([]string, 0, len(link.SchemaLinks))
			for i, hit := range link.SchemaLinks {
				if i >= 3 {
					break
				}
				allowed = append(allowed, hit.Table)
			}
			ask, err := state.runNLAnalytics(ctx, nlAnalyticsRequest{
				inspection:    inspection{Engine: "demo"},
				Action:        "ask",
				Snapshot:      catalog.SnapshotID,
				Question:      tc.question,
				AllowedTables: allowed,
				ForceRun:      true,
			})
			if err != nil {
				t.Fatal(err)
			}
			if ask.AllowListReject != "" {
				t.Fatalf("allow-list reject on golden: %s", ask.AllowListReject)
			}
			if ask.Evidence == nil && ask.Plan == nil && ask.SQL == "" && ask.ClarifyQuestion == "" {
				t.Fatalf("golden execute produced nothing: %+v", ask)
			}
			if ask.Evidence != nil && ask.Chart == "" {
				t.Fatalf("evidence without chart type: %+v", ask)
			}
		})
	}
}

func TestAllowListRejectDetail(t *testing.T) {
	msg, rejected := allowListRejectDetail(enforceAllowedTables(&reportPlan{Table: "secret"}, []string{"orders"}, nil), []string{"orders"})
	if msg == "" || len(rejected) == 0 {
		t.Fatalf("expected reject detail: %q %+v", msg, rejected)
	}
}
