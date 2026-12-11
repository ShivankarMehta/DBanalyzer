package analyzer

import (
	"context"
	"errors"
)

type connectionField struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Type     string `json:"type,omitempty"`
	Default  string `json:"default,omitempty"`
	Required bool   `json:"required,omitempty"`
}

type connector struct {
	ID       string            `json:"id"`
	Label    string            `json:"label"`
	Fields   []connectionField `json:"fields,omitempty"`
	Demo     bool              `json:"demo,omitempty"`
	Driver   string            `json:"driver,omitempty"`
	Mode     string            `json:"mode,omitempty"`
	Category string            `json:"category,omitempty"`
	AI       *engineCapability `json:"ai,omitempty"`
	inspect  func(context.Context, inspection) (string, []object, error)
}

func connectorsWithAI(items []connector) []connector {
	out := make([]connector, len(items))
	for i, item := range items {
		cap := engineCapabilityFor(item.ID)
		copyItem := item
		copyItem.AI = &cap
		out[i] = copyItem
	}
	return out
}

func compatibleSQL(id, label, driver, port string) connector {
	fields := relationalFields(port)
	if driver == "postgresql" {
		fields = relationalFields(port, connectionField{Name: "namespace", Label: "Schema", Default: "public", Required: true})
	}
	category := "Relational (SQL)"
	switch id {
	case "timescaledb":
		category = "Time-series"
	case "pgvector":
		category = "Vector"
	}
	return connector{ID: id, Label: label, Driver: driver, Mode: "compatible", Category: category, Fields: fields, inspect: inspectRelational}
}

func relationalFields(port string, extra ...connectionField) []connectionField {
	fields := []connectionField{
		{Name: "host", Label: "Host", Required: true},
		{Name: "port", Label: "Port", Type: "number", Default: port, Required: true},
		{Name: "database", Label: "Database", Required: true},
	}
	fields = append(fields, extra...)
	return append(fields,
		connectionField{Name: "user", Label: "Read-only user", Required: true},
		connectionField{Name: "password", Label: "Password", Type: "password"},
		connectionField{Name: "tls", Label: "Require verified TLS", Type: "checkbox", Default: "on"},
	)
}

func inspectRelational(ctx context.Context, request inspection) (string, []object, error) {
	objects, err := inspectSQL(ctx, request)
	return request.Config.Database, objects, err
}

var connectors = append([]connector{
	{ID: "demo", Label: demos["demo"].Label, Demo: true, inspect: inspectSQLite},
	{ID: "demo-mysql", Label: demos["demo-mysql"].Label, Demo: true, inspect: inspectSQLite},
	{ID: "demo-postgresql", Label: demos["demo-postgresql"].Label, Demo: true, inspect: inspectSQLite},
	{ID: "demo-mongodb", Label: demos["demo-mongodb"].Label, Demo: true, inspect: inspectDemoDocuments},
	{ID: "sqlite", Label: "SQLite", Category: "Relational (SQL)", Fields: []connectionField{{Name: "path", Label: "SQLite file path", Required: true}}, inspect: inspectSQLite},
	{ID: "redis", Label: "Redis", Category: "Key-value", Fields: keyspaceFields(), inspect: inspectKeyspace},
	{ID: "valkey", Label: "Valkey", Category: "Key-value", Fields: keyspaceFields(), inspect: inspectKeyspace},
	{ID: "mysql", Label: "MySQL", Category: "Relational (SQL)", Fields: relationalFields("3306"), inspect: inspectRelational},
	{ID: "postgresql", Label: "PostgreSQL", Category: "Relational (SQL)", Fields: relationalFields("5432", connectionField{Name: "namespace", Label: "Schema", Default: "public", Required: true}), inspect: inspectRelational},
	compatibleSQL("mariadb", "MariaDB", "mysql", "3306"),
	compatibleSQL("tidb", "TiDB", "mysql", "4000"),
	compatibleSQL("cockroachdb", "CockroachDB", "postgresql", "26257"),
	compatibleSQL("yugabytedb", "YugabyteDB (YSQL)", "postgresql", "5433"),
	compatibleSQL("timescaledb", "TimescaleDB (PostgreSQL)", "postgresql", "5432"),
	compatibleSQL("pgvector", "pgvector (PostgreSQL)", "postgresql", "5432"),
	httpMetadataConnector("couchdb", "CouchDB", "Document / NoSQL"),
	httpMetadataConnector("couchbase", "Couchbase", "Document / NoSQL"),
	httpMetadataConnector("elasticsearch", "Elasticsearch", "Search / analytics"),
	httpMetadataConnector("opensearch", "OpenSearch", "Search / analytics"),
	httpMetadataConnector("qdrant", "Qdrant", "Vector"),
	httpMetadataConnector("weaviate", "Weaviate", "Vector"),
	httpMetadataConnector("chroma", "Chroma", "Vector"),
	httpMetadataConnector("turbopuffer", "Turbopuffer", "Vector"),
	httpMetadataConnector("prometheus", "Prometheus", "Time-series"),
	{ID: "mongodb", Label: "MongoDB", Category: "Document / NoSQL", Fields: []connectionField{
		{Name: "uri", Label: "Read-only MongoDB connection URI", Type: "password", Required: true},
		{Name: "database", Label: "Database", Required: true},
		{Name: "sample", Label: "Infer fields from up to 20 documents per collection", Type: "checkbox"},
	}, inspect: func(ctx context.Context, request inspection) (string, []object, error) {
		objects, err := inspectMongo(ctx, request.Config)
		return request.Config.Database, objects, err
	}},
}, expandedCatalogConnectors...)

func inspect(ctx context.Context, request inspection) (catalog, error) {
	if fixture, ok := scaleFixtures[request.Engine]; ok {
		return inspectScaleFixture(ctx, request.Engine, fixture)
	}
	selection := request.Engine
	if request.ConnectorID != "" {
		selection = request.ConnectorID
	}
	for _, engine := range connectors {
		if engine.ID != selection {
			continue
		}
		if engine.Driver != "" {
			if request.Engine != engine.Driver {
				return catalog{}, errors.New("choose the matching SQL protocol for this connection preset")
			}
		} else if request.Engine != engine.ID {
			return catalog{}, errors.New("choose the matching database connector")
		}
		database, objects, err := engine.inspect(ctx, request)
		if err != nil {
			if errors.Is(err, errDuckDBCLI) || errors.Is(err, errDb2ODBC) {
				return catalog{}, err
			}
			return catalog{}, errors.New("could not inspect the database; check connection settings and read permissions")
		}
		result := catalog{Engine: engine.ID, Database: database, Objects: objects}
		if engine.Driver != "" {
			result.Engine = engine.Driver
			result.ConnectorID = engine.ID
		}
		if demo, ok := demos[engine.ID]; ok {
			result.DemoID = engine.ID
			result.Engine = "sqlite"
			if engine.ID == "demo-mongodb" {
				result.Engine = "mongodb"
			}
			result.Demo = &demo
		}
		return result, nil
	}
	return catalog{}, errors.New("choose a supported database engine")
}
