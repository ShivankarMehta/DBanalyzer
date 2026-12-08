package main

import (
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
	if !sqlFull.HybridSQL || !sqlFull.supportsSQLExecute() || sqlFull.Maturity != "full" {
		t.Fatalf("postgresql should be full SQL AI: %+v", sqlFull)
	}
	mongo := engineCapabilityFor("mongodb")
	if mongo.HybridSQL || mongo.QueryLanguage != "mongodb" {
		t.Fatalf("mongodb hybrid/query mismatch: %+v", mongo)
	}
	redis := engineCapabilityFor("redis")
	if redis.supportsSQLExecute() || redis.NLAnalytics != "degraded" {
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
	fp := workloadFingerprint{Label: "read_heavy", ReadHeavy: 0.8, JoinHeavy: 0.4, WriteHeavy: 0.2, ScanHeavy: 0.3}
	for _, engine := range []string{
		"postgresql", "mysql", "sqlite", "mongodb", "sqlserver", "oracle",
		"bigquery", "snowflake", "redis", "cassandra", "clickhouse", "neo4j", "elasticsearch",
	} {
		knobs := adviseKnobs(engine, fp)
		if len(knobs) == 0 {
			t.Fatalf("expected knobs for %s", engine)
		}
	}
}
