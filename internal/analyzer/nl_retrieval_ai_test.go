package analyzer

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
	three := reciprocalRankFusionLanes(60,
		map[string]int{"a": 1, "b": 2},
		map[string]int{"b": 1, "c": 2},
		map[string]int{"b": 1, "a": 3},
	)
	if three["b"] <= three["a"] || three["b"] <= fused["b"] {
		t.Fatalf("expected SQL lane to boost b further: fused=%+v three=%+v", fused, three)
	}
	if ftsScore("settled order totals by region", []string{"settled", "order"}) <= 0 {
		t.Fatal("expected positive FTS score")
	}
	if sqlFilterScore(map[string]string{"object": "orders", "engine": "demo"}, "schema", "orders", map[string]string{"kind": "schema"}, []string{"orders"}) <= 0 {
		t.Fatal("expected positive SQL filter score")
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
		Filter: map[string]string{"kind": "note"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(search.Hits) == 0 || search.Compressed == "" {
		t.Fatalf("hybrid search = %+v", search)
	}
	if !strings.Contains(search.Mode, "hybrid") && search.Mode != "fts+keyword" && search.Mode != "hybrid-rrf-sql-fts" && search.Mode != "hybrid-rrf-vector-sql-fts" && search.Mode != "hybrid-rrf-vector-fts" {
		t.Fatalf("unexpected hybrid mode: %s", search.Mode)
	}
	if search.Hits[0].FTS <= 0 && search.Hits[0].Keyword <= 0 && search.Hits[0].SQL <= 0 {
		t.Fatalf("expected FTS/SQL lane scores on hits: %+v", search.Hits[0])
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

func TestNLAnalyticsSessionMemoryAndAllowList(t *testing.T) {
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
		inspection: inspection{Engine: "demo"},
		Action:     "ask", Snapshot: catalog.SnapshotID, Question: "Which customers placed the most orders?",
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.SessionID == "" || len(first.Turns) == 0 {
		t.Fatalf("expected session turn: %+v", first)
	}
	if first.Evidence != nil && first.Chart == "" {
		t.Fatalf("expected chart type with evidence: %+v", first)
	}
	memory := state.nlSessionDraftMemory(ctx, first.SessionID)
	if memory == "" || !strings.Contains(memory, "Q:") {
		t.Fatalf("session memory missing prior Q: %q", memory)
	}
	rejected, err := state.runNLAnalytics(ctx, nlAnalyticsRequest{
		inspection:    inspection{Engine: "demo"},
		Action:        "link",
		Snapshot:      catalog.SnapshotID,
		Question:      "Count orders by status",
		AllowedTables: []string{"__missing_table__"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rejected.SchemaLinks) != 0 {
		t.Fatalf("allow-list should filter schema links: %+v", rejected.SchemaLinks)
	}
}

func TestNLAnalyticsRetrievalContextSoft(t *testing.T) {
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
	_, _ = state.runRetrievalAI(ctx, retrievalAIRequest{
		Action: "seed-schema", Snapshot: catalog.SnapshotID, Name: "nl-seed",
	})
	result, err := state.runNLAnalytics(ctx, nlAnalyticsRequest{
		inspection:    inspection{Engine: "demo"},
		Action:        "plan",
		Snapshot:      catalog.SnapshotID,
		Question:      "Which customers placed the most orders?",
		AllowedTables: []string{"customers", "orders"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Plan != nil && result.Plan.Table != "customers" && result.Plan.Table != "orders" {
		t.Fatalf("plan outside allow-list: %+v", result.Plan)
	}
	if result.Dialect == "" {
		t.Fatalf("expected dialect: %+v", result)
	}
	if result.Compressed == "" && len(result.Hits) == 0 {
		// Soft-fail is allowed when no index exists; seed above should usually populate graph context.
		t.Log("retrieval context empty after seed; graph soft-fail tolerated")
	}
}

func TestEnforceAllowedTables(t *testing.T) {
	plan := &reportPlan{Table: "orders", Chart: "bar", Operation: "count", Group: "status"}
	if err := enforceAllowedTables(plan, []string{"customers"}, nil); err == nil {
		t.Fatal("expected allow-list rejection")
	}
	if err := enforceAllowedTables(plan, []string{"orders", "customers"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestDB4AIFullLoopGlossaryExportGrounding(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	if _, err := state.db.Exec(`INSERT INTO local_profiles VALUES('tester','Tester');
		INSERT INTO local_workspaces(id,name,owner) VALUES('ws','Workspace','tester')`); err != nil {
		t.Fatal(err)
	}
	ctx, catalog := testDemoCatalog(t, state)
	_, err = state.saveWorkspaceItem(ctx, workspaceRequest{Snapshot: catalog.SnapshotID, Item: workspaceItem{
		Kind: "rule", Label: "Settled revenue", Definition: "Only completed orders count toward revenue totals by region", Approval: "approved", Owner: "finance",
	}})
	if err != nil {
		t.Fatal(err)
	}
	glossary := state.relevantGlossary(ctx, catalog.SnapshotID, "settled revenue by region for completed orders")
	if len(glossary) == 0 || glossary[0].Kind != "rule" {
		t.Fatalf("expected business rule in glossary RAG: %+v", glossary)
	}
	seeded, err := state.runRetrievalAI(ctx, retrievalAIRequest{Action: "seed-schema", Snapshot: catalog.SnapshotID, Name: "db4ai-full"})
	if err != nil || seeded.Chunks == 0 {
		t.Fatalf("seed = %+v err=%v", seeded, err)
	}
	reindexed, err := state.runRetrievalAI(ctx, retrievalAIRequest{
		Action: "reindex", Snapshot: catalog.SnapshotID, IndexID: seeded.IndexID, Name: "db4ai-full",
	})
	if err != nil || reindexed.Mode != "reindex" {
		t.Fatalf("reindex = %+v err=%v", reindexed, err)
	}
	hybrid, err := state.runRetrievalAI(ctx, retrievalAIRequest{
		Action: "search", IndexID: reindexed.IndexID, Query: "settled revenue by region", Keyword: "orders",
		Filter: map[string]string{"kind": "schema"},
	})
	if err != nil || len(hybrid.Hits) == 0 || hybrid.Compressed == "" {
		t.Fatalf("hybrid = %+v err=%v", hybrid, err)
	}
	nl, err := state.runNLAnalytics(ctx, nlAnalyticsRequest{
		inspection: inspection{Engine: "demo"},
		Action:     "plan", Snapshot: catalog.SnapshotID, Question: "Show settled revenue by region for completed orders",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(nl.Glossary) == 0 {
		t.Fatalf("NL plan missing glossary grounding: %+v", nl)
	}
	draft, err := state.draftFromSnapshot(ctx, reportDraftInput{
		Snapshot: catalog.SnapshotID, Description: "settled revenue by region completed orders",
	})
	if len(draft.Glossary) == 0 {
		t.Fatalf("Ask/draft missing glossary: %+v err=%v", draft, err)
	}
	if err != nil && !strings.Contains(err.Error(), "AI context") && !strings.Contains(strings.ToLower(err.Error()), "ollama") {
		t.Fatal(err)
	}
	pack, err := state.exportAIContext(ctx, contextExportRequest{Snapshot: catalog.SnapshotID, Format: "both"})
	if err != nil || pack.Markdown == "" || len(pack.PolicyBadges) == 0 {
		t.Fatalf("governed export = %+v err=%v", pack, err)
	}
	if pack.MaskedColumns == 0 && !strings.Contains(strings.Join(pack.PolicyBadges, " "), "Sensitive") {
		t.Fatalf("expected masking/policy badges: %+v", pack.PolicyBadges)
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
