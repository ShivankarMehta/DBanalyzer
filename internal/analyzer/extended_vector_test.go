package analyzer

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestExtendedVectorQueries(t *testing.T) {
	input := relationalVectorRequest{
		inspection: inspection{Config: connection{Database: "shop-project", Namespace: "catalog"}},
		Table:      "products", Key: "id", Text: "description", Vector: "embedding",
		Keyword: "red shoes", Filter: "category", Value: "footwear",
	}
	for _, example := range []struct {
		engine string
		want   []string
	}{
		{"sqlserver", []string{"TOP (20)", "[catalog].[products]", "CAST(@p1 AS VECTOR(3))", "= @p3"}},
		{"oracle", []string{`"catalog"."products"`, "TO_VECTOR(:1)", "= :3", "FETCH FIRST 20 ROWS ONLY"}},
		{"bigquery", []string{"shop-project.catalog.products", "COSINE_DISTANCE", "@embedding", "= @filter", "LIMIT 20"}},
	} {
		t.Run(example.engine, func(t *testing.T) {
			input.Engine = example.engine
			var query string
			if input.Engine == "bigquery" {
				var err error
				query, err = bigQueryVectorSQL(input)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				query = extendedVectorSQL(input, 3)
			}
			for _, want := range example.want {
				if !strings.Contains(query, want) {
					t.Errorf("missing %q in %s", want, query)
				}
			}
			if strings.Contains(query, input.Keyword) || strings.Contains(query, input.Value) {
				t.Error("search values must use query parameters")
			}
		})
	}
	input.Text = "invalid.field"
	if _, err := bigQueryVectorSQL(input); err == nil {
		t.Error("expected invalid BigQuery identifier to be rejected")
	}
}

func TestMongoHybridPipeline(t *testing.T) {
	input := relationalVectorRequest{Index: "products_index", Vector: "embedding",
		Text: "description", Keyword: "$price", Filter: "category", Value: "footwear"}
	payload, err := bson.MarshalExtJSON(bson.M{"pipeline": mongoHybridPipeline(input, []float32{1, 0, 0})}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"$vectorSearch":{"index":"products_index"`, `"limit":100`, `"$eq":"footwear"`,
		`"$literal":"$price"`, `"$limit":20`,
	} {
		if !strings.Contains(string(payload), want) {
			t.Errorf("missing %q in %s", want, payload)
		}
	}
}

func TestBigQueryHybridVectorPollsJob(t *testing.T) {
	originalAI, originalCatalog := localAIClient, metadataHTTPClient
	t.Cleanup(func() { localAIClient, metadataHTTPClient = originalAI, originalCatalog })
	localAIClient = &http.Client{Transport: usageTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/embed" {
			t.Errorf("unexpected Ollama request %s", req.URL.Path)
		}
		return usageTestResponse(200, `{"embeddings":[[1,0,0]]}`), nil
	})}
	const endpoint = "/bigquery/v2/projects/shop-project/queries"
	requests := 0
	metadataHTTPClient = http.Client{Transport: usageTestTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.URL.Host != "bigquery.googleapis.com" || req.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("wrong BigQuery endpoint or authentication")
		}
		if requests == 1 {
			if req.Method != http.MethodPost || req.URL.Path != endpoint {
				t.Errorf("unexpected query request %s %s", req.Method, req.URL.Path)
			}
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Error(err)
			}
			for _, want := range []string{`"useLegacySql":false`, `"maximumBytesBilled":"1073741824"`, `"type":"FLOAT64"`, `"name":"filter"`} {
				if !strings.Contains(string(body), want) {
					t.Errorf("missing %q in BigQuery request", want)
				}
			}
			return usageTestResponse(200, `{"jobComplete":false,"jobReference":{"jobId":"job_123","location":"us-east1"}}`), nil
		}
		if req.Method != http.MethodGet || req.URL.Path != endpoint+"/job_123" || req.URL.Query().Get("location") != "us-east1" {
			t.Errorf("unexpected polling request %s %s", req.Method, req.URL)
		}
		return usageTestResponse(200, `{"jobComplete":true,"rows":[{"f":[{"v":"42"},{"v":"Red shoes"},{"v":"0.15"},{"v":"true"}]}]}`), nil
	})}
	result, err := bigQueryHybridVector(t.Context(), relationalVectorRequest{
		inspection: inspection{Engine: "bigquery", Config: connection{Database: "shop-project", Namespace: "catalog", Password: "test-token"}},
		Table:      "products", Key: "id", Text: "description", Vector: "embedding", Filter: "category", Value: "footwear",
		Model: "nomic-embed-text", Query: "red shoes",
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, ok := result["rows"].([][]any)
	if requests != 2 || !ok || len(rows) != 1 || rows[0][0] != "42" {
		t.Fatalf("unexpected result after %d requests: %v", requests, result)
	}
}
