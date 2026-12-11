package analyzer

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

func TestHostedOIDCLoginAndSession(t *testing.T) {
	auth := &hostedOIDC{
		google: true,
		config: oauth2.Config{ClientID: "test-client", Endpoint: oauth2.Endpoint{
			AuthURL: "https://identity.example.test/authorize",
		}},
		logins: make(map[string]oidcLogin), sessions: make(map[string]oidcSession),
	}
	policy := &hostedPolicy{
		origin:   "https://analyzer.example.test",
		oidc:     auth,
		accounts: map[string]hostedAccount{"member": {Workspaces: []string{"assigned"}, OIDCSubject: "subject"}},
	}
	app := handlerWithPolicy("8806", policy)
	request := func(method, path string, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, policy.origin+path, nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	w := request("GET", "/login", nil, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Continue with Google") {
		t.Fatalf("login page returned %d", w.Code)
	}
	w = request("GET", "/auth/login", nil, "")
	location, err := url.Parse(w.Header().Get("Location"))
	cookies := w.Result().Cookies()
	if err != nil || w.Code != 303 || len(cookies) != 1 {
		t.Fatalf("login initiation returned %d", w.Code)
	}
	cookie := cookies[0]
	query := location.Query()
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode ||
		query.Get("state") != cookie.Value || query.Get("nonce") == "" ||
		query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" {
		t.Fatal("missing OIDC request or cookie protections")
	}
	if w = request("GET", "/auth/callback?state="+cookie.Value, nil, ""); w.Code != 400 {
		t.Fatalf("callback without its cookie returned %d", w.Code)
	}
	if _, ok := auth.consumeLogin(cookie.Value, time.Now()); !ok {
		t.Fatal("pending sign-in was lost")
	}
	if _, ok := auth.consumeLogin(cookie.Value, time.Now()); ok {
		t.Fatal("sign-in state was reusable")
	}
	w = httptest.NewRecorder()
	auth.issueSession(w, httptest.NewRequest("GET", policy.origin, nil), "member", time.Now().Add(time.Hour))
	session := w.Result().Cookies()[0]
	r := httptest.NewRequest("GET", policy.origin, nil)
	r.AddCookie(session)
	username, account, signedIn := policy.authenticate(r)
	if !signedIn || username != "member" || !account.allows("assigned") || account.allows("other") {
		t.Fatal("session did not preserve the account's workspace permissions")
	}
	if w = request("POST", "/auth/logout", session, "https://unrelated.example.test"); w.Code != 403 {
		t.Fatalf("sign-out from another origin returned %d", w.Code)
	}
	if w = request("POST", "/auth/logout", session, policy.origin); w.Code != 303 {
		t.Fatalf("sign-out returned %d", w.Code)
	}
	if _, _, signedIn := policy.authenticate(r); signedIn {
		t.Fatal("sign-out kept the session valid")
	}
}

func TestHostedOIDCCallbackAcceptsAssignedIdentity(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const issuer = "https://identity.example.test"
	const client = "test-client"
	const nonce = "test-nonce"
	const verifier = "test-verifier"
	subject := "assigned-subject"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil || r.Form.Get("code_verifier") != verifier {
			http.Error(w, "invalid exchange", http.StatusBadRequest)
			return
		}
		claims, err := json.Marshal(map[string]any{
			"iss": issuer, "aud": client, "sub": subject, "nonce": nonce,
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		})
		if err != nil {
			t.Error(err)
			return
		}
		encode := base64.RawURLEncoding.EncodeToString
		signed := encode([]byte(`{"alg":"EdDSA"}`)) + "." + encode(claims)
		token := signed + "." + encode(ed25519.Sign(privateKey, []byte(signed)))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "test-token", "id_token": token})
	}))
	defer provider.Close()
	auth := &hostedOIDC{
		config: oauth2.Config{ClientID: client, Endpoint: oauth2.Endpoint{
			TokenURL: provider.URL, AuthStyle: oauth2.AuthStyleInHeader,
		}},
		verifier: oidc.NewVerifier(issuer, &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{publicKey}},
			&oidc.Config{ClientID: client, SupportedSigningAlgs: []string{"EdDSA"}}),
		logins: make(map[string]oidcLogin), sessions: make(map[string]oidcSession),
	}
	accounts := map[string]hostedAccount{"member": {OIDCSubject: subject}}
	callback := func() *httptest.ResponseRecorder {
		auth.logins["state"] = oidcLogin{nonce: nonce, verifier: verifier, expires: time.Now().Add(time.Minute)}
		r := httptest.NewRequest("GET", "/auth/callback?code=code&state=state", nil)
		r.AddCookie(&http.Cookie{Name: oidcStateCookie, Value: "state"})
		w := httptest.NewRecorder()
		auth.callback(w, r, accounts)
		return w
	}
	if w := callback(); w.Code != 303 || len(w.Result().Cookies()) != 2 {
		t.Fatalf("assigned identity returned %d", w.Code)
	}
	delete(accounts, "member")
	if w := callback(); w.Code != 403 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("unassigned identity returned %d", w.Code)
	}
}

func TestCorporateFormUsesConfiguredProvider(t *testing.T) {
	const origin = "https://analyzer.example.test"
	const path = "/auth/setup/corporate"
	provider := &hostedOIDC{
		config: oauth2.Config{ClientID: "corporate-client", Endpoint: oauth2.Endpoint{
			AuthURL: "https://identity.example.test/authorize",
		}},
		logins: make(map[string]oidcLogin),
	}
	for _, tc := range []struct {
		name, method, requestOrigin, email string
		provider                           *hostedOIDC
		status                             int
	}{
		{"provider unavailable", "GET", "", "", nil, 303},
		{"configured form", "GET", "", "", provider, 200},
		{"configured provider", "POST", origin, "member@example.test", provider, 303},
		{"cross origin", "POST", "https://other.example.test", "member@example.test", provider, 403},
		{"invalid email", "POST", origin, "invalid", provider, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, origin+path, strings.NewReader(url.Values{"email": {tc.email}}.Encode()))
			r.Header.Set("Origin", tc.requestOrigin)
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			handlerWithPolicy("8806", &hostedPolicy{origin: origin, corporate: tc.provider}).ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d", w.Code, tc.status)
			}
			if tc.status == http.StatusSeeOther {
				if tc.provider == nil {
					if w.Header().Get("Location") != "/login" {
						t.Fatal("expected redirect to sign-in for an unavailable provider")
					}
					return
				}
				location, err := url.Parse(w.Header().Get("Location"))
				if err != nil || location.Host != "identity.example.test" || location.Query().Get("login_hint") != tc.email {
					t.Fatal("expected login hint on configured identity provider redirect")
				}
			}
			if tc.method == "GET" {
				html := w.Body.String()
				if !strings.Contains(html, `name="email" autocomplete="email" maxlength="254" aria-describedby="corporate-form-status" required>`) ||
					!strings.Contains(html, `type="submit">Continue with single sign-on`) {
					t.Fatal("expected the enabled corporate form")
				}
			}
		})
	}
}
