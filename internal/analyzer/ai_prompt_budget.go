package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	fallbackOllamaContext = 4096
	maxAIContext          = 32768
	promptSafetyMargin    = 256
)

var errPromptBudget = errors.New("the AI context is too large; narrow the question or select fewer schema objects")
var errAIRateLimited = errors.New("AI is busy or the workspace request limit was reached; try again shortly")

type modelContextKey struct{}

func modelContext(ctx context.Context) int {
	if size, ok := ctx.Value(modelContextKey{}).(int); ok {
		return size
	}
	return maxAIContext
}

func configuredAIContext(ctx context.Context, config aiConfig) int {
	if config.Provider != "ollama" {
		return 8192
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	response, err := localModelRequest(probe, "show", config.Model)
	if err != nil {
		return fallbackOllamaContext
	}
	defer response.Body.Close()
	var metadata struct {
		Info map[string]json.RawMessage `json:"model_info"`
	}
	if response.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&metadata) != nil {
		return fallbackOllamaContext
	}
	var architecture string
	_ = json.Unmarshal(metadata.Info["general.architecture"], &architecture)
	keys := []string{architecture + ".context_length"}
	for name := range metadata.Info {
		if name != keys[0] && strings.HasSuffix(name, ".context_length") {
			keys = append(keys, name)
		}
	}
	size := maxAIContext
	found := false
	for _, key := range keys {
		var value int
		if json.Unmarshal(metadata.Info[key], &value) == nil && value > 0 {
			size = min(size, value)
			found = true
			if key == keys[0] {
				break
			}
		}
	}
	if !found {
		return fallbackOllamaContext
	}
	return size
}

// Without a tokenizer, budget one token per UTF-8 byte plus message framing.
func promptTokens(messages []message) int {
	tokens := 32
	for _, item := range messages {
		tokens += len(item.Role) + len(item.Content) + 24
	}
	return tokens
}

func promptFits(ctx context.Context, messages []message) bool {
	return promptTokens(messages)+outputBudget(ctx)+promptSafetyMargin <= modelContext(ctx)
}

func fitAIPrompt(ctx context.Context, messages []message) ([]message, error) {
	fitted := append([]message(nil), messages...)
	for !promptFits(ctx, fitted) {
		candidate := -1
		for i, item := range fitted {
			if item.trimPriority > 0 && (candidate < 0 || item.trimPriority < fitted[candidate].trimPriority) {
				candidate = i
			}
		}
		if candidate < 0 {
			return nil, errPromptBudget
		}
		fitted = append(fitted[:candidate], fitted[candidate+1:]...)
	}
	return fitted, nil
}

func appendAIContext(messages []message, docs []contextDocument) []message {
	for i, doc := range docs {
		messages = append(messages, message{
			Role: "user", Content: contextPrompt([]contextDocument{doc}), trimPriority: len(docs) - i + 1,
		})
	}
	return messages
}

type aiRequestWindow struct {
	start         time.Time
	calls, active int
}

type aiRequestGate struct {
	mu         sync.Mutex
	active     int
	workspaces map[string]*aiRequestWindow
}

var providerGate aiRequestGate
var dataChatGate aiRequestGate

func (g *aiRequestGate) take(workspace string, now time.Time) (func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.workspaces == nil {
		g.workspaces = make(map[string]*aiRequestWindow)
	}
	for id, window := range g.workspaces {
		if window.active == 0 && now.Sub(window.start) >= time.Minute {
			delete(g.workspaces, id)
		}
	}
	window := g.workspaces[workspace]
	if window == nil {
		window = &aiRequestWindow{start: now}
		g.workspaces[workspace] = window
	} else if now.Sub(window.start) >= time.Minute {
		window.start, window.calls = now, 0
	}
	if g.active >= 4 || window.active >= 2 || window.calls >= 20 {
		return nil, errAIRateLimited
	}
	g.active++
	window.active++
	window.calls++
	return func() {
		g.mu.Lock()
		g.active--
		window.active--
		g.mu.Unlock()
	}, nil
}
