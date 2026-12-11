package analyzer

import "testing"

func TestRunnerAcceptsEveryConnectorFamily(t *testing.T) {
	preset := runnerTarget{Label: "orders", inspection: inspection{Engine: "mariadb"}}
	if err := acceptRunnerTarget(&preset, "query"); err != nil {
		t.Fatal(err)
	}
	if preset.Engine != "mysql" || preset.ConnectorID != "mariadb" {
		t.Fatalf("preset engine %s connector %s", preset.Engine, preset.ConnectorID)
	}
	families := []string{
		"elasticsearch", "opensearch", "neo4j", "arangodb", "cassandra", "scylladb", "hbase",
		"influxdb", "prometheus", "qdrant", "weaviate", "chroma", "pinecone", "milvus", "turbopuffer",
		"couchdb", "couchbase", "dynamodb", "firestore", "clickhouse", "snowflake", "bigquery",
		"sqlserver", "oracle", "db2", "redshift", "duckdb",
	}
	for _, engine := range families {
		item := runnerTarget{Label: engine, inspection: inspection{Engine: engine}}
		if err := acceptRunnerTarget(&item, "health"); err != nil {
			t.Fatalf("%s health: %v", engine, err)
		}
		if err := acceptRunnerTarget(&item, "structure"); err != nil {
			t.Fatalf("%s structure: %v", engine, err)
		}
		if err := acceptRunnerTarget(&item, "compare"); err != nil {
			t.Fatalf("%s compare: %v", engine, err)
		}
		if err := acceptRunnerTarget(&item, "query"); err == nil {
			t.Fatalf("%s query should stay on the SQL engines", engine)
		}
	}
	redis := runnerTarget{Label: "cache", inspection: inspection{Engine: "redis"}}
	if err := acceptRunnerTarget(&redis, "compare"); err == nil {
		t.Fatal("redis compare stays on the key browser")
	}
	if err := acceptRunnerTarget(&redis, "health"); err != nil {
		t.Fatal(err)
	}
	unknown := runnerTarget{Label: "other", inspection: inspection{Engine: "not-a-database"}}
	if err := acceptRunnerTarget(&unknown, "health"); err == nil {
		t.Fatal("unknown engine")
	}
}
