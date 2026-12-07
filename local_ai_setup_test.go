package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type localSetupTransport func(*http.Request) (*http.Response, error)

func (f localSetupTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLocalSetupPullsOnlyMissingModel(t *testing.T) {
	t.Setenv("ANALYZER_LOCAL_AI", "1")
	t.Setenv("OLLAMA_MODEL", "")
	original := ollamaSetupClient
	t.Cleanup(func() { ollamaSetupClient = original })
	for _, missing := range []bool{false, true} {
		calls := []string{}
		ollamaSetupClient = &http.Client{Transport: localSetupTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "127.0.0.1:11434" || r.Method != "POST" {
				t.Fatal("setup must call local Ollama")
			}
			payload, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(payload), defaultLocalModel) {
				t.Fatal("unexpected model payload")
			}
			calls = append(calls, r.URL.Path)
			code := http.StatusOK
			if missing && r.URL.Path == "/api/show" {
				code = http.StatusNotFound
			}
			return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(`{"status":"success"}`)), Header: make(http.Header)}, nil
		})}
		ready, err := setupLocalAI(context.Background(), "")
		if err != nil || ready["model"] != defaultLocalModel {
			t.Fatalf("setup = %v, %v", ready, err)
		}
		expected := "/api/show"
		if missing {
			expected += " /api/pull"
		}
		if strings.Join(calls, " ") != expected {
			t.Fatalf("calls = %v", calls)
		}
	}
}
