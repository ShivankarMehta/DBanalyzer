package analyzer

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type catalogFixtureTransport func(*http.Request) (*http.Response, error)

func (transport catalogFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func TestExpandedAPIConnectors(t *testing.T) {
	tlsOff := false
	samples := []struct {
		id, method, host, path, secretHeader, secretValue, payload, kind string
		status                                                           int
	}{
		{"bigquery", "GET", "bigquery.googleapis.com", "/bigquery/v2/projects/test/datasets/schema/tables", "Authorization", "Bearer fixture", `{"tables":[{"tableReference":{"tableId":"example"},"type":"TABLE"}]}`, "table", 200},
		{"firestore", "POST", "firestore.googleapis.com", "/v1/projects/test/databases/schema/documents:listCollectionIds", "Authorization", "Bearer fixture", `{"collectionIds":["example"]}`, "collection", 200},
		{"hbase", "GET", "127.0.0.1", "/", "Authorization", "Bearer fixture", `{"table":[{"name":"example"}]}`, "table", 200},
		{"clickhouse", "GET", "127.0.0.1", "/", "", "", `{"data":[{"name":"example","engine":"MergeTree"}]}`, "table", 200},
		{"snowflake", "POST", "test.snowflakecomputing.com", "/api/v2/statements", "X-Snowflake-Authorization-Token-Type", "OAUTH", `{"resultSetMetaData":{},"data":[["example","VIEW"]]}`, "view", 200},
		{"neo4j", "POST", "127.0.0.1", "/db/test/query/v2", "Authorization", "Bearer fixture", `{"data":{"fields":["label"],"values":[["example"]]}}`, "node label", 202},
		{"arangodb", "GET", "127.0.0.1", "/_db/test/_api/collection", "Authorization", "Bearer fixture", `{"error":false,"result":[{"name":"example"}]}`, "collection", 200},
		{"influxdb", "GET", "127.0.0.1", "/api/v2/buckets", "Authorization", "Token fixture", `{"buckets":[{"name":"example"}]}`, "bucket", 200},
		{"pinecone", "GET", "api.pinecone.io", "/indexes", "Api-Key", "fixture", `{"indexes":[{"name":"example"}]}`, "vector index", 200},
		{"milvus", "POST", "127.0.0.1", "/v2/vectordb/collections/list", "Authorization", "Bearer fixture", `{"code":0,"data":["example"]}`, "vector collection", 200},
	}
	original := metadataHTTPClient.Transport
	t.Cleanup(func() { metadataHTTPClient.Transport = original })
	for _, sample := range samples {
		t.Run(sample.id, func(t *testing.T) {
			metadataHTTPClient.Transport = catalogFixtureTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != sample.method || r.URL.Hostname() != sample.host || r.URL.Path != sample.path {
					t.Fatalf("unexpected metadata request: %s %s", r.Method, r.URL)
				}
				if sample.secretHeader != "" && r.Header.Get(sample.secretHeader) != sample.secretValue {
					t.Fatal("expected authentication header")
				}
				if sample.id == "clickhouse" && (!strings.Contains(r.URL.Query().Get("query"), "FROM system.tables") || r.URL.Query().Get("readonly") != "1") {
					t.Fatal("metadata SQL is missing its read-only scope")
				}
				if sample.id == "pinecone" && r.Header.Get("X-Pinecone-API-Version") == "" {
					t.Fatal("Pinecone requires an API version header")
				}
				return &http.Response{StatusCode: sample.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(sample.payload))}, nil
			})
			settings := connection{Host: "127.0.0.1", Port: "8080", TLS: &tlsOff, Database: "test", Namespace: "schema", Password: "fixture"}
			if sample.id == "snowflake" {
				settings.Host, settings.Port, settings.TLS = "test.snowflakecomputing.com", "443", nil
			}
			result, err := inspect(context.Background(), inspection{Engine: sample.id, Config: settings})
			if err != nil || len(result.Objects) != 1 || result.Objects[0].Name != "example" || result.Objects[0].Kind != sample.kind {
				t.Fatalf("catalog result = %+v, %v", result, err)
			}
		})
	}
}

func TestDynamoCatalogPagination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("X-Amz-Target") != "DynamoDB_20120810.ListTables" ||
			!strings.Contains(r.Header.Get("Authorization"), "/us-east-1/dynamodb/aws4_request") {
			t.Error("DynamoDB request was not signed and scoped to ListTables")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		if strings.Contains(string(body), "ExclusiveStartTableName") {
			_, _ = io.WriteString(w, `{"TableNames":["second"]}`)
		} else {
			_, _ = io.WriteString(w, `{"TableNames":["first"],"LastEvaluatedTableName":"first"}`)
		}
	}))
	defer server.Close()
	t.Setenv("AWS_ACCESS_KEY_ID", "test-fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test-fixture-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_ENDPOINT_URL_DYNAMODB", server.URL)
	t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "false")
	result, err := inspect(context.Background(), inspection{Engine: "dynamodb", Config: connection{Namespace: "us-east-1"}})
	if err != nil || len(result.Objects) != 2 || result.Objects[0].Name != "first" || result.Objects[1].Name != "second" {
		t.Fatalf("DynamoDB catalog = %+v, %v", result, err)
	}
}

func TestExpandedCatalogSourceIDs(t *testing.T) {
	for _, engine := range []string{"duckdb", "db2"} {
		first := sourceIdentity(inspection{Engine: engine, Config: connection{Path: "first"}})
		second := sourceIdentity(inspection{Engine: engine, Config: connection{Path: "second"}})
		if first == second {
			t.Fatalf("%s file or DSN was omitted from source identity", engine)
		}
	}
	if _, err := decodeCatalogAPI("milvus", []byte(`{"code":1,"message":"failed"}`)); err == nil {
		t.Fatal("Milvus error shown as an empty catalog")
	}
	if _, err := decodeCatalogAPI("neo4j", []byte(`{"errors":[{"message":"failed"}]}`)); err == nil {
		t.Fatal("Neo4j error shown as an empty catalog")
	}
}
