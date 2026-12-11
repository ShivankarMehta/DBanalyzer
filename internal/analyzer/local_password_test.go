package analyzer

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestLocalPasswordRegistrationAndSignIn(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	app := handler("8806", state)
	const origin = "http://localhost:8806"
	call := func(method, path string, values url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, origin+path, strings.NewReader(values.Encode()))
		if method == "POST" {
			req.Header.Set("Origin", origin)
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		return w
	}
	for path, label := range map[string]string{"/auth/setup/email": "Sign in to your local account", "/auth/setup/register": "Create a local account"} {
		w := call("GET", path, nil, nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), label) {
			t.Fatalf("%s did not show its form", path)
		}
	}
	form := url.Values{"username": {"fixture-owner"}, "password": {"fixture-password-123"}, "password_confirmation": {"fixture-password-123"}}
	registered := call("POST", "/auth/local/register", form, nil)
	if registered.Code != 303 || len(registered.Result().Cookies()) != 1 {
		t.Fatalf("registration failed: %d", registered.Code)
	}
	session := registered.Result().Cookies()[0]
	var directory localWorkspaceDirectory
	w := call("GET", "/local-workspaces", nil, session)
	if json.Unmarshal(w.Body.Bytes(), &directory) != nil || len(directory.Workspaces) != 1 || !directory.Managed {
		t.Fatalf("unexpected account workspace directory: %s", w.Body)
	}
	guest := call("GET", "/local-workspaces", nil, nil)
	if strings.Contains(guest.Body.String(), directory.Workspaces[0].ID) {
		t.Fatal("account workspace was visible to guest")
	}
	req := httptest.NewRequest(http.MethodGet, origin+"/workspace", nil)
	req.Header.Set("X-Analyzer-Workspace", directory.Workspaces[0].ID)
	blocked := httptest.NewRecorder()
	app.ServeHTTP(blocked, req)
	if blocked.Code != 403 {
		t.Fatalf("guest scope was not blocked: %d", blocked.Code)
	}
	if w = call("POST", "/auth/local/logout", nil, session); w.Code != 303 {
		t.Fatal("sign-out failed")
	}
	if w = call("GET", "/login", nil, session); strings.Contains(w.Body.String(), "Signed in as fixture-owner") {
		t.Fatal("session not revoked")
	}
	if w = call("POST", "/auth/local/login", url.Values{"username": {"fixture-owner"}, "password": {"wrong-password-123"}}, nil); !strings.Contains(w.Body.String(), "incorrect") {
		t.Fatal("incorrect password was not rejected")
	}
	if w = call("POST", "/auth/local/login", form, nil); w.Code != 303 {
		t.Fatalf("sign-in failed: %d", w.Code)
	}
}
