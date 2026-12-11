package analyzer

import "errors"

var errDuckDBCLI = errors.New("DuckDB CLI is unavailable. Install the official DuckDB CLI and add it to PATH.")
var errDb2ODBC = errors.New("Db2 requires the IBM Db2 ODBC driver and a configured data source on Windows.")

var expandedCatalogConnectors = []connector{
	catalogSQLConnector("sqlserver", "Microsoft SQL Server", "Relational (SQL)", "1433", "dbo"),
	{ID: "oracle", Label: "Oracle Database", Category: "Relational (SQL)", Mode: "metadata",
		Fields: []connectionField{
			catalogField("host", "Host"), {Name: "port", Label: "Port", Type: "number", Default: "2484", Required: true},
			catalogField("database", "Service name"), catalogField("namespace", "Schema owner (usually uppercase)"),
			catalogField("user", "Read-only user"), catalogSecret("Password", true),
			{Name: "tls", Label: "Require verified Oracle TLS", Type: "checkbox", Default: "on"},
		}, inspect: inspectCatalogSQL},
	{ID: "db2", Label: "IBM Db2", Category: "Relational (SQL)", Mode: "metadata",
		Fields: []connectionField{catalogField("path", "IBM Db2 ODBC data source name (Windows)"), catalogField("namespace", "Schema (usually uppercase)"),
			{Name: "user", Label: "Read-only user (optional)"}, catalogSecret("Password", false)}, inspect: inspectCatalogSQL},
	{ID: "dynamodb", Label: "Amazon DynamoDB", Category: "Document / NoSQL", Mode: "metadata",
		Fields: []connectionField{{Name: "namespace", Label: "AWS region", Default: "us-east-1", Required: true},
			{Name: "user", Label: "Local AWS CLI profile (optional)"}}, inspect: inspectDynamoCatalog},
	catalogAPIConnector("firestore", "Firebase Firestore", "Document / NoSQL", "",
		catalogField("database", "Google Cloud project ID"), connectionField{Name: "namespace", Label: "Firestore database ID", Default: "(default)", Required: true},
		catalogSecret("Google OAuth access token", true)),
	cassandraCatalogConnector("cassandra", "Apache Cassandra"),
	cassandraCatalogConnector("scylladb", "ScyllaDB"),
	catalogAPIConnector("hbase", "Apache HBase", "Wide-column", "8080",
		connectionField{Name: "user", Label: "Stargate proxy user (optional)"}, catalogSecret("Proxy password or bearer token (optional)", false)),
	catalogAPIConnector("clickhouse", "ClickHouse", "Search / analytics", "8443",
		connectionField{Name: "database", Label: "Database", Default: "default", Required: true},
		connectionField{Name: "user", Label: "Read-only user", Default: "default", Required: true}, catalogSecret("Password", false)),
	catalogAPIConnector("snowflake", "Snowflake", "Search / analytics", "443",
		catalogField("database", "Database"), catalogField("namespace", "Schema"), catalogField("user", "Warehouse name"), catalogSecret("Snowflake OAuth access token", true)),
	catalogAPIConnector("bigquery", "Google BigQuery", "Search / analytics", "",
		catalogField("database", "Google Cloud project ID"), catalogField("namespace", "Dataset ID"), catalogSecret("Google OAuth access token", true)),
	catalogSQLConnector("redshift", "Amazon Redshift", "Search / analytics", "5439", "public"),
	{ID: "duckdb", Label: "DuckDB", Category: "Search / analytics", Mode: "metadata",
		Fields: []connectionField{catalogField("path", "Local DuckDB database file path")}, inspect: inspectDuckDBCatalog},
	catalogAPIConnector("neo4j", "Neo4j", "Graph", "7473",
		connectionField{Name: "database", Label: "Database", Default: "neo4j", Required: true},
		catalogField("user", "Read-only user"), catalogSecret("Password", true)),
	catalogAPIConnector("arangodb", "ArangoDB", "Graph", "8529",
		connectionField{Name: "database", Label: "Database", Default: "_system", Required: true},
		connectionField{Name: "user", Label: "Read-only user (optional)"}, catalogSecret("Password or bearer token (optional)", false)),
	catalogAPIConnector("influxdb", "InfluxDB", "Time-series", "8086",
		connectionField{Name: "namespace", Label: "Organization (required for OSS v2)"}, catalogSecret("InfluxDB v2 API token", true)),
	catalogAPIConnector("pinecone", "Pinecone", "Vector", "", catalogField("database", "Project label for this workspace"), catalogSecret("Pinecone API key", true)),
	catalogAPIConnector("milvus", "Milvus", "Vector", "19530",
		connectionField{Name: "database", Label: "Database", Default: "default", Required: true}, catalogSecret("Milvus API key or username:password (optional)", false)),
}
