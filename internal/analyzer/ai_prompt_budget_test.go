package analyzer

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPromptBudgetDropsHistoryBeforeReferenceDocuments(t *testing.T) {
	ctx := context.WithValue(withOutputBudget(t.Context(), 128), modelContextKey{}, 1200)
	messages := []message{
		{Role: "system", Content: "Use the catalog."},
		{Role: "user", Content: "Catalog: orders, customer_id"},
		{Role: "user", Content: strings.Repeat("旧", 200), trimPriority: 1},
		{Role: "user", Content: strings.Repeat("newer", 100), trimPriority: 1},
		{Role: "user", Content: "Relevant document", trimPriority: 2},
		{Role: "user", Content: "Count orders per customer."},
	}
	fit, err := fitAIPrompt(ctx, messages)
	if err != nil || len(fit) != 5 || fit[2].Content != messages[3].Content || fit[3].Content != messages[4].Content ||
		fit[4].Content != messages[5].Content || !promptFits(ctx, fit) {
		t.Fatalf("unexpected trimming: %v %v", len(fit), err)
	}
}

func TestOversizedRequiredPromptStopsBeforeProvider(t *testing.T) {
	ctx := context.WithValue(withOutputBudget(t.Context(), 128), modelContextKey{}, 1024)
	old := localAIClient
	t.Cleanup(func() { localAIClient = old })
	localAIClient = &http.Client{Transport: usageTestTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("oversized prompt reached the provider")
		return nil, nil
	})}
	for _, required := range []string{strings.Repeat("schema column\n", 1000), strings.Repeat("界", 1000)} {
		_, err := generateWith(ctx, aiConfig{Provider: "ollama", Model: "synthetic"}, "", []message{
			{Role: "system", Content: "Use the catalog."},
			{Role: "user", Content: required},
		})
		if !errors.Is(err, errPromptBudget) {
			t.Fatalf("expected a prompt budget error, got %v", err)
		}
	}
}

func TestEvidenceBudgetKeepsCompleteRows(t *testing.T) {
	ctx := context.WithValue(withOutputBudget(t.Context(), 128), modelContextKey{}, 1440)
	evidence := reportData{Rows: [][]any{{"North", 11}, {strings.Repeat("界", 1000), 7}}}
	messages, err := fitDataEvidence(ctx, "Count orders by region.", &reportPlan{Table: "orders", Group: "region"}, &evidence)
	if err != nil || !evidence.Limited || len(evidence.Rows) != 1 || evidence.Rows[0][0] != "North" ||
		!strings.Contains(messages[1].Content, `"limited":true`) || !promptFits(ctx, messages) {
		t.Fatalf("unexpected evidence budget result: %+v, %v", evidence, err)
	}
}

func TestAIRequestGateLimitsConcurrentAndRepeatedCalls(t *testing.T) {
	var gate aiRequestGate
	now := time.Now()
	take := func(workspace string, at time.Time) func() {
		t.Helper()
		release, err := gate.take(workspace, at)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	first, second := take("one", now), take("one", now)
	if _, err := gate.take("one", now); !errors.Is(err, errAIRateLimited) {
		t.Fatal("expected the per-workspace concurrency limit")
	}
	third, fourth := take("two", now), take("two", now)
	if _, err := gate.take("three", now); !errors.Is(err, errAIRateLimited) {
		t.Fatal("expected the global concurrency limit")
	}
	first()
	second()
	third()
	fourth()
	for i := 0; i < 18; i++ {
		take("one", now)()
	}
	if _, err := gate.take("one", now); !errors.Is(err, errAIRateLimited) {
		t.Fatal("expected the per-workspace rate limit")
	}
	take("one", now.Add(time.Minute))()
}
