package analyzer

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPMetadataConnectors(t *testing.T) {
	fixtures := []struct{ engine, path, body, name, kind string }{
		{"couchdb", "/_all_dbs", `["orders"]`, "orders", "database"},
		{"couchbase", "/pools/default/buckets", `[{"name":"orders"}]`, "orders", "bucket"},
		{"elasticsearch", "/_cat/indices", `[{"index":"orders","health":"green","status":"open"}]`, "orders", "search index"},
		{"opensearch", "/_cat/indices", `[{"index":"orders","health":"yellow","status":"open"}]`, "orders", "search index"},
		{"qdrant", "/collections", `{"result":{"collections":[{"name":"orders"}]}}`, "orders", "vector collection"},
		{"weaviate", "/v1/schema", `{"classes":[{"class":"Orders"}]}`, "Orders", "vector collection"},
		{"chroma", "/api/v2/tenants/example-tenant/databases/example-db/collections", `[{"name":"example-collection"}]`, "example-collection", "vector collection"},
		{"turbopuffer", "/v1/namespaces", `{"namespaces":[{"id":"example-namespace"}]}`, "example-namespace", "vector namespace"},
		{"prometheus", "/api/v1/label/__name__/values", `{"status":"success","data":["up"]}`, "up", "metric"},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.engine, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != fixture.path {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				switch fixture.engine {
				case "chroma":
					if r.Header.Get("x-chroma-token") != "test-token" || r.URL.Query().Get("limit") != "500" {
						t.Error("missing Chroma token or response limit")
					}
				case "turbopuffer":
					if r.Header.Get("Authorization") != "Bearer test-token" || r.URL.Query().Get("page_size") != "500" {
						t.Error("missing Turbopuffer token or response limit")
					}
				}
				_, _ = io.WriteString(w, fixture.body)
			}))
			defer server.Close()
			host, port, err := net.SplitHostPort(server.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			tls := false
			request := inspection{Engine: fixture.engine, Config: connection{Host: host, Port: port, TLS: &tls}}
			if fixture.engine == "chroma" || fixture.engine == "turbopuffer" {
				request.Config.Namespace = "example-tenant"
				request.Config.Database = "example-db"
				request.Config.Password = "test-token"
			}
			meta, err := inspect(t.Context(), request)
			if err != nil || len(meta.Objects) != 1 || meta.Objects[0].Name != fixture.name || meta.Objects[0].Kind != fixture.kind {
				t.Fatalf("inspect = %+v, %v", meta, err)
			}
		})
	}
}
