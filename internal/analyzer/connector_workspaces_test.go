package analyzer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConnectorWorkspaceRedirectAndIsolation(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.db.Close() })
	if err := state.prepareRenderDemo(t.Context()); err != nil {
		t.Fatal(err)
	}
	const origin = "http://localhost:8806"
	const guest = "http://127.0.0.1:8806"
	token := strings.Repeat("a", 64)
	digest := sha256.Sum256([]byte(token))
	account := hostedAccount{Workspaces: []string{renderDemoWorkspace}, PasswordSHA256: hex.EncodeToString(digest[:])}
	policy := &hostedPolicy{origin: origin, localGoogle: true, accounts: map[string]hostedAccount{"owner": account, "other": account}}
	app := withLocalGoogleGuest("8806", handlerWithPolicy("8806", policy, state), state)
	call := func(method, base, path, who, workspace, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, base+path, strings.NewReader(body))
		r.Header.Set("Origin", base)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Analyzer-Workspace", workspace)
		if who != "" {
			r.SetBasicAuth(who, token)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	redirect := call("GET", guest, "/connectors/open?connector=postgresql", "", "", "")
	if redirect.Code != 303 || redirect.Header().Get("Location") != origin+connectorSetupURL("postgresql") {
		t.Fatalf("guest connector redirect = %d %q", redirect.Code, redirect.Header().Get("Location"))
	}
	if rejected := call("POST", guest, "/connector-workspace", "", "", `{"connector":"postgresql"}`); rejected.Code != 403 {
		t.Fatalf("guest workspace creation returned %d", rejected.Code)
	}
	var workspace struct {
		ID  string
		URL string `json:"redirect_url"`
	}
	for range 2 {
		created := call("POST", origin, "/connector-workspace", "owner", "", `{"connector":"postgresql"}`)
		var entry = workspace
		if created.Code != 200 || json.Unmarshal(created.Body.Bytes(), &entry) != nil || entry.ID == "" || entry.URL != "/app?connection-engine=postgresql#tab-connection" {
			t.Fatalf("unexpected workspace result: %d %s", created.Code, created.Body)
		}
		if workspace.ID != "" && workspace.ID != entry.ID {
			t.Fatal("reopening the same connector created a second workspace")
		}
		workspace = entry
	}
	if reply := call("GET", origin, "/workspace-databases", "owner", workspace.ID, ""); reply.Code != 200 {
		t.Fatalf("owner workspace access returned %d", reply.Code)
	}
	if reply := call("GET", origin, "/workspace-databases", "other", workspace.ID, ""); reply.Code != 403 {
		t.Fatalf("another account got %d, want 403", reply.Code)
	}
}

func TestConnectorWorkspaceLocalOnlyLiveInspection(t *testing.T) {
	const input = `{"engine":"postgresql","config":{"host":"db.example.test"}}`
	for _, allow := range []bool{false, true} {
		d := appRequestDecoder{Decoder: json.NewDecoder(strings.NewReader(input)), hosted: true, liveLocal: allow, path: "/inspect"}
		var request inspection
		if err := d.Decode(&request); (err == nil) != allow {
			t.Fatalf("liveLocal=%t: %v", allow, err)
		}
	}
}
