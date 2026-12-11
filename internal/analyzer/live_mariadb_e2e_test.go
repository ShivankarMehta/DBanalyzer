package analyzer

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestLiveMariaDBDocumentHTTP(t *testing.T) {
	port := os.Getenv("ANALYZER_TEST_MARIADB_PORT")
	if port == "" {
		t.Skip("set the disposable MariaDB fixture port to run the live document test")
	}
	t.Setenv("ANALYZER_LOCAL_AI", "1")
	t.Setenv("OLLAMA_MODEL", "qwen2.5-coder:1.5b")
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	server := httptest.NewUnstartedServer(nil)
	_, appPort, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = handler(appPort, state)
	server.Start()
	defer server.Close()
	send := func(path, contentType string, body io.Reader) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", server.URL)
		req.Header.Set("Content-Type", contentType)
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 {
			t.Fatalf("%s returned %d: %s", path, res.StatusCode, data)
		}
		return data
	}
	tls := false
	cfg := connection{Host: "127.0.0.1", Port: port, Database: "fixture", User: "fixture_writer", Password: "fixture-writer-only", TLS: &tls}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	config, _ := json.Marshal(cfg)
	for name, value := range map[string]string{"engine": "mariadb", "config": string(config), "model": "nomic-embed-text", "approve_index_write": "true"} {
		if err := form.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	file, err := form.CreateFormFile("pdf", "warehouse.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(documentFixturePDF("The test warehouse holds 42 steel crates.")); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	upload := send("/document-upload", form.FormDataContentType(), &body)
	var indexed struct {
		ID     string
		Chunks int
	}
	if err := json.Unmarshal(upload, &indexed); err != nil || indexed.ID == "" || indexed.Chunks != 1 {
		t.Fatalf("unexpected upload: %s", upload)
	}
	question, _ := json.Marshal(askRequest{Mode: "document", Document: &documentQuestion{
		Config: cfg, Engine: "mariadb", ID: indexed.ID, Model: "nomic-embed-text", Question: "How many steel crates does the test warehouse hold?",
	}})
	answer := send("/ask", "application/json", bytes.NewReader(question))
	var result struct {
		Answer   string
		Excerpts []documentChunk
	}
	if err := json.Unmarshal(answer, &result); err != nil || len(result.Excerpts) != 1 || result.Excerpts[0].Page != 1 ||
		!strings.Contains(result.Excerpts[0].Text, "42 steel crates") || !strings.Contains(result.Answer, "42") {
		t.Fatalf("expected a grounded answer with page evidence: %s", answer)
	}
}
