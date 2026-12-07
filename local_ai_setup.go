package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

var localSetupLock sync.Mutex
var ollamaSetupClient = &http.Client{
	Timeout:       30 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func localModelRequest(ctx context.Context, path, model string) (*http.Response, error) {
	payload, err := json.Marshal(record{"model": model, "stream": false})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:11434/api/"+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	return ollamaSetupClient.Do(request)
}

func setupLocalAI(ctx context.Context, requestedModel string) (record, error) {
	if !localSetupLock.TryLock() {
		return nil, errors.New("a local model setup is already running")
	}
	defer localSetupLock.Unlock()
	settings, err := scopedAISettings(ctx)
	if err != nil {
		return nil, err
	}
	model := defaultLocalModel
	if settings.Provider == "ollama" && settings.Model != "" {
		model = settings.Model
	}
	if requestedModel = strings.TrimSpace(requestedModel); requestedModel != "" && requestedModel != model {
		if !settings.CanSave || (settings.LocalOnly && !settings.Workspace) {
			return nil, errors.New("the local model is managed by the analyzer startup settings")
		}
		model = requestedModel
	}
	if !modelPattern.MatchString(model) {
		return nil, errors.New("choose a valid Ollama model in AI settings")
	}

	probe, stop := context.WithTimeout(ctx, 5*time.Second)
	existing, err := localModelRequest(probe, "show", model)
	if err != nil {
		stop()
		return record{"needs_ollama": true}, nil
	}
	status := existing.StatusCode
	existing.Body.Close()
	stop()
	if status == http.StatusNotFound {
		result, err := localModelRequest(ctx, "pull", model)
		if err != nil {
			return nil, errors.New("could not download the model. Check Ollama and your internet connection")
		}
		defer result.Body.Close()
		var response struct{ Status string }
		if result.StatusCode != http.StatusOK ||
			json.NewDecoder(io.LimitReader(result.Body, 1<<20)).Decode(&response) != nil || response.Status != "success" {
			return nil, errors.New("Ollama could not finish downloading the model. Check the model name, free disk space, and internet connection")
		}
	} else if status != http.StatusOK {
		return nil, errors.New("Ollama could not check the model. Verify the local runtime is running")
	}
	if settings.Provider != "ollama" || settings.Model != model {
		config := aiConfig{Provider: "ollama", Model: model}
		if settings.Provider == "ollama" {
			config.QueryModel, config.AnalysisModel = settings.QueryModel, settings.AnalysisModel
		}
		if _, err := saveScopedAISettings(ctx, settingsInput{aiConfig: config}); err != nil {
			return nil, errors.New("the local model is ready, but it could not be activated in AI settings")
		}
	}
	return record{"model": model}, nil
}
