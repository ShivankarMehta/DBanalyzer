package domain

import "testing"

func TestReadLimitStaysInsideTheCap(t *testing.T) {
	if ReadLimit(0) != 10 || ReadLimit(-4) != 10 || ReadLimit(7) != 7 || ReadLimit(100) != 20 {
		t.Fatalf("limits = %d %d %d %d", ReadLimit(0), ReadLimit(-4), ReadLimit(7), ReadLimit(100))
	}
}

func TestBoundedCommandUsesTheEngineLanguage(t *testing.T) {
	language, command := BoundedCommand("neo4j", "Customer", 100)
	if language != "Cypher" || command != "MATCH (n:`Customer`) RETURN n LIMIT 20" {
		t.Fatalf("%s %s", language, command)
	}
	language, command = BoundedCommand("cassandra", "orders", 0)
	if language != "CQL" || command != `SELECT * FROM "orders" LIMIT 10;` {
		t.Fatalf("%s %s", language, command)
	}
	language, command = BoundedCommand("prometheus", "http_requests_total", 5)
	if language != "PromQL" || command != "http_requests_total" {
		t.Fatalf("%s %s", language, command)
	}
	language, command = BoundedCommand("mysql", "orders", 5)
	if language != "SQL" || command != "SELECT *\nFROM `orders`\nLIMIT 5" {
		t.Fatalf("%s %s", language, command)
	}
}

func TestImpactedWorkFindsBreakingEdits(t *testing.T) {
	edits := []SchemaEdit{
		{Object: "orders", Kind: "Removed column", Detail: "status"},
		{Object: "customers", Kind: "Added column", Detail: "nickname"},
	}
	work := []SavedWork{
		{Kind: "report", Label: "Orders by status", Body: "orders status"},
		{Kind: "question", Label: "Who bought the most?", Body: "customers nickname"},
	}
	impacts := ImpactedWork(edits, work)
	if len(impacts) != 1 || impacts[0].Label != "Orders by status" || impacts[0].Change != "Removed column" {
		t.Fatalf("%+v", impacts)
	}
}

func TestRankSourcesKeepsKeywordMatches(t *testing.T) {
	ranked := RankSources([]string{"orders", "region"}, []SourceCandidate{
		{Snapshot: "a", Object: "customers", Body: "email"},
		{Snapshot: "b", Object: "orders", Body: "orders region total"},
		{Snapshot: "c", Object: "events", Body: "orders"},
	})
	if len(ranked) != 2 || ranked[0].Snapshot != "b" || ranked[0].Score < ranked[1].Score {
		t.Fatalf("%+v", ranked)
	}
}
