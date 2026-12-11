package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestSQLiteFileInspection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store #1.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE parent (id INTEGER PRIMARY KEY);
		CREATE TABLE child (parent_id INTEGER REFERENCES parent(id));
		CREATE INDEX child_parent ON child(parent_id);`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	result, err := inspect(context.Background(), inspection{Engine: "sqlite", Config: connection{Path: path}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Database != "store #1.sqlite" || len(result.Objects) != 2 {
		t.Fatalf("unexpected catalog: %+v", result)
	}
	child := result.Objects[0]
	if child.Name != "child" || len(child.References) != 1 || len(child.Indexes) != 1 {
		t.Fatalf("missing relationship or index: %+v", child)
	}
}

func TestHTTPDemoAndOrigin(t *testing.T) {
	const origin = "http://127.0.0.1:8765"
	h := handler("8765")
	entry := httptest.NewRecorder()
	h.ServeHTTP(entry, httptest.NewRequest(http.MethodGet, origin+"/", nil))
	if entry.Code != 303 || entry.Header().Get("Location") != "/login" {
		t.Fatalf("entry page did not redirect to login: %d", entry.Code)
	}
	login := httptest.NewRecorder()
	h.ServeHTTP(login, httptest.NewRequest(http.MethodGet, origin+"/login", nil))
	if login.Code != 200 || !strings.Contains(login.Body.String(), "Continue as guest") {
		t.Fatal("guest sign-in is unavailable")
	}
	for _, label := range []string{"Create an account", "Sign in with email", "Continue with Google", "Corporate single sign-on", "Sign in with an access token"} {
		if strings.Contains(login.Body.String(), label) {
			t.Fatalf("login shows unavailable method %q", label)
		}
	}
	tokenSetup := httptest.NewRecorder()
	h.ServeHTTP(tokenSetup, httptest.NewRequest(http.MethodGet, origin+"/auth/setup/token", nil))
	if tokenSetup.Code != http.StatusSeeOther || tokenSetup.Header().Get("Location") != "/login" {
		t.Fatal("old token setup page did not redirect to login")
	}
	page := httptest.NewRecorder()
	h.ServeHTTP(page, httptest.NewRequest(http.MethodGet, origin+"/app", nil))
	if page.Code != 200 || !strings.Contains(page.Body.String(), "AI settings") {
		t.Fatalf("could not load UI: %d", page.Code)
	}
	for _, requestOrigin := range []string{origin, "https://example.com"} {
		request := httptest.NewRequest(http.MethodPost, origin+"/inspect",
			strings.NewReader(`{"engine":"demo","config":{}}`))
		request.Header.Set("Origin", requestOrigin)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		if requestOrigin != origin {
			if response.Code != 403 {
				t.Fatalf("cross-origin request returned %d", response.Code)
			}
			continue
		}
		var result catalog
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Objects) != 23 {
			t.Fatalf("demo request failed: %d %s", response.Code, response.Body.String())
		}
	}
}

func TestSavedProviderRouting(t *testing.T) {
	keyring.MockInit()
	messages := []message{{Role: "system", Content: "Use schema."}, {Role: "user", Content: "List objects."}}
	for _, provider := range []struct{ name, model, host, header, reply string }{
		{"openai", "example", "api.openai.com", "Authorization", `{"choices":[{"message":{"content":"ok"}}]}`},
		{"anthropic", "example", "api.anthropic.com", "x-api-key", `{"content":[{"type":"text","text":"ok"}]}`},
		{"gemini", "example", "generativelanguage.googleapis.com", "x-goog-api-key", `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`},
		{"ollama", "example:latest", "127.0.0.1:11434", "", `{"message":{"content":"ok"}}`},
	} {
		input := settingsInput{aiConfig: aiConfig{Provider: provider.name, Model: provider.model}, APIKey: "test-secret"}
		status, err := saveSettings(input)
		if err != nil {
			t.Fatal(err)
		}
		publicJSON, _ := json.Marshal(status)
		if strings.Contains(string(publicJSON), input.APIKey) {
			t.Fatal("settings response contains a secret")
		}
		config, key, err := selectedCredentials()
		if err != nil {
			t.Fatal(err)
		}
		request, err := providerRequest(context.Background(), config, key, messages)
		if err != nil || request.URL.Host != provider.host ||
			(provider.header != "" && !strings.HasSuffix(request.Header.Get(provider.header), input.APIKey)) {
			t.Fatalf("incorrect routing for %s", provider.name)
		}
		var reply providerReply
		if json.Unmarshal([]byte(provider.reply), &reply) != nil || providerAnswer(provider.name, reply) != "ok" {
			t.Fatalf("incorrect response extraction for %s", provider.name)
		}
	}
}
