package main

import (
	"strings"
	"testing"
)

func TestNormalizeSQLDialect(t *testing.T) {
	if got := normalizeSQLDialect("demo", ""); got != "mysql" {
		t.Fatalf("demo dialect = %s", got)
	}
	if got := normalizeSQLDialect("postgresql", "postgres"); got != "postgresql" {
		t.Fatalf("postgres alias = %s", got)
	}
	if got := normalizeSQLDialect("sqlite", "sqlserver"); got != "sqlserver" {
		t.Fatalf("override = %s", got)
	}
}

func TestLinkSchemaObjectsGlossary(t *testing.T) {
	c := catalog{Engine: "demo", Objects: []object{
		{Name: "orders", Kind: "table", Fields: []record{{"name": "customer_id"}, {"name": "total"}}, References: []record{{"table": "customers", "column": "customer_id"}}},
		{Name: "products", Kind: "table", Fields: []record{{"name": "sku"}}},
	}}
	glossary := []workspaceItem{{Label: "Revenue", Definition: "order total settled"}}
	hits := linkSchemaObjects(c, "show revenue by customer", glossary)
	if len(hits) == 0 || hits[0].Table != "orders" {
		t.Fatalf("expected orders linked first: %+v", hits)
	}
	if len(hits[0].FKs) == 0 {
		t.Fatal("expected foreign key links")
	}
}

func TestAdaptAndRenderDialectSQL(t *testing.T) {
	sql := adaptSQLDialect(`SELECT "id" FROM "orders" LIMIT 10`, "mysql")
	if !strings.Contains(sql, "`id`") {
		t.Fatalf("mysql adapt failed: %s", sql)
	}
	plan := reportPlan{Table: "orders", Operation: "count", Group: "status", Chart: "bar"}
	rendered := renderDialectSQL("sqlserver", plan, reportCommand{})
	if !strings.Contains(strings.ToUpper(rendered), "COUNT") || !strings.Contains(rendered, "[orders]") {
		t.Fatalf("sqlserver render failed: %s", rendered)
	}
}

func TestNLAnalyticsSchemaLink(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)
	result, err := state.runNLAnalytics(ctx, nlAnalyticsRequest{
		Action: "link", Snapshot: catalog.SnapshotID, Question: "Which customers placed the most orders?",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.SchemaLinks) == 0 || result.Dialect == "" {
		t.Fatalf("missing schema links: %+v", result)
	}
}

func TestReciprocalRankFusionAndCompress(t *testing.T) {
	fused := reciprocalRankFusion(map[string]int{"a": 1, "b": 2}, map[string]int{"b": 1, "c": 2}, 60)
	if fused["b"] <= fused["a"] {
		t.Fatalf("expected b to rank higher after keyword boost: %+v", fused)
	}
	hits := []retrievalHit{
		{Kind: "schema", Source: "orders", Content: strings.Repeat("order total ", 40)},
		{Kind: "glossary", Source: "Revenue", Content: "settled order value"},
	}
	compressed := compressRetrievalHits(hits, 200)
	if compressed == "" || len(compressed) > 220 {
		t.Fatalf("compress failed: %q", compressed)
	}
}

func TestRetrievalSchemaGraphAndKeywordIndex(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)
	graph, err := state.runRetrievalAI(ctx, retrievalAIRequest{Action: "graph", Snapshot: catalog.SnapshotID, Query: "orders customers"})
	if err != nil {
		t.Fatal(err)
	}
	if len(graph.Nodes) == 0 {
		t.Fatalf("expected schema graph nodes: %+v", graph)
	}
	indexed, err := state.runRetrievalAI(ctx, retrievalAIRequest{
		Action: "index",
		Name:   "demo-memory",
		Documents: []retrievalDoc{
			{Kind: "note", Source: "policy", Content: "Approved revenue means settled order totals by region"},
			{Kind: "note", Source: "rule", Content: "Customer lifetime value uses completed orders only"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if indexed.IndexID == "" || indexed.Chunks != 2 {
		t.Fatalf("index = %+v", indexed)
	}
	search, err := state.runRetrievalAI(ctx, retrievalAIRequest{
		Action: "search", IndexID: indexed.IndexID, Query: "settled order totals", Keyword: "revenue",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(search.Hits) == 0 || search.Compressed == "" {
		t.Fatalf("hybrid search = %+v", search)
	}
	reindexed, err := state.runRetrievalAI(ctx, retrievalAIRequest{
		Action: "reindex", Snapshot: catalog.SnapshotID, IndexID: indexed.IndexID, Name: "demo-memory",
	})
	if err != nil {
		t.Fatal(err)
	}
	if reindexed.IndexID == "" || reindexed.Mode != "reindex" || reindexed.Chunks == 0 {
		t.Fatalf("reindex = %+v", reindexed)
	}
}

func TestInvestigationContinueFields(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx, catalog := testDemoCatalog(t, state)
	first, err := state.runInvestigation(ctx, investigationRequest{
		Action: "start", Snapshot: catalog.SnapshotID, Question: "Which customers placed the most orders?", Title: "Orders look",
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.Answer == "" || len(first.Steps) == 0 {
		t.Fatalf("start = %+v", first)
	}
	second, err := state.runInvestigation(ctx, investigationRequest{
		Action: "continue", Snapshot: catalog.SnapshotID, SessionID: first.SessionID,
		Question: "Break that down by region", Title: "Orders look",
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.Answer == "" {
		t.Fatalf("continue missing answer: %+v", second)
	}
}
