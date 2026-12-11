package analyzer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestHostedEmailRegistrationAndSignIn(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	const origin = "https://analyzer.example.test"
	var link string
	deliveries := 0
	policy := &hostedPolicy{origin: origin,
		oidc: &hostedOIDC{sessions: make(map[string]oidcSession)},
		email: &hostedEmail{send: func(_ context.Context, recipient, address string) error {
			if recipient != "person@example.test" {
				t.Errorf("unexpected recipient %s", recipient)
			}
			deliveries++
			link = address
			return nil
		}},
	}
	app := handlerWithPolicy("8806", policy, state)
	request := func(method, path string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, origin+path, strings.NewReader(form.Encode()))
		if method == "POST" {
			r.Header.Set("Origin", origin)
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	if w := request("GET", "/login", nil, nil); w.Code != 200 ||
		!strings.Contains(w.Body.String(), "Create an account") || !strings.Contains(w.Body.String(), "Sign in with email") {
		t.Fatalf("standalone sign-in page returned %d", w.Code)
	}
	for path, label := range map[string]string{"/auth/email": "Send sign-in link", "/auth/register": "Send verification link"} {
		w := request("GET", path, nil, nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), label) || strings.Contains(w.Body.String(), "account-form-fields\" disabled") {
			t.Fatalf("%s did not show the enabled email form", path)
		}
	}
	form := url.Values{"email": {"person@example.test"}, "kind": {"corporate"}, "organization": {"Example"}, "name": {"Test Person"}}
	if w := request("POST", "/auth/register", form, nil); w.Code != 200 || deliveries != 1 {
		t.Fatalf("registration request returned %d with %d deliveries", w.Code, deliveries)
	}
	request("POST", "/auth/register", form, nil)
	if deliveries != 1 {
		t.Fatal("duplicate registration link was sent during cooldown")
	}
	if _, err := state.emailAccount(context.Background(), "email/person@example.test"); err == nil {
		t.Fatal("account was activated before verification")
	}
	confirm := func() (*httptest.ResponseRecorder, *http.Cookie, url.Values) {
		t.Helper()
		address, err := url.Parse(link)
		if err != nil || address.Host != "analyzer.example.test" {
			t.Fatal("verification URL did not use the hosted origin")
		}
		w := request("GET", address.RequestURI(), nil, nil)
		cookies := w.Result().Cookies()
		if w.Code != 303 || w.Header().Get("Location") != "/auth/verify" || len(cookies) != 1 || !cookies[0].Secure {
			t.Fatalf("verification link returned %d without a secure redirect", w.Code)
		}
		cookie := cookies[0]
		if w := request("GET", "/auth/verify", nil, cookie); w.Code != 200 || !strings.Contains(w.Body.String(), "person@example.test") {
			t.Fatalf("confirmation page returned %d", w.Code)
		}
		proof := url.Values{"proof": {emailDigest(cookie.Value)}}
		return request("POST", "/auth/verify", proof, cookie), cookie, proof
	}
	w, cookie, proof := confirm()
	if w.Code != 303 || len(w.Result().Cookies()) != 2 {
		t.Fatalf("account activation returned %d", w.Code)
	}
	session := w.Result().Cookies()[1]
	if w := request("GET", "/login", nil, session); w.Code != 200 || !strings.Contains(w.Body.String(), "Your profile") {
		t.Fatalf("standalone profile returned %d", w.Code)
	}
	if w := request("POST", "/login", url.Values{"display_name": {"Updated Person"}}, session); w.Code != 200 ||
		!strings.Contains(w.Body.String(), "Display name saved.") || !strings.Contains(w.Body.String(), "Updated Person") {
		t.Fatalf("profile update returned %d", w.Code)
	}
	if w := request("GET", "/account-profile", nil, session); w.Code != 200 || !strings.Contains(w.Body.String(), "Example") {
		t.Fatalf("verified profile returned %d", w.Code)
	}
	unassigned := httptest.NewRequest("GET", origin+"/account-profile", nil)
	unassigned.AddCookie(session)
	unassigned.Header.Set("X-Analyzer-Workspace", "00000000000000000000000000000001")
	denied := httptest.NewRecorder()
	app.ServeHTTP(denied, unassigned)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("unassigned workspace returned %d", denied.Code)
	}
	if w := request("POST", "/auth/verify", proof, cookie); w.Code != 400 {
		t.Fatalf("a used link returned %d", w.Code)
	}
	if w := request("POST", "/auth/logout", nil, session); w.Code != 303 {
		t.Fatalf("sign-out returned %d", w.Code)
	}
	if w := request("GET", "/account-profile", nil, session); w.Code != 401 {
		t.Fatalf("signed-out session returned %d", w.Code)
	}
	if w := request("POST", "/auth/email", url.Values{"email": {"person@example.test"}}, nil); w.Code != 200 || deliveries != 2 {
		t.Fatalf("email sign-in returned %d with %d deliveries", w.Code, deliveries)
	}
	if w, _, _ := confirm(); w.Code != 303 {
		t.Fatalf("email sign-in confirmation returned %d", w.Code)
	}
	now := time.Now()
	token, err := state.issueEmailLink(context.Background(), emailRegistration{
		email: "expired@example.test", purpose: "register", name: "Expired", kind: "individual",
	}, now.Add(-emailLinkLifetime))
	if err != nil || token == "" {
		t.Fatal("could not set up an expired link")
	}
	if _, err := state.redeemEmailLink(context.Background(), token, now); err == nil {
		t.Fatal("expired link was accepted")
	}
}

func TestUnavailableEmailSetupReturnsToSignIn(t *testing.T) {
	app := handlerWithPolicy("8806", &hostedPolicy{origin: "http://localhost:8806", localGoogle: true})
	for _, path := range []string{"/auth/setup/email", "/auth/setup/register"} {
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost:8806"+path, nil))
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Fatalf("%s did not redirect to sign-in (status %d)", path, w.Code)
		}
	}
}
