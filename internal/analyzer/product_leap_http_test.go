package analyzer

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkspaceListReadAndQuestionOverHTTP(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	if _, err = state.db.Exec(`INSERT INTO local_profiles(id,name) VALUES('owner','Owner');
		INSERT INTO local_workspaces(id,name,owner) VALUES('other','Other','owner');`); err != nil {
		t.Fatal(err)
	}
	app := handler("8765", state)
	store := postCatalog(t, app, "", `{"engine":"demo","config":{}}`)
	inventory := postCatalog(t, app, "", `{"engine":"demo-mysql","config":{}}`)
	if store.SnapshotID == "" || inventory.SnapshotID == "" || store.SnapshotID == inventory.SnapshotID {
		t.Fatalf("store=%s inventory=%s", store.SnapshotID, inventory.SnapshotID)
	}

	list := getDatabases(t, app, "")
	if len(list) != 2 {
		t.Fatalf("workspace list = %+v", list)
	}
	encoded, _ := json.Marshal(list)
	if strings.Contains(string(encoded), "password") || strings.Contains(string(encoded), "secret") {
		t.Fatalf("list included a credential: %s", encoded)
	}
	var storeRow, inventoryRow savedDatabase
	for _, item := range list {
		switch item.Engine {
		case "demo":
			storeRow = item
		case "demo-mysql":
			inventoryRow = item
		}
	}
	if storeRow.Snapshot != store.SnapshotID || inventoryRow.Snapshot != inventory.SnapshotID {
		t.Fatalf("list did not keep both databases: %+v", list)
	}

	opened := openDatabase(t, app, "", storeRow.Source)
	if opened.Snapshot != store.SnapshotID || opened.Engine != "demo" || opened.Config.Password != "" {
		t.Fatalf("%+v", opened)
	}
	sample := postJSON(t, app, "", "/bounded-read", `{"engine":"demo","config":{},"snapshot_id":"`+store.SnapshotID+`","object":"orders","limit":5}`)
	var read boundedSample
	if json.Unmarshal(sample, &read) != nil || !read.Executed || read.Status != "read" || len(read.Rows) == 0 || len(read.Rows) > 5 {
		t.Fatalf("capped read = %s", sample)
	}

	names, err := state.objectNames(t.Context(), inventory.SnapshotID)
	if err != nil {
		t.Fatal(err)
	}
	keyword := ""
	for _, name := range names {
		if name != "" && !containsName(store.Objects, name) {
			keyword = name
			break
		}
	}
	if keyword == "" {
		t.Fatal("inventory demo has no distinct object name")
	}
	reads, err := state.crossSourceReads(t.Context(), "", store.SnapshotID, []string{keyword})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range reads {
		if item.Snapshot == inventory.SnapshotID {
			found = true
		}
	}
	if !found {
		t.Fatalf("question keyword %s did not select the inventory database: %+v", keyword, reads)
	}

	if foreign := getDatabases(t, app, "other"); len(foreign) != 0 {
		t.Fatalf("other workspace saw %+v", foreign)
	}
	denied := postRaw(t, app, "other", "/workspace-databases/open", `{"source":"`+storeRow.Source+`"}`)
	if denied.Code != 400 {
		t.Fatalf("other workspace open status = %d body = %s", denied.Code, denied.Body.String())
	}
}

func containsName(objects []object, name string) bool {
	for _, item := range objects {
		if item.Name == name {
			return true
		}
	}
	return false
}

func postCatalog(t *testing.T, app http.Handler, workspace, body string) catalog {
	t.Helper()
	response := postRaw(t, app, workspace, "/inspect", body)
	if response.Code != 200 {
		t.Fatalf("inspect status %d: %s", response.Code, response.Body.String())
	}
	var result catalog
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func getDatabases(t *testing.T, app http.Handler, workspace string) []savedDatabase {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8765/workspace-databases", nil)
	if workspace != "" {
		request.Header.Set("X-Analyzer-Workspace", workspace)
	}
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("list status %d: %s", response.Code, response.Body.String())
	}
	var list []savedDatabase
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	return list
}

func openDatabase(t *testing.T, app http.Handler, workspace, source string) openedDatabase {
	t.Helper()
	response := postRaw(t, app, workspace, "/workspace-databases/open", `{"source":"`+source+`"}`)
	if response.Code != 200 {
		t.Fatalf("open status %d: %s", response.Code, response.Body.String())
	}
	var opened openedDatabase
	if err := json.Unmarshal(response.Body.Bytes(), &opened); err != nil {
		t.Fatal(err)
	}
	return opened
}

func postJSON(t *testing.T, app http.Handler, workspace, path, body string) []byte {
	t.Helper()
	response := postRaw(t, app, workspace, path, body)
	if response.Code != 200 {
		t.Fatalf("%s status %d: %s", path, response.Code, response.Body.String())
	}
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func postRaw(t *testing.T, app http.Handler, workspace, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765"+path, strings.NewReader(body))
	request.Header.Set("Origin", "http://127.0.0.1:8765")
	request.Header.Set("Content-Type", "application/json")
	if workspace != "" {
		request.Header.Set("X-Analyzer-Workspace", workspace)
	}
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	return response
}
