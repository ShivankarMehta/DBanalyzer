package analyzer

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestWorkspaceAITaskModels(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	if _, err := state.db.Exec(`INSERT INTO local_profiles VALUES('owner','Owner');
		INSERT INTO local_workspaces(id,name,owner) VALUES ('first','First','owner'), ('second','Second','owner')`); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), workspaceScopeKey{}, workspaceScope{state: state, id: "first"})
	config := aiConfig{Provider: "ollama", Model: defaultLocalModel, QueryModel: "sql:7b", AnalysisModel: "analyst:3b"}
	if _, err := saveScopedAISettings(ctx, settingsInput{aiConfig: config}); err != nil {
		t.Fatal(err)
	}
	active, _, err := selectedCredentialsFor(ctx)
	if err != nil || active != config {
		t.Fatalf("saved config = %+v, %v", active, err)
	}
	if queryAIConfig(ctx, active).Model != "sql:7b" || analysisAIConfig(active).Model != "analyst:3b" || active.Model != defaultLocalModel {
		t.Fatal("task overrides were not isolated")
	}
	other, err := state.workspaceAIConfig(ctx, "second")
	if err != nil || other.QueryModel != "" || other.AnalysisModel != "" {
		t.Fatalf("another workspace inherited task overrides: %+v, %v", other, err)
	}

	originalChat, originalSetup := localAIClient, ollamaSetupClient
	t.Cleanup(func() { localAIClient, ollamaSetupClient = originalChat, originalSetup })
	ollamaSetupClient = &http.Client{Transport: usageTestTransport(func(*http.Request) (*http.Response, error) {
		return usageTestResponse(http.StatusOK, `{"model_info":{"general.architecture":"qwen2","qwen2.context_length":8192}}`), nil
	})}
	expectedModels := []string{config.QueryModel, config.Model, config.AnalysisModel}
	calls := 0
	localAIClient = &http.Client{Transport: usageTestTransport(func(r *http.Request) (*http.Response, error) {
		var request struct{ Model, Format string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if calls >= len(expectedModels) || request.Model != expectedModels[calls] {
			t.Fatalf("unexpected provider request %d for model %q", calls, request.Model)
		}
		calls++
		if request.Model == config.QueryModel {
			if request.Format != "json" {
				t.Fatalf("draft request format = %q", request.Format)
			}
			reply, _ := json.Marshal(record{"message": record{"content": `{"plan":{"table":"orders","operation":"count","group":"status","chart":"bar","order":"value"}}`}})
			return usageTestResponse(http.StatusOK, string(reply)), nil
		}
		return usageTestResponse(http.StatusOK, `{"message":{"content":"Ready."}}`), nil
	})}
	orders := newObject("orders", "table")
	orders.Fields = []record{{"name": "status", "type": "TEXT"}}
	draft, err := draftConfigured(ctx, reportDraftInput{Description: "Count orders by status.", Schema: catalog{Engine: "sqlite", Objects: []object{orders}}})
	if err != nil || draft.Plan == nil {
		t.Fatalf("draft = %+v, %v", draft, err)
	}
	prompt := []message{{Role: "system", Content: "Summarize the available data."}, {Role: "user", Content: "Summarize the order numbers."}}
	if _, err := generate(ctx, prompt); err != nil {
		t.Fatal(err)
	}
	if _, err := generateForTask(ctx, prompt, analysisAIConfig); err != nil {
		t.Fatal(err)
	}
	if calls != len(expectedModels) {
		t.Fatalf("provider received %d requests, expected %d", calls, len(expectedModels))
	}
}

func TestInstalledQueryModelPreference(t *testing.T) {
	original := ollamaSetupClient
	t.Cleanup(func() { ollamaSetupClient = original })
	status := http.StatusOK
	ollamaSetupClient = &http.Client{Transport: usageTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/show" {
			t.Errorf("unexpected Ollama request %s", r.URL.Path)
		}
		return usageTestResponse(status, `{}`), nil
	})}
	config := aiConfig{Provider: "ollama", Model: defaultLocalModel}
	if got := queryAIConfig(t.Context(), config).Model; got != preferredLocalQueryModel {
		t.Fatalf("installed model = %q", got)
	}
	status = http.StatusNotFound
	if got := queryAIConfig(t.Context(), config).Model; got != config.Model {
		t.Fatalf("fallback model = %q", got)
	}
}

func TestManagedLocalDefaultAllowsTaskOverrides(t *testing.T) {
	t.Setenv("ANALYZER_LOCAL_AI", "1")
	t.Setenv("OLLAMA_MODEL", "startup-model:1b")
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx := context.WithValue(t.Context(), workspaceScopeKey{}, workspaceScope{state: state})
	settings, err := saveScopedAISettings(ctx, settingsInput{aiConfig: aiConfig{
		Provider: "openai", Model: "different", QueryModel: "sql:7b", AnalysisModel: "analysis:3b",
	}})
	if err != nil || !settings.CanSave || settings.Provider != "ollama" || settings.Model != "startup-model:1b" {
		t.Fatalf("unexpected managed settings: %+v, %v", settings, err)
	}
	active, _, err := selectedCredentialsFor(ctx)
	if err != nil || active != settings.aiConfig || active.QueryModel != "sql:7b" || active.AnalysisModel != "analysis:3b" {
		t.Fatalf("managed overrides were not restored: %+v, %v", active, err)
	}
}
