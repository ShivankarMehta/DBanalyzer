package analyzer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRenderDemoBootstrap(t *testing.T) {
	t.Setenv("ANALYZER_RENDER_DEMO", "1")
	t.Setenv("RENDER_EXTERNAL_URL", "https://demo.onrender.com")
	policy, err := loadHostedPolicy()
	if err != nil || !policy.publicDemo {
		t.Fatalf("public demo configuration failed: %v", err)
	}
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	for range 2 {
		if err := state.prepareRenderDemo(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := state.workspaceAIConfig(t.Context(), renderDemoWorkspace); err != nil {
		t.Fatal(err)
	}
	app := handlerWithPolicy("10000", policy, state)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodGet, "/", "", 303},
		{http.MethodGet, "/login", "", 200},
		{http.MethodGet, "/app", "", 200},
		{http.MethodPost, "/inspect", `{"engine":"demo"}`, 200},
		{http.MethodPost, "/inspect", `{"engine":"mysql"}`, 400},
		{http.MethodPost, "/workspace", "{}", 403},
		{http.MethodPost, "/database-runner", "{}", 403},
		{http.MethodPost, "/export-jobs", "{}", 403},
	} {
		req := httptest.NewRequest(tc.method, policy.origin+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Origin", policy.origin)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Errorf("%s %s returned %d, want %d", tc.method, tc.path, w.Code, tc.status)
		}
	}
}

func TestHostedWorkspaceAccess(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.db.Close() })
	ctx := context.Background()
	profile, err := state.createWorkspaceEntry(ctx, localWorkspaceRequest{Action: "profile", Name: "Operator"})
	if err != nil {
		t.Fatal(err)
	}
	workspace := func(name string) string {
		t.Helper()
		entry, err := state.createWorkspaceEntry(ctx, localWorkspaceRequest{Action: "workspace", Name: name, Owner: profile["id"].(string)})
		if err != nil {
			t.Fatal(err)
		}
		return entry["id"].(string)
	}
	assigned, other := workspace("Assigned"), workspace("Other")
	token := strings.Repeat("ab", 32)
	digest := sha256.Sum256([]byte(token))
	corporateToken := strings.Repeat("ef", 32)
	corporateDigest := sha256.Sum256([]byte(corporateToken))
	policy := &hostedPolicy{origin: "https://db.example.test", accounts: map[string]hostedAccount{
		"analyst": {PasswordSHA256: hex.EncodeToString(digest[:]), Workspaces: []string{assigned}},
		"member":  {PasswordSHA256: hex.EncodeToString(corporateDigest[:]), Workspaces: []string{assigned}, Type: "corporate", Organization: "Example Company"},
	}}
	app := handlerWithPolicy("8806", policy, state)
	requestAs := func(username, method, path, password, workspaceID, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, policy.origin+path, strings.NewReader(body))
		if password != "" {
			r.SetBasicAuth(username, password)
		}
		r.Header.Set("X-Analyzer-Workspace", workspaceID)
		r.Header.Set("Origin", policy.origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	request := func(method, path, password, workspaceID, body string) *httptest.ResponseRecorder {
		return requestAs("analyst", method, path, password, workspaceID, body)
	}
	if w := request(http.MethodGet, "/app", "", "", ""); w.Code != 401 || w.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("unauthenticated page returned %d without a usable challenge", w.Code)
	}
	if w := request(http.MethodGet, "/workspace", strings.Repeat("cd", 32), assigned, ""); w.Code != 401 {
		t.Fatalf("invalid credentials returned %d", w.Code)
	}
	if w := request(http.MethodGet, "/workspace", token, other, ""); w.Code != 403 {
		t.Fatalf("unassigned workspace returned %d", w.Code)
	}
	w := request(http.MethodGet, "/local-workspaces", token, other, "")
	var directory localWorkspaceDirectory
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &directory) != nil || !directory.Managed ||
		directory.DefaultWorkspace != assigned || len(directory.Workspaces) != 1 || directory.Workspaces[0].ID != assigned {
		t.Fatalf("expected the assigned workspace only, got %d %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodPost, "/inspect", token, assigned, `{"engine":"mysql","config":{}}`); w.Code != 400 {
		t.Fatalf("unconfigured connector returned %d", w.Code)
	}
	if w := request(http.MethodPost, "/inspect", token, assigned, `{"engine":"demo","config":{}}`); w.Code != 200 {
		t.Fatalf("built-in demo returned %d: %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodPost, "/health-monitor", token, assigned, "{}"); w.Code != 403 {
		t.Fatalf("unavailable hosted action returned %d", w.Code)
	}
	if w := request(http.MethodGet, "/account-profile", "", "", ""); w.Code != 401 {
		t.Fatalf("anonymous profile returned %d", w.Code)
	}
	if w := requestAs("member", http.MethodGet, "/account-profile", token, assigned, ""); w.Code != 401 {
		t.Fatalf("another account's credential returned %d", w.Code)
	}
	if w := request(http.MethodPost, "/account-profile", token, assigned, `{"display_name":"My profile","type":"corporate"}`); w.Code != 400 {
		t.Fatalf("account type mutation returned %d", w.Code)
	}
	if w := request(http.MethodPost, "/account-profile", token, assigned, `{"display_name":"My profile"}`); w.Code != 200 {
		t.Fatalf("profile update returned %d", w.Code)
	}
	for _, tc := range []struct{ username, token, displayName, kind, organization string }{
		{"analyst", token, "My profile", "individual", ""},
		{"member", corporateToken, "member", "corporate", "Example Company"},
	} {
		w := requestAs(tc.username, http.MethodGet, "/account-profile", tc.token, assigned, "")
		var profile record
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &profile) != nil ||
			profile["display_name"] != tc.displayName || profile["type"] != tc.kind || profile["organization"] != tc.organization ||
			profile["password_sha256"] != nil {
			t.Fatalf("unexpected signed-in profile: %s", w.Body.String())
		}
	}
}
