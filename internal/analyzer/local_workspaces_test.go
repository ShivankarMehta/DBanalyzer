package analyzer

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestLocalWorkspaceSettingsAndCatalogIsolation(t *testing.T) {
	t.Setenv("ANALYZER_LOCAL_AI", "1")
	t.Setenv("OLLAMA_MODEL", "global-model")
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	app := handler("8765", state)
	request := func(method, path, workspace, body string, status int, out any) {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost:8765"+path, bytes.NewBufferString(body))
		r.Header.Set("Origin", "http://localhost:8765")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Analyzer-Workspace", workspace)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var created struct{ ID string }
	request("POST", "/local-workspaces", "", `{"action":"profile","name":"Sam"}`, 200, &created)
	create := func(name string) string {
		t.Helper()
		var result struct{ ID string }
		data, _ := json.Marshal(localWorkspaceRequest{Action: "workspace", Name: name, Owner: created.ID})
		request("POST", "/local-workspaces", "", string(data), 200, &result)
		return result.ID
	}
	a, b := create("Inventory"), create("Store")
	var settings settingsStatus
	request("POST", "/ai-settings", a, `{"provider":"ollama","model":"inventory-model"}`, 200, &settings)
	if settings.Model != "inventory-model" || !settings.Workspace {
		t.Fatalf("unexpected saved configuration: %+v", settings)
	}
	request("GET", "/ai-settings", b, "", 200, &settings)
	if settings.Model != "global-model" {
		t.Fatalf("workspace B was changed: %+v", settings)
	}
	request("GET", "/ai-settings", "", "", 200, &settings)
	if settings.Model != "global-model" {
		t.Fatalf("app default was changed: %+v", settings)
	}
	request("POST", "/ai-settings", a, `{"provider":"openai","model":"example","api_key":"dummy"}`, 400, nil)
	var first, second catalog
	request("POST", "/inspect", a, `{"engine":"demo"}`, 200, &first)
	request("POST", "/inspect", b, `{"engine":"demo"}`, 200, &second)
	if first.SnapshotID == second.SnapshotID || first.SourceID == second.SourceID {
		t.Fatal("the same database should have separate workspace contexts")
	}
	request("GET", "/catalogs/"+first.SnapshotID, b, "", 404, nil)
	request("GET", "/catalogs/"+first.SnapshotID, a, "", 200, nil)
	request("POST", "/table-page", a, `{"engine":"demo","snapshot_id":"`+first.SnapshotID+`","table":"orders","size":25}`, 200, nil)
	request("POST", "/table-page", b, `{"engine":"demo","snapshot_id":"`+first.SnapshotID+`","table":"orders","size":25}`, 400, nil)
}
