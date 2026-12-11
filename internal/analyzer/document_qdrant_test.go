package analyzer

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestQdrantDocumentStoreAndSearch(t *testing.T) {
	oldAI, oldMetadata := localAIClient, metadataHTTPClient
	t.Cleanup(func() { localAIClient, metadataHTTPClient = oldAI, oldMetadata })
	localAIClient = &http.Client{Transport: usageTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/embed" {
			t.Fatalf("unexpected embedding path %s", req.URL.Path)
		}
		return usageTestResponse(200, `{"embeddings":[[1,0,0]]}`), nil
	})}
	var documentID string
	var created, searched bool
	metadataHTTPClient = http.Client{Transport: usageTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("api-key") != "test-key" || req.URL.Host != "127.0.0.1:6333" {
			t.Fatal("unexpected Qdrant endpoint or request authentication")
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /collections/docs":
			return usageTestResponse(404, "{}"), nil
		case "PUT /collections/docs":
			var input struct {
				Vectors struct {
					Size     int
					Distance string
				}
			}
			if json.NewDecoder(req.Body).Decode(&input) != nil || input.Vectors.Size != 3 || input.Vectors.Distance != "Cosine" {
				t.Fatal("expected collection dimension inferred from embedding")
			}
			created = true
		case "PUT /collections/docs/points":
			var input struct{ Points []qdrantPoint }
			if !created || req.URL.Query().Get("wait") != "true" ||
				json.NewDecoder(req.Body).Decode(&input) != nil || len(input.Points) != 1 {
				t.Fatal("expected acknowledged point write")
			}
			payload := input.Points[0].Payload
			documentID, _ = payload["document_id"].(string)
			if documentID == "" || payload["workspace"] != "workspace-one" || payload["text"] != "Example invoice" {
				t.Fatal("expected scoped document text")
			}
		case "POST /collections/docs/points/query":
			var payload json.RawMessage
			if json.NewDecoder(req.Body).Decode(&payload) != nil {
				t.Fatal("expected query payload")
			}
			for _, value := range []string{"workspace-one", documentID, "nomic-embed-text", `"limit":4`} {
				if !strings.Contains(string(payload), value) {
					t.Fatalf("missing scoped query value %q", value)
				}
			}
			searched = true
			return usageTestResponse(200, `{"status":"ok","result":{"points":[{"payload":{"page":1,"text":"Example invoice"}}]}}`), nil
		default:
			t.Fatalf("unexpected Qdrant request %s %s", req.Method, req.URL.Path)
		}
		return usageTestResponse(200, `{"status":"ok","result":true}`), nil
	})}
	ctx := context.WithValue(t.Context(), workspaceScopeKey{}, workspaceScope{id: "workspace-one"})
	tls := false
	cfg := connection{Host: "127.0.0.1", Database: "docs", Password: "test-key", TLS: &tls}
	id, err := indexQdrantDocument(ctx, cfg, "nomic-embed-text", []documentChunk{{Page: 1, Text: "Example invoice"}}, true)
	if err != nil || id == "" || id != documentID {
		t.Fatalf("index result: %q %v", id, err)
	}
	chunks, err := searchQdrantDocument(ctx, documentQuestion{Config: cfg, ID: id, Model: "nomic-embed-text"}, "What is this?")
	if err != nil || !searched || len(chunks) != 1 || chunks[0].Page != 1 {
		t.Fatalf("search result: %+v %v", chunks, err)
	}
}

func TestQdrantDocumentDestinationRestrictions(t *testing.T) {
	tls := false
	for _, cfg := range []connection{
		{Host: "example.test", Database: "docs", TLS: &tls},
		{Host: "127.0.0.1", Port: "8765", Database: "docs", TLS: &tls},
		{Host: "127.0.0.1", Database: "../other", TLS: &tls},
	} {
		if _, err := qdrantDocumentEndpoint(cfg, true); err == nil {
			t.Errorf("accepted invalid destination %s %s %s", cfg.Host, cfg.Port, cfg.Database)
		}
	}
	if _, err := qdrantDocumentEndpoint(connection{Host: "example.test", Database: "docs", TLS: &tls}, false); err == nil {
		t.Error("allowed an unencrypted remote endpoint")
	}
}
