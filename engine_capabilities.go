package main

import "strings"

// engineCapability describes AI4DB / DB4AI maturity for one connector/engine id.
type engineCapability struct {
	ID               string   `json:"id"`
	Label            string   `json:"label,omitempty"`
	Family           string   `json:"family"`
	Dialect          string   `json:"dialect,omitempty"`
	QueryLanguage    string   `json:"query_language"`
	Maturity         string   `json:"maturity"`
	MaturityLabel    string   `json:"maturity_label"`
	AutonomousOps    string   `json:"autonomous_ops"`
	NLAnalytics      string   `json:"nl_analytics"`
	Retrieval        string   `json:"retrieval"`
	HybridSQL        bool     `json:"hybrid_sql"`
	Glossary         bool     `json:"glossary"`
	Grounding        bool     `json:"grounding"`
	Export           bool     `json:"export"`
	ConfirmWrites    bool     `json:"confirm_writes"`
	Explain          string   `json:"explain"`
	Notes            string   `json:"notes,omitempty"`
	DegradedFeatures []string `json:"degraded_features,omitempty"`
}

type engineCapabilitySpec struct {
	family        string
	dialect       string
	queryLanguage string
	maturity      string
	autonomous    string
	nl            string
	retrieval     string
	hybridSQL     bool
	explain       string
	notes         string
	degraded      []string
}

func maturityLabel(id string) string {
	switch id {
	case "full":
		return "Full AI"
	case "dialect":
		return "Dialect AI"
	case "heuristic":
		return "Heuristic AI"
	case "metadata":
		return "Metadata AI"
	case "preview":
		return "Preview AI"
	case "degraded":
		return "Degraded AI"
	default:
		return "Preview AI"
	}
}

func withDefaults(spec engineCapabilitySpec) engineCapabilitySpec {
	if spec.family == "" {
		spec.family = "other"
	}
	if spec.queryLanguage == "" {
		spec.queryLanguage = "metadata"
	}
	if spec.maturity == "" {
		spec.maturity = "preview"
	}
	if spec.autonomous == "" {
		spec.autonomous = "degraded"
	}
	if spec.nl == "" {
		spec.nl = "degraded"
	}
	if spec.retrieval == "" {
		spec.retrieval = "schema-only"
	}
	if spec.explain == "" {
		spec.explain = "unavailable"
	}
	return spec
}

func engineCapabilityFor(engine string) engineCapability {
	id := strings.ToLower(strings.TrimSpace(engine))
	if id == "" {
		id = "unknown"
	}
	label := id
	for _, c := range connectors {
		if c.ID == id {
			label = c.Label
			break
		}
		if c.Driver != "" && (c.ID == id || c.Driver == id) && label == id {
			label = c.Label
		}
	}
	spec := withDefaults(lookupEngineCapabilitySpec(id))
	cap := engineCapability{
		ID: id, Label: label, Family: spec.family, Dialect: spec.dialect,
		QueryLanguage: spec.queryLanguage, Maturity: spec.maturity, MaturityLabel: maturityLabel(spec.maturity),
		AutonomousOps: spec.autonomous, NLAnalytics: spec.nl, Retrieval: spec.retrieval,
		HybridSQL: spec.hybridSQL, Glossary: true, Grounding: true, Export: true, ConfirmWrites: true,
		Explain: spec.explain, Notes: spec.notes, DegradedFeatures: append([]string{}, spec.degraded...),
	}
	if cap.Dialect == "" && cap.QueryLanguage == "sql" {
		cap.Dialect = id
	}
	return cap
}

func lookupEngineCapabilitySpec(id string) engineCapabilitySpec {
	switch id {
	// Demos + fully exercised SQL / Mongo
	case "demo", "demo-mysql":
		return engineCapabilitySpec{
			family: "demo", dialect: "mysql", queryLanguage: "sql", maturity: "full",
			autonomous: "full", nl: "full", retrieval: "full", hybridSQL: true, explain: "full",
			notes: "Built-in demo catalog; MySQL-flavored NL and InnoDB-style knob advice.",
		}
	case "demo-postgresql":
		return engineCapabilitySpec{
			family: "demo", dialect: "postgresql", queryLanguage: "sql", maturity: "full",
			autonomous: "full", nl: "full", retrieval: "full", hybridSQL: true, explain: "full",
			notes: "Built-in demo catalog; PostgreSQL-flavored NL and Postgres knob advice.",
		}
	case "demo-mongodb":
		return engineCapabilitySpec{
			family: "demo", dialect: "mongodb", queryLanguage: "mongodb", maturity: "full",
			autonomous: "heuristic", nl: "full", retrieval: "full", hybridSQL: false, explain: "soft-skip",
			notes: "Document demo; mongosh plans with WiredTiger heuristic ops advice.",
			degraded: []string{"sql-hybrid-lane"},
		}
	case "sqlite":
		return engineCapabilitySpec{
			family: "sql", dialect: "sqlite", queryLanguage: "sql", maturity: "full",
			autonomous: "full", nl: "full", retrieval: "full", hybridSQL: true, explain: "full",
		}
	case "mysql":
		return engineCapabilitySpec{
			family: "sql", dialect: "mysql", queryLanguage: "sql", maturity: "full",
			autonomous: "full", nl: "full", retrieval: "full", hybridSQL: true, explain: "full",
		}
	case "postgresql", "postgres":
		return engineCapabilitySpec{
			family: "sql", dialect: "postgresql", queryLanguage: "sql", maturity: "full",
			autonomous: "full", nl: "full", retrieval: "full", hybridSQL: true, explain: "full",
		}
	case "mongodb":
		return engineCapabilitySpec{
			family: "document", dialect: "mongodb", queryLanguage: "mongodb", maturity: "full",
			autonomous: "heuristic", nl: "full", retrieval: "full", hybridSQL: false, explain: "soft-skip",
			notes: "NL emits mongosh; autonomous ops use WiredTiger heuristics; SQL hybrid lane off.",
			degraded: []string{"sql-hybrid-lane", "sql-explain"},
		}

	// Compatible SQL presets (driver-backed)
	case "mariadb", "tidb":
		return engineCapabilitySpec{
			family: "sql", dialect: "mysql", queryLanguage: "sql", maturity: "dialect",
			autonomous: "full", nl: "full", retrieval: "full", hybridSQL: true, explain: "full",
			notes: "Uses the MySQL protocol preset; verify dialect-specific features on your deployment.",
		}
	case "cockroachdb", "yugabytedb", "timescaledb", "pgvector":
		return engineCapabilitySpec{
			family: "sql", dialect: "postgresql", queryLanguage: "sql", maturity: "dialect",
			autonomous: "full", nl: "full", retrieval: "full", hybridSQL: true, explain: "full",
			notes: "Uses the PostgreSQL protocol preset; product-specific knobs may differ.",
		}

	// Hardened / metadata SQL dialects with adapters
	case "sqlserver", "mssql":
		return engineCapabilitySpec{
			family: "sql", dialect: "sqlserver", queryLanguage: "sql", maturity: "dialect",
			autonomous: "heuristic", nl: "dialect", retrieval: "full", hybridSQL: true, explain: "soft-skip",
			notes: "T-SQL dialect adapter; EXPLAIN soft-skipped; knob advice is heuristic.",
			degraded: []string{"live-explain"},
		}
	case "oracle":
		return engineCapabilitySpec{
			family: "sql", dialect: "oracle", queryLanguage: "sql", maturity: "dialect",
			autonomous: "heuristic", nl: "dialect", retrieval: "schema-only", hybridSQL: true, explain: "soft-skip",
			notes: "Oracle FETCH FIRST dialect + heuristic SGA/PGA knobs; catalog mode is metadata.",
			degraded: []string{"live-explain", "live-samples"},
		}
	case "bigquery":
		return engineCapabilitySpec{
			family: "analytics", dialect: "bigquery", queryLanguage: "sql", maturity: "dialect",
			autonomous: "heuristic", nl: "dialect", retrieval: "schema-only", hybridSQL: true, explain: "soft-skip",
			notes: "BigQuery standard SQL adapter; slot/cost advice is heuristic.",
			degraded: []string{"live-explain", "live-samples"},
		}
	case "snowflake":
		return engineCapabilitySpec{
			family: "analytics", dialect: "snowflake", queryLanguage: "sql", maturity: "dialect",
			autonomous: "heuristic", nl: "dialect", retrieval: "schema-only", hybridSQL: true, explain: "soft-skip",
			notes: "Snowflake SQL adapter; warehouse sizing advice is heuristic.",
			degraded: []string{"live-explain", "live-samples"},
		}
	case "redshift":
		return engineCapabilitySpec{
			family: "analytics", dialect: "postgresql", queryLanguage: "sql", maturity: "dialect",
			autonomous: "heuristic", nl: "dialect", retrieval: "schema-only", hybridSQL: true, explain: "soft-skip",
			notes: "Redshift uses PostgreSQL-like SQL with distribution/sort-key heuristics.",
			degraded: []string{"live-explain", "live-samples"},
		}
	case "clickhouse":
		return engineCapabilitySpec{
			family: "analytics", dialect: "clickhouse", queryLanguage: "sql", maturity: "dialect",
			autonomous: "heuristic", nl: "dialect", retrieval: "schema-only", hybridSQL: true, explain: "soft-skip",
			notes: "ClickHouse SQL-ish dialect; MergeTree knob heuristics; execution may be metadata-only.",
			degraded: []string{"live-explain", "live-samples", "execute"},
		}
	case "duckdb":
		return engineCapabilitySpec{
			family: "analytics", dialect: "duckdb", queryLanguage: "sql", maturity: "dialect",
			autonomous: "heuristic", nl: "dialect", retrieval: "schema-only", hybridSQL: true, explain: "soft-skip",
			notes: "DuckDB SQL (Postgres-like); local file catalog via CLI when available.",
			degraded: []string{"live-explain"},
		}
	case "db2":
		return engineCapabilitySpec{
			family: "sql", dialect: "db2", queryLanguage: "sql", maturity: "metadata",
			autonomous: "heuristic", nl: "degraded", retrieval: "schema-only", hybridSQL: true, explain: "unavailable",
			notes: "Db2 ODBC metadata catalog; NL degrades to schema-link + glossary without live execute.",
			degraded: []string{"execute", "live-explain", "live-samples"},
		}

	// Key-value
	case "redis", "valkey":
		return engineCapabilitySpec{
			family: "keyvalue", dialect: "", queryLanguage: "redis", maturity: "heuristic",
			autonomous: "heuristic", nl: "degraded", retrieval: "schema-only", hybridSQL: false, explain: "unavailable",
			notes: "Keyspace metadata + maxmemory/eviction heuristics; NL is catalog Q&A only (no SQL).",
			degraded: []string{"sql", "sql-hybrid-lane", "execute", "live-explain"},
		}

	// Document / NoSQL (non-Mongo)
	case "couchdb", "couchbase", "firestore", "dynamodb":
		return engineCapabilitySpec{
			family: "document", dialect: "", queryLanguage: "metadata", maturity: "metadata",
			autonomous: "degraded", nl: "degraded", retrieval: "schema-only", hybridSQL: false, explain: "unavailable",
			notes: "Document/NoSQL metadata browse; AI grounding uses object names without SQL execution.",
			degraded: []string{"sql", "sql-hybrid-lane", "execute", "knob-deep", "index-ddl"},
		}

	// Wide-column
	case "cassandra", "scylladb", "hbase":
		return engineCapabilitySpec{
			family: "widecolumn", dialect: "cql", queryLanguage: "cql", maturity: "metadata",
			autonomous: "heuristic", nl: "degraded", retrieval: "schema-only", hybridSQL: false, explain: "unavailable",
			notes: "Wide-column catalog; compaction/cache heuristics; NL degrades without live CQL execute.",
			degraded: []string{"sql", "sql-hybrid-lane", "execute", "live-explain"},
		}

	// Search / analytics engines without full SQL loop
	case "elasticsearch", "opensearch":
		return engineCapabilitySpec{
			family: "search", dialect: "", queryLanguage: "dsl", maturity: "metadata",
			autonomous: "heuristic", nl: "degraded", retrieval: "schema-only", hybridSQL: false, explain: "unavailable",
			notes: "Index metadata + shard/refresh heuristics; NL answers from catalog, not Query DSL execute.",
			degraded: []string{"sql", "sql-hybrid-lane", "execute"},
		}

	// Graph
	case "neo4j":
		return engineCapabilitySpec{
			family: "graph", dialect: "cypher", queryLanguage: "cypher", maturity: "metadata",
			autonomous: "heuristic", nl: "degraded", retrieval: "schema-only", hybridSQL: false, explain: "unavailable",
			notes: "Graph catalog; memory/page-cache heuristics; Cypher execute not wired into NL loop.",
			degraded: []string{"sql", "sql-hybrid-lane", "execute"},
		}
	case "arangodb":
		return engineCapabilitySpec{
			family: "graph", dialect: "aql", queryLanguage: "aql", maturity: "metadata",
			autonomous: "heuristic", nl: "degraded", retrieval: "schema-only", hybridSQL: false, explain: "unavailable",
			notes: "ArangoDB metadata; AQL execute not wired into NL loop.",
			degraded: []string{"sql", "sql-hybrid-lane", "execute"},
		}

	// Time-series
	case "influxdb":
		return engineCapabilitySpec{
			family: "timeseries", dialect: "flux", queryLanguage: "flux", maturity: "metadata",
			autonomous: "heuristic", nl: "degraded", retrieval: "schema-only", hybridSQL: false, explain: "unavailable",
			notes: "Bucket/measurement metadata; retention heuristics; Flux execute not in NL loop.",
			degraded: []string{"sql", "sql-hybrid-lane", "execute"},
		}
	case "prometheus":
		return engineCapabilitySpec{
			family: "timeseries", dialect: "promql", queryLanguage: "promql", maturity: "preview",
			autonomous: "degraded", nl: "degraded", retrieval: "schema-only", hybridSQL: false, explain: "unavailable",
			notes: "Prometheus metadata preview; PromQL execute not wired.",
			degraded: []string{"sql", "sql-hybrid-lane", "execute", "knob-deep"},
		}

	// Vector stores
	case "qdrant", "weaviate", "chroma", "pinecone", "milvus", "turbopuffer":
		maturity := "metadata"
		if id == "chroma" || id == "turbopuffer" || id == "pinecone" || id == "milvus" {
			maturity = "preview"
		}
		return engineCapabilitySpec{
			family: "vector", dialect: "", queryLanguage: "metadata", maturity: maturity,
			autonomous: "degraded", nl: "degraded", retrieval: "schema-only", hybridSQL: false, explain: "unavailable",
			notes: "Vector catalog; prefer managed Retrieval AI embeddings; NL is schema/glossary only.",
			degraded: []string{"sql", "sql-hybrid-lane", "execute", "knob-deep", "index-ddl"},
		}

	default:
		return engineCapabilitySpec{
			family: "other", queryLanguage: "metadata", maturity: "preview",
			autonomous: "degraded", nl: "degraded", retrieval: "schema-only", hybridSQL: false, explain: "unavailable",
			notes: "Unknown or preview connector; AI features degrade to schema grounding + glossary.",
			degraded: []string{"sql", "execute", "knob-deep"},
		}
	}
}

func resolveEngineID(cat catalog, fallback string) string {
	if cat.ConnectorID != "" {
		return cat.ConnectorID
	}
	if cat.DemoID != "" {
		return cat.DemoID
	}
	if cat.Engine != "" {
		return cat.Engine
	}
	return fallback
}

func (c engineCapability) supportsSQLExecute() bool {
	switch c.NLAnalytics {
	case "full", "dialect":
		return c.QueryLanguage == "sql" || c.QueryLanguage == "mongodb"
	default:
		return false
	}
}

func (c engineCapability) degradeSummary(feature string) string {
	label := c.MaturityLabel
	if c.Notes != "" {
		return label + " · " + feature + ": " + c.Notes
	}
	return label + " · " + feature + " runs in degraded mode for " + c.ID
}

func allConnectorEngineIDs() []string {
	out := make([]string, 0, len(connectors))
	for _, c := range connectors {
		out = append(out, c.ID)
	}
	return out
}

func enrichConnectorAI(c connector) connector {
	cap := engineCapabilityFor(c.ID)
	// Mode already encodes inspect maturity; AI fields travel via separate API payloads.
	_ = cap
	return c
}
