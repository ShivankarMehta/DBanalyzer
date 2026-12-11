package analyzer

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalGoogleConfigurationRequiresCredentials(t *testing.T) {
	for _, key := range []string{"ANALYZER_RENDER_DEMO", "RENDER", "ANALYZER_PUBLIC_ORIGIN", "ANALYZER_ACCOUNTS_FILE",
		"ANALYZER_AUTH_SMTP_HOST", "ANALYZER_OIDC_ISSUER", "ANALYZER_OIDC_CLIENT_ID", "ANALYZER_OIDC_CLIENT_SECRET",
		"ANALYZER_CORPORATE_OIDC_CLIENT_ID", "ANALYZER_CORPORATE_OIDC_CLIENT_SECRET", "ANALYZER_CORPORATE_OIDC_ISSUER"} {
		t.Setenv(key, "")
	}
	t.Setenv("ANALYZER_LOCAL_GOOGLE_OAUTH", "1")
	if _, err := loadHostedPolicy(); err == nil || !strings.Contains(err.Error(), "approved accounts file") {
		t.Fatalf("expected missing credentials error, got %v", err)
	}
	t.Setenv("RENDER", "true")
	if _, err := loadHostedPolicy(); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("expected Render to reject loopback OAuth, got %v", err)
	}
}

func TestLocalGoogleLoginUsesCanonicalCallbackHost(t *testing.T) {
	app := handlerWithPolicy("8806", &hostedPolicy{origin: "http://localhost:8806", localGoogle: true})
	for _, path := range []string{"/login", "/auth/login"} {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8806"+path, nil))
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "http://localhost:8806"+path {
			t.Fatalf("%s: status %d, location %q", path, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestGoogleEmailMappingFailsClosed(t *testing.T) {
	accounts := map[string]hostedAccount{"google-user": {GoogleEmail: "owner@example.invalid"}, "subject-user": {OIDCSubject: "other-subject"}}
	if got := matchOIDCAccount(accounts, "google-subject", "owner@example.invalid", false); got != "google-user" {
		t.Fatalf("unexpected account %q", got)
	}
	if got := matchOIDCAccount(accounts, "google-subject", "", false); got != "" {
		t.Fatal("matched a missing verified mailbox")
	}
	if got := matchOIDCAccount(accounts, "google-subject", "owner@example.invalid", true); got != "" {
		t.Fatal("matched a Google mailbox on the corporate route")
	}
	if got := matchOIDCAccount(accounts, "other-subject", "owner@example.invalid", false); got != "" {
		t.Fatal("accepted conflicting account matches")
	}
}

func TestLocalGoogleGuestUsesDemoPolicy(t *testing.T) {
	const privateOrigin = "http://localhost:8806"
	const guestOrigin = "http://127.0.0.1:8806"
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.db.Close() })
	if err := state.prepareRenderDemo(t.Context()); err != nil {
		t.Fatal(err)
	}
	private := handlerWithPolicy("8806", &hostedPolicy{origin: privateOrigin, localGoogle: true})
	app := withLocalGoogleGuest("8806", private, state)
	for _, tc := range []struct {
		method, origin, path, body string
		status                     int
		contains                   string
	}{
		{"GET", privateOrigin, "/login", "", 200, guestOrigin + "/app"},
		{"GET", privateOrigin, "/workspace", "", 401, ""},
		{"GET", guestOrigin, "/app", "", 200, ""},
		{"GET", guestOrigin, "/connectors?view=catalog", "", 200, `"id":"postgresql"`},
		{"POST", guestOrigin, "/inspect", `{"engine":"demo"}`, 200, ""},
		{"POST", guestOrigin, "/database-runner", "{}", 403, ""},
	} {
		r := httptest.NewRequest(tc.method, tc.origin+tc.path, strings.NewReader(tc.body))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.contains) {
			t.Errorf("%s %s%s returned %d, want %d with %q", tc.method, tc.origin, tc.path, w.Code, tc.status, tc.contains)
		}
	}
}
