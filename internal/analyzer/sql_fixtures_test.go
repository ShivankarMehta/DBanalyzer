package analyzer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSQLFixtureEndpointDetectsWrongResults(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "http://localhost:8806/sql-fixtures", nil)
	response := httptest.NewRecorder()
	handler("8806").ServeHTTP(response, request)
	var result struct {
		Cases []struct {
			Reference      sqlFixtureResult
			Counterexample sqlFixtureResult
		}
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Cases) != 5 {
		t.Fatalf("unexpected fixture response: %d %s", response.Code, response.Body)
	}
	for _, test := range result.Cases {
		if test.Reference.Status != "passed" || test.Counterexample.Status != "failed" {
			t.Errorf("fixture %s did not distinguish results: reference=%+v counterexample=%+v", test.Reference.ID, test.Reference, test.Counterexample)
		}
	}
}

func TestNLAnalyticsRepairsOrBlocksFixtureMismatch(t *testing.T) {
	for _, name := range []string{"repairs", "blocks", "compares"} {
		t.Run(name, func(t *testing.T) {
			repair, compare := name == "repairs", name == "compares"
			state, err := openAppState(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer state.db.Close()
			if _, err := state.db.Exec(`INSERT INTO local_profiles VALUES ('owner','Owner');
				INSERT INTO local_workspaces(id,name,owner) VALUES ('ws','Fixtures','owner')`); err != nil {
				t.Fatal(err)
			}
			ctx, c := testDemoCatalog(t, state)
			c.SourceID = scopedSourceIdentity(ctx, inspection{Engine: "demo"})
			c, err = state.saveCatalog(ctx, c)
			if err != nil {
				t.Fatal(err)
			}
			originalChat, originalSetup := localAIClient, ollamaSetupClient
			t.Cleanup(func() { localAIClient, ollamaSetupClient = originalChat, originalSetup })
			t.Setenv("ANALYZER_LOCAL_AI", "1")
			t.Setenv("OLLAMA_MODEL", "fixture-"+name)
			ollamaSetupClient = &http.Client{Transport: usageTestTransport(func(*http.Request) (*http.Response, error) {
				return usageTestResponse(200, `{"model_info":{"general.architecture":"qwen2","qwen2.context_length":8192}}`), nil
			})}
			calls := 0
			localAIClient = &http.Client{Transport: usageTestTransport(func(*http.Request) (*http.Response, error) {
				calls++
				plan := `{"plan":{"table":"customer_order_counts","operation":"detail","columns":["customer_id","order_count"],"chart":"table","filters":[{"field":"order_count","operator":"gt","type":"number","value":"0"}]}}`
				if repair && calls == 2 || compare && calls == 1 {
					plan = `{"plan":{"table":"customer_order_counts","operation":"detail","columns":["customer_id","order_count"],"chart":"table"}}`
				}
				if compare && calls == 2 {
					plan = `{"plan":{"table":"customer_order_counts","operation":"detail","columns":["customer_id","order_count"],"chart":"table","filters":[{"field":"customer_id","operator":"lte","type":"number","value":"4"}]}}`
				}
				jsonReply, _ := json.Marshal(record{"message": record{"content": plan}})
				return usageTestResponse(200, string(jsonReply)), nil
			})}
			result, err := state.runNLAnalytics(ctx, nlAnalyticsRequest{
				inspection: inspection{Engine: "demo"}, Action: "plan", Snapshot: c.SnapshotID,
				Question: storeSQLFixtures[1].question, AllowedTables: []string{"customer_order_counts"}, CompareFixture: compare,
			})
			if err != nil || calls != 2 || len(result.FixtureChecks) != 2 {
				t.Fatalf("calls=%d result=%+v err=%v", calls, result, err)
			}
			if compare {
				if result.Plan != nil || result.ClarifyQuestion == "" ||
					result.FixtureChecks[0].Status != "passed" || result.FixtureChecks[1].Status != "passed" {
					t.Fatalf("expected clarification after two passing definitions: %+v", result)
				}
				return
			}
			if result.FixtureChecks[0].Status != "failed" {
				t.Fatalf("first draft should fail: %+v", result.FixtureChecks)
			}
			if repair {
				if result.Plan == nil || result.FixtureChecks[1].Status != "passed" {
					t.Fatalf("repair result=%+v", result)
				}
			} else if result.Plan != nil || result.SQL != "" || result.ClarifyQuestion == "" {
				t.Fatalf("expected the second wrong draft to be blocked: %+v", result)
			}
		})
	}
}

func TestSQLFixtureModelComparisonUsesBothModels(t *testing.T) {
	originalChat, originalSetup := localAIClient, ollamaSetupClient
	t.Cleanup(func() { localAIClient, ollamaSetupClient = originalChat, originalSetup })
	t.Setenv("ANALYZER_LOCAL_AI", "1")
	t.Setenv("OLLAMA_MODEL", "fixture-current")
	ollamaSetupClient = &http.Client{Transport: usageTestTransport(func(*http.Request) (*http.Response, error) {
		return usageTestResponse(200, `{"model_info":{"general.architecture":"qwen2","qwen2.context_length":8192}}`), nil
	})}
	models := map[string]int{}
	localAIClient = &http.Client{Transport: usageTestTransport(func(request *http.Request) (*http.Response, error) {
		var input struct{ Model string }
		if err := json.NewDecoder(request.Body).Decode(&input); err != nil {
			return nil, err
		}
		models[input.Model]++
		return usageTestResponse(200, `{"message":{"content":"{\"clarification\":\"Which value should I use?\"}"}}`), nil
	})}
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	if _, err = state.db.Exec(`INSERT INTO local_profiles VALUES ('owner','Owner');
		INSERT INTO local_workspaces(id,name,owner) VALUES ('fixture-model-comparison','Fixtures','owner')`); err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), workspaceScopeKey{}, workspaceScope{id: "fixture-model-comparison", state: state})
	result, err := compareSQLFixtureModels(ctx, "fixture-proposed")
	if err != nil || models["fixture-current"] != 5 || models["fixture-proposed"] != 5 {
		t.Fatalf("calls=%v result=%+v err=%v", models, result, err)
	}
	for _, result := range result["models"].([]record) {
		if result["clarifications"] != 5 || result["passed"] != 0 {
			t.Errorf("unexpected metrics: %+v", result)
		}
	}
}
