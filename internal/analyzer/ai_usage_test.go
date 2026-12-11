package analyzer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func TestCloudBudgetPersistsAndCountsAtomically(t *testing.T) {
	dir := t.TempDir()
	state, err := openAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.db.Close() }()
	if _, err := state.saveUsageLimit(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	var accepted atomic.Int32
	var group sync.WaitGroup
	for i := 0; i < 10; i++ {
		group.Go(func() {
			if state.reserveRequest(t.Context()) == nil {
				accepted.Add(1)
			}
		})
	}
	group.Wait()
	if accepted.Load() != 3 {
		t.Fatalf("admitted %d requests into a 3-call budget", accepted.Load())
	}
	if err := state.db.Close(); err != nil {
		t.Fatal(err)
	}
	state, err = openAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if status, err := state.usage(t.Context()); err != nil || status.Calls != 3 || status.Limit != 3 {
		t.Fatalf("unexpected restored usage: %+v %v", status, err)
	}
	if err := state.reserveRequest(t.Context()); err == nil {
		t.Fatal("restart bypassed the budget")
	}
}

func TestIdenticalAIRequestsShareAResult(t *testing.T) {
	var cache aiResultCache[string]
	var calls atomic.Int32
	var group sync.WaitGroup
	started, release := make(chan struct{}), make(chan struct{})
	fetch := func() (string, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return "draft", nil
	}
	results := make(chan string, 8)
	for i := 0; i < 8; i++ {
		group.Go(func() {
			answer, _ := cache.get(t.Context(), "identical", fetch)
			results <- answer
		})
	}
	<-started
	close(release)
	group.Wait()
	close(results)
	for result := range results {
		if result != "draft" {
			t.Fatalf("unexpected cached result %q", result)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("sent %d requests for identical inputs", calls.Load())
	}
}

func TestCatalogCountNeedsNoProvider(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	c, err := inspect(t.Context(), inspection{Engine: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	c, err = state.saveCatalog(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	body := "{\"snapshot_id\":\"" + c.SnapshotID + "\",\"question\":\"How many tables are there?\",\"mode\":\"schema\"}"
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8766/chat", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://127.0.0.1:8766")
	response := httptest.NewRecorder()
	handler("8766", state).ServeHTTP(response, request)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "\"local\":true") ||
		!strings.Contains(response.Body.String(), "17 tables") {
		t.Fatalf("unexpected response: %s", response.Body.String())
	}
}

type usageTestTransport func(*http.Request) (*http.Response, error)

func (f usageTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func usageTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestCloudBudgetAllowsCachedChatDraftsAndOllama(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	prevCloud, prevLocal, prevGuard := cloudAIClient, localAIClient, reserveCloudCall
	t.Cleanup(func() {
		cloudAIClient, localAIClient, reserveCloudCall = prevCloud, prevLocal, prevGuard
	})
	keyring.MockInit()
	if _, err := saveSettings(settingsInput{aiConfig: aiConfig{Provider: "openai", Model: "usage-fixture"}, APIKey: "fixture-only"}); err != nil {
		t.Fatal(err)
	}
	reserveCloudCall = state.reserveRequest
	if _, err := state.saveUsageLimit(t.Context(), 2); err != nil {
		t.Fatal(err)
	}
	cloudCalls, localCalls := 0, 0
	cloudAIClient = &http.Client{Transport: usageTestTransport(func(request *http.Request) (*http.Response, error) {
		cloudCalls++
		var payload struct {
			Messages  []message `json:"messages"`
			MaxTokens int       `json:"max_completion_tokens"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		answer := "Orders belongs to the store schema."
		if strings.Contains(payload.Messages[0].Content, "Translate the user's description") {
			if payload.MaxTokens != draftOutputTokens {
				t.Fatal("missing draft output cap")
			}
			answer = `{"plan":{"table":"orders","operation":"count","group":"customer_id","chart":"bar","order":"category"}}`
		} else {
			if payload.MaxTokens != chatOutputTokens {
				t.Fatal("missing chat output cap")
			}
			if len(payload.Messages) > 7 {
				t.Fatal("chat history exceeded its message cap")
			}
			history := payload.Messages[2 : len(payload.Messages)-1]
			total := 0
			for _, item := range history {
				total += len([]rune(item.Content))
			}
			if total > 1500 {
				t.Fatal("chat history exceeded its character cap")
			}
		}
		body, _ := json.Marshal(record{"choices": []record{{"message": message{Role: "assistant", Content: answer}}}})
		return usageTestResponse(http.StatusOK, string(body)), nil
	})}
	localAIClient = &http.Client{Transport: usageTestTransport(func(*http.Request) (*http.Response, error) {
		localCalls++
		return usageTestResponse(http.StatusOK, `{"message":{"content":"Local answer"}}`), nil
	})}
	c, err := inspect(t.Context(), inspection{Engine: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	c, err = state.saveCatalog(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	call := func(path string, input any) *httptest.ResponseRecorder {
		data, _ := json.Marshal(input)
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8766"+path, strings.NewReader(string(data)))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Origin", "http://127.0.0.1:8766")
		response := httptest.NewRecorder()
		handler("8766", state).ServeHTTP(response, request)
		return response
	}
	chat := chatInput{Snapshot: c.SnapshotID, Question: "Explain orders", Mode: "schema"}
	for i := 0; i < 10; i++ {
		chat.History = append(chat.History, message{Role: "user", Content: strings.Repeat("x", 1800)}, message{Role: "assistant", Content: strings.Repeat("y", 1800)})
	}
	if response := call("/chat", chat); response.Code != 200 {
		t.Fatalf("chat failed: %s", response.Body)
	}
	chat.History = append(chat.History, message{Role: "user", Content: chat.Question}, message{Role: "assistant", Content: "Orders belongs to the store schema."})
	if response := call("/chat", chat); response.Code != 200 {
		t.Fatalf("repeated chat failed: %s", response.Body)
	}
	// Scope the draft to orders so the expanded 17-table demo stays within the cloud prompt budget.
	draft := reportDraftInput{Snapshot: c.SnapshotID, Description: "Count orders by customer", Table: "orders"}
	for i := 0; i < 2; i++ {
		if response := call("/report-draft", draft); response.Code != 200 || !strings.Contains(response.Body.String(), "SELECT ") {
			t.Fatalf("draft failed: %s", response.Body)
		}
	}
	if response := call("/ask", askRequest{Mode: "sql", Report: &draft}); response.Code != 200 || !strings.Contains(response.Body.String(), "SELECT ") {
		t.Fatalf("unified SQL draft failed: %s", response.Body)
	}
	chat.Question = "Explain products"
	if response := call("/chat", chat); !strings.Contains(response.Body.String(), "daily cloud AI request limit reached") {
		t.Fatalf("new cloud call bypassed limit: %s", response.Body)
	}
	if _, err := generateWith(t.Context(), aiConfig{Provider: "ollama", Model: "test"}, "", []message{{Role: "user", Content: "Explain products"}}); err != nil {
		t.Fatal(err)
	}
	usage, err := state.usage(t.Context())
	if err != nil || usage.Calls != 2 || cloudCalls != 2 || localCalls != 1 {
		t.Fatalf("incorrect usage: %+v, cloud=%d local=%d %v", usage, cloudCalls, localCalls, err)
	}
}

func TestCloudBudgetResetsAtLocalMidnight(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	if _, err := state.saveUsageLimit(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	before := time.Date(2026, 11, 24, 23, 59, 59, 0, time.Local)
	after := before.Add(time.Second)
	if err := state.reserveRequestOn(t.Context(), before); err != nil {
		t.Fatal(err)
	}
	if err := state.reserveRequestOn(t.Context(), before); err == nil {
		t.Fatal("same-day limit was ignored")
	}
	if err := state.reserveRequestOn(t.Context(), after); err != nil {
		t.Fatalf("budget did not reset: %v", err)
	}
}

func TestAnalysisRateLimitPreservesCompletedStep(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	oldClient := localAIClient
	t.Cleanup(func() { localAIClient = oldClient })
	c := catalog{Engine: "sqlite", Database: "rate-limit-fixture", Objects: []object{newObject("orders", "table"), newObject("customers", "table")}}
	for i := range c.Objects {
		c.Objects[i].Description = strings.Repeat("table description ", 600)
	}
	c, err = state.saveCatalog(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	entry := job{ID: "rate-limit-fixture", Kind: "analysis", Status: "running", Snapshot: c.SnapshotID,
		Config: aiConfig{Provider: "ollama", Model: "rate-limit-fixture"}}
	if err := state.enqueue(t.Context(), entry); err != nil {
		t.Fatal(err)
	}
	calls := 0
	localAIClient = &http.Client{Transport: usageTestTransport(func(*http.Request) (*http.Response, error) {
		calls++
		if calls == 2 {
			return usageTestResponse(http.StatusTooManyRequests, "{}"), nil
		}
		return usageTestResponse(http.StatusOK, `{"message":{"content":"Saved batch"}}`), nil
	})}
	// The fixture represents a large-context model. This test isolates the provider rate-limit response.
	ctx := context.WithValue(t.Context(), modelContextKey{}, maxAIContext)
	err = state.runAnalysisJob(ctx, &entry, generateWith)
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") || calls != 2 {
		t.Fatalf("unexpected rate limit handling: %d calls, %v", calls, err)
	}
	calls = 0
	err = state.runAnalysisJob(t.Context(), &entry, func(_ context.Context, _ aiConfig, _ string, messages []message) (string, error) {
		calls++
		if strings.Contains(messages[1].Content, "batch 1 of 2") {
			t.Fatal("rate-limited run repeated a saved batch")
		}
		return "Resumed", nil
	})
	if err != nil || calls != 2 || entry.Progress.Phase != "done" {
		t.Fatalf("analysis did not resume: %d calls, %v", calls, err)
	}
}
