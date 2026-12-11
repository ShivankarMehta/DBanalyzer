package analyzer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

func startInstalledOllama() error {
	program, err := exec.LookPath("ollama")
	if errors.Is(err, exec.ErrNotFound) && runtime.GOOS == "windows" {
		if base := os.Getenv("LOCALAPPDATA"); base != "" && filepath.IsAbs(base) {
			candidate := filepath.Join(base, "Programs", "Ollama", "ollama.exe")
			if info, statErr := os.Stat(candidate); statErr == nil && info.Mode().IsRegular() {
				program, err = candidate, nil
			}
		}
	}
	if err != nil {
		return err
	}
	cmd := exec.Command(program, "serve")
	cmd.Env = append(os.Environ(), "OLLAMA_HOST=127.0.0.1:11434")
	configureOllamaProcess(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func probeLocalOllama(ctx context.Context, model string, start func() error) (int, error) {
	probe := func(parent context.Context) (int, error) {
		check, cancel := context.WithTimeout(parent, 3*time.Second)
		defer cancel()
		response, err := localModelRequest(check, "show", model)
		if err != nil {
			return 0, err
		}
		response.Body.Close()
		return response.StatusCode, nil
	}
	if status, err := probe(ctx); err == nil {
		return status, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := start(); err != nil {
		return 0, err
	}
	startup, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-startup.Done():
			return 0, startup.Err()
		case <-ticker.C:
			if status, err := probe(startup); err == nil {
				return status, nil
			}
		}
	}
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
	if !documentEmbeddingModel(model) {
		return nil, errors.New("choose a valid Ollama model in AI settings")
	}

	status, err := probeLocalOllama(ctx, model, startInstalledOllama)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return record{"needs_ollama": true}, nil
		}
		return nil, errors.New("could not start Ollama on this device; open Ollama and try again")
	}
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
