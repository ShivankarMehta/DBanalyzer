package analyzer

import (
	"strings"
	"testing"
)

func TestEngineCapabilityCoversAllConnectors(t *testing.T) {
	ids := allConnectorEngineIDs()
	if len(ids) < 40 {
		t.Fatalf("expected >=40 connectors from UI registry, got %d", len(ids))
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate connector id %s", id)
		}
		seen[id] = true
		cap := engineCapabilityFor(id)
		if cap.ID != id {
			t.Fatalf("capability id = %s, want %s", cap.ID, id)
		}
		if cap.Family == "" || cap.Maturity == "" || cap.MaturityLabel == "" {
			t.Fatalf("%s missing family/maturity: %+v", id, cap)
		}
		if cap.QueryLanguage == "" {
			t.Fatalf("%s missing query_language", id)
		}
		if !cap.Glossary || !cap.Grounding || !cap.Export || !cap.ConfirmWrites {
			t.Fatalf("%s should always support glossary/grounding/export/confirm", id)
		}
		if cap.AutonomousOps == "" || cap.NLAnalytics == "" || cap.Retrieval == "" {
			t.Fatalf("%s missing AI surface levels: %+v", id, cap)
		}
	}
	for _, must := range []string{
		"sqlite", "mysql", "postgresql", "mongodb", "redis", "valkey",
		"sqlserver", "oracle", "bigquery", "snowflake", "clickhouse", "duckdb",
		"cassandra", "neo4j", "qdrant", "pinecone", "prometheus", "dynamodb",
		"mariadb", "tidb", "cockroachdb", "pgvector", "demo", "demo-mongodb",
	} {
		if !seen[must] {
			t.Fatalf("missing expected UI connector %s", must)
		}
	}
}

func TestEngineCapabilitySQLVsNonSQL(t *testing.T) {
	sqlFull := engineCapabilityFor("postgresql")
	if !sqlFull.HybridSQL || !sqlFull.SupportsSQLExecute() || sqlFull.Maturity != "full" {
		t.Fatalf("postgresql should be full SQL AI: %+v", sqlFull)
	}
	mongo := engineCapabilityFor("mongodb")
	if mongo.HybridSQL || mongo.QueryLanguage != "mongodb" {
		t.Fatalf("mongodb hybrid/query mismatch: %+v", mongo)
	}
	redis := engineCapabilityFor("redis")
	if redis.SupportsSQLExecute() || redis.NLAnalytics != "degraded" {
		t.Fatalf("redis should degrade NL execute: %+v", redis)
	}
	bq := engineCapabilityFor("bigquery")
	if bq.Dialect != "bigquery" || bq.NLAnalytics != "dialect" {
		t.Fatalf("bigquery dialect maturity: %+v", bq)
	}
	vector := engineCapabilityFor("pinecone")
	if vector.Family != "vector" || vector.Maturity != "preview" {
		t.Fatalf("pinecone preview vector: %+v", vector)
	}
}

func TestNormalizeSQLDialectMultiEngine(t *testing.T) {
	cases := map[string]string{
		"mariadb": "mysql", "tidb": "mysql", "cockroachdb": "postgresql",
		"yugabytedb": "postgresql", "timescaledb": "postgresql", "pgvector": "postgresql",
		"redshift": "postgresql", "duckdb": "duckdb", "clickhouse": "clickhouse",
		"sqlserver": "sqlserver", "oracle": "oracle", "snowflake": "snowflake",
		"bigquery": "bigquery", "db2": "db2", "demo": "mysql", "demo-postgresql": "postgresql",
		"mongodb": "mongodb",
	}
	for engine, want := range cases {
		if got := normalizeSQLDialect(engine, ""); got != want {
			t.Fatalf("normalizeSQLDialect(%s)=%s want %s", engine, got, want)
		}
	}
}

func TestAdviseKnobsMultiEngine(t *testing.T) {
	fp := workloadFingerprint{Label: "read_heavy", ReadHeavy: 0.8, JoinHeavy: 0.4, WriteHeavy: 0.2, ScanHeavy: 0.55, HotTables: []string{"orders"}}
	for _, engine := range allConnectorEngineIDs() {
		knobs := adviseKnobs(engine, fp)
		if len(knobs) == 0 {
			t.Fatalf("expected knobs for %s", engine)
		}
		cap := engineCapabilityFor(engine)
		cat := catalog{Engine: engine, ConnectorID: engine, Objects: []object{
			{Name: "orders", Kind: "table", Fields: []record{{"name": "id"}, {"name": "status"}}, Indexes: []record{}},
		}}
		indexes := adviseIndexes(cat, fp, 6)
		if len(indexes) == 0 {
			t.Fatalf("expected index advice for %s", engine)
		}
		views := adviseViews(cat, fp, 6)
		if len(views) == 0 {
			t.Fatalf("expected view advice for %s", engine)
		}
		rewrites := rewriteSQLAdvice(cat, "", fp)
		if len(rewrites) == 0 {
			t.Fatalf("expected rewrite/hint advice for %s", engine)
		}
		if cap.QueryLanguage != "sql" && cap.QueryLanguage != "mongodb" {
			found := false
			for _, r := range rewrites {
				if r.Technique == "engine-native-hint" || strings.Contains(strings.ToLower(r.Rationale), "degrad") {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("%s non-SQL rewrite should degrade with label: %+v", engine, rewrites)
			}
		}
		cards := estimateCardinalities(cat, "", 8)
		if len(cards) == 0 {
			t.Fatalf("expected cardinality for %s", engine)
		}
		design := continuousPhysicalDesign(cat, fp, 8)
		if len(design) == 0 {
			t.Fatalf("expected physical design for %s", engine)
		}
	}
}
