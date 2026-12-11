package analyzer

import (
	"context"
	"crypto/rand"
	"errors"
	"html/template"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	oidcStateCookie   = "__Host-analyzer-oidc"
	oidcSessionCookie = "__Host-analyzer-session"
)

type oidcLogin struct {
	nonce, verifier string
	expires         time.Time
	connector       string
}

type oidcSession struct {
	username string
	expires  time.Time
}

type hostedOIDC struct {
	config   oauth2.Config
	verifier *oidc.IDTokenVerifier
	google   bool
	mu       sync.Mutex
	logins   map[string]oidcLogin
	sessions map[string]oidcSession
}

func loadHostedOIDC(origin string) (*hostedOIDC, error) {
	id, secret, issuer := os.Getenv("ANALYZER_OIDC_CLIENT_ID"), os.Getenv("ANALYZER_OIDC_CLIENT_SECRET"), os.Getenv("ANALYZER_OIDC_ISSUER")
	return loadOIDCProvider(id, secret, issuer, origin+"/auth/callback")
}

func loadOIDCProvider(id, secret, issuer, callback string) (*hostedOIDC, error) {
	if id == "" && secret == "" && issuer == "" {
		return nil, nil
	}
	if id == "" || secret == "" {
		return nil, errors.New("hosted OpenID Connect requires a client ID and client secret")
	}
	if issuer == "" {
		issuer = "https://accounts.google.com"
	}
	parsed, err := url.Parse(issuer)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("configure a valid HTTPS OpenID Connect issuer")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, errors.New("could not discover the configured OpenID Connect provider")
	}
	endpoint := provider.Endpoint()
	for _, address := range []string{endpoint.AuthURL, endpoint.TokenURL} {
		parsed, err := url.Parse(address)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
			return nil, errors.New("OpenID Connect authorization and token endpoints must use HTTPS")
		}
	}
	return &hostedOIDC{
		config: oauth2.Config{ClientID: id, ClientSecret: secret, RedirectURL: callback,
			Endpoint: endpoint, Scopes: oidcScopes(issuer)},
		verifier: provider.Verifier(&oidc.Config{ClientID: id}),
		google:   issuer == "https://accounts.google.com",
		logins:   make(map[string]oidcLogin), sessions: make(map[string]oidcSession),
	}, nil
}

func oidcScopes(issuer string) []string {
	scopes := []string{oidc.ScopeOpenID}
	if issuer == "https://accounts.google.com" {
		scopes = append(scopes, "email")
	}
	return scopes
}

func setOIDCCookie(w http.ResponseWriter, name, value string, lifetime time.Duration) {
	maxAge := int(lifetime.Seconds())
	if maxAge <= 0 {
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

func oidcCookie(r *http.Request, name string) string {
	cookie, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (a *hostedOIDC) begin(w http.ResponseWriter, r *http.Request, options ...oauth2.AuthCodeOption) {
	now := time.Now()
	state := rand.Text()
	login := oidcLogin{nonce: rand.Text(), verifier: oauth2.GenerateVerifier(), expires: now.Add(5 * time.Minute)}
	if item, ok := liveConnector(r.URL.Query().Get("connector")); ok && a.google {
		login.connector = item.ID
	}
	a.mu.Lock()
	for key, value := range a.logins {
		if !now.Before(value.expires) {
			delete(a.logins, key)
		}
	}
	if len(a.logins) >= 512 {
		a.mu.Unlock()
		http.Error(w, "Sign-in is busy. Try again shortly.", http.StatusTooManyRequests)
		return
	}
	delete(a.logins, oidcCookie(r, oidcStateCookie))
	a.logins[state] = login
	a.mu.Unlock()
	setOIDCCookie(w, oidcStateCookie, state, 5*time.Minute)
	options = append(options, oidc.Nonce(login.nonce), oauth2.S256ChallengeOption(login.verifier))
	http.Redirect(w, r, a.config.AuthCodeURL(state, options...), http.StatusSeeOther)
}

func (a *hostedOIDC) consumeLogin(state string, now time.Time) (oidcLogin, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	login, ok := a.logins[state]
	delete(a.logins, state)
	return login, ok && now.Before(login.expires)
}

func (a *hostedOIDC) callback(w http.ResponseWriter, r *http.Request, accounts map[string]hostedAccount) {
	a.completeLogin(w, r, accounts, a, false)
}

func (a *hostedOIDC) completeLogin(w http.ResponseWriter, r *http.Request, accounts map[string]hostedAccount, sessions *hostedOIDC, corporate bool) {
	state := r.URL.Query().Get("state")
	if state == "" || state != oidcCookie(r, oidcStateCookie) {
		http.Error(w, "Invalid sign-in request. Return to the app and try again.", http.StatusBadRequest)
		return
	}
	login, ok := a.consumeLogin(state, time.Now())
	setOIDCCookie(w, oidcStateCookie, "", 0)
	code := r.URL.Query().Get("code")
	if !ok || code == "" {
		http.Error(w, "Invalid or expired sign-in request. Return to the app and try again.", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	token, err := a.config.Exchange(ctx, code, oauth2.VerifierOption(login.verifier))
	if err != nil {
		http.Error(w, "The identity provider could not complete sign-in.", http.StatusUnauthorized)
		return
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok || len(raw) > 32768 {
		http.Error(w, "The identity provider did not return a valid identity.", http.StatusUnauthorized)
		return
	}
	identity, err := a.verifier.Verify(ctx, raw)
	if err != nil || identity.Nonce != login.nonce || identity.Subject == "" {
		http.Error(w, "The identity provider did not return a valid identity.", http.StatusUnauthorized)
		return
	}
	var mailbox struct {
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
	}
	verifiedGoogleEmail := ""
	if a.google && !corporate && identity.Claims(&mailbox) == nil && mailbox.Verified {
		verifiedGoogleEmail = strings.ToLower(mailbox.Email)
	}
	username := matchOIDCAccount(accounts, identity.Subject, verifiedGoogleEmail, corporate)
	if username == "" {
		http.Error(w, "This identity has no Database Analyzer workspace access.", http.StatusForbidden)
		return
	}
	expires := time.Now().Add(time.Hour)
	if identity.Expiry.Before(expires) {
		expires = identity.Expiry
	}
	if login.connector != "" {
		sessions.issueSession(w, r, username, expires, connectorSetupURL(login.connector))
	} else {
		sessions.issueSession(w, r, username, expires)
	}
}

func matchOIDCAccount(accounts map[string]hostedAccount, subject, email string, corporate bool) string {
	var username string
	for name, account := range accounts {
		mappedSubject := account.OIDCSubject
		if corporate {
			mappedSubject = account.CorporateOIDCSubject
		}
		matchesEmail := !corporate && email != "" && account.GoogleEmail == email
		if (subject != "" && mappedSubject == subject) || matchesEmail {
			if username != "" {
				return ""
			}
			username = name
		}
	}
	return username
}

func (a *hostedOIDC) issueSession(w http.ResponseWriter, r *http.Request, username string, expires time.Time, destination ...string) {
	now := time.Now()
	session := rand.Text()
	a.mu.Lock()
	for key, value := range a.sessions {
		if !now.Before(value.expires) {
			delete(a.sessions, key)
		}
	}
	delete(a.sessions, oidcCookie(r, oidcSessionCookie))
	if len(a.sessions) >= 2048 {
		a.mu.Unlock()
		http.Error(w, "Sign-in is busy. Try again shortly.", http.StatusTooManyRequests)
		return
	}
	a.sessions[session] = oidcSession{username: username, expires: expires}
	a.mu.Unlock()
	setOIDCCookie(w, oidcSessionCookie, session, expires.Sub(now))
	target := "/app"
	if len(destination) > 0 {
		target = destination[0]
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (a *hostedOIDC) username(r *http.Request) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := oidcCookie(r, oidcSessionCookie)
	session, ok := a.sessions[key]
	if !ok || !time.Now().Before(session.expires) {
		delete(a.sessions, key)
		return ""
	}
	return session.username
}

type hostedLoginOptions struct {
	Google, Corporate, Provider, Email, Token     bool
	CorporateForm                                 bool
	Guest, Demo, CanSignOut                       bool
	LocalPassword, PasswordForm, RegisterPassword bool
	Profile                                       record
	Message                                       string
	LocalUsername, GuestURL                       string
	ConnectorID                                   string
	EmailForm                                     string
}

var hostedLoginPage = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en" data-theme="dark"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Account · Database Analyzer</title><link rel="icon" href="/app-icon-192.png"><link rel="stylesheet" href="/login.css">
<script src="/login-theme.js"></script>
<script src="/login-tour.js" defer></script>
<body class="account-body">
<main class="account-layout">
<section class="account-panel{{if and .Guest (not .Profile)}} account-guest-panel{{end}}" aria-labelledby="account-heading">
<div class="account-top">
  <a class="account-brand" href="/login"><img src="/app-icon-192.png" alt="" width="36" height="36">Database Analyzer</a>
  <button class="account-theme" type="button" aria-label="Dark mode" aria-pressed="false" title="Dark mode" hidden>
    <span class="account-moon" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M20 15a8 8 0 0 1-11-11A8 8 0 1 0 20 15Z"/></svg></span><span class="account-sun" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="4"/><path d="M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1 1m12 12 1 1M5 19l1-1M18 6l1-1"/></svg></span>
  </button>
</div>
{{if .PasswordForm}}
<h1 id="account-heading">{{if .RegisterPassword}}Create a local account{{else}}Sign in to your local account{{end}}</h1>
<p class="account-intro">{{if .RegisterPassword}}Set a username and password for your personal workspace on this device.{{else}}Use the username and password you set on this device.{{end}}</p>
{{if .Message}}<p class="account-feedback" role="alert">{{.Message}}</p>{{end}}
<form class="account-password-form" method="post" action="{{if .RegisterPassword}}/auth/local/register{{else}}/auth/local/login{{end}}">
<label>Username <input name="username" autocomplete="username" maxlength="40" required{{if .RegisterPassword}} minlength="3" pattern="[A-Za-z0-9][A-Za-z0-9._\x2D]{2,39}" aria-describedby="local-username-help"{{end}}>{{if .RegisterPassword}}<small id="local-username-help">Use 3–40 letters, numbers, dots, dashes, or underscores. Start with a letter or number.</small>{{end}}</label>
<label>Password <input type="password" name="password" autocomplete="{{if .RegisterPassword}}new-password{{else}}current-password{{end}}" maxlength="256" required{{if .RegisterPassword}} aria-describedby="local-password-help"{{end}}>{{if .RegisterPassword}}<small id="local-password-help">Use at least 12 characters for a strong password.</small>{{end}}</label>
{{if .RegisterPassword}}<label>Confirm password <input type="password" name="password_confirmation" autocomplete="new-password" maxlength="256" required></label>{{end}}
<button class="account-primary" type="submit" data-pending-label="{{if .RegisterPassword}}Creating account…{{else}}Signing in…{{end}}">{{if .RegisterPassword}}Create account{{else}}Sign in{{end}}</button>
</form>
<nav class="account-links" aria-label="Account options"><a href="{{if .RegisterPassword}}/auth/local/login{{else}}/auth/local/register{{end}}">{{if .RegisterPassword}}Already have an account? Sign in{{else}}Create an account{{end}}</a><a href="/login">All sign-in options</a></nav>
{{else if .LocalUsername}}
<h1 id="account-heading">Your local account</h1>
<p class="account-intro">Signed in as {{.LocalUsername}}.</p>
<a class="account-primary" href="/app">Open your workspace <span aria-hidden="true">→</span></a>
<form method="post" action="/auth/local/logout"><button type="submit">Sign out</button></form>
{{else if .EmailForm}}
<h1 id="account-heading">{{if eq .EmailForm "register"}}Create an account{{else}}Sign in with email{{end}}</h1>
<p class="account-intro">{{if eq .EmailForm "register"}}We’ll email a verification link to activate your account.{{else}}We’ll email a link so you can sign in from this device.{{end}}</p>
<form class="account-password-form" method="post" action="{{if eq .EmailForm "register"}}/auth/register{{else}}/auth/email{{end}}">
<fieldset class="account-form-fields">
{{if eq .EmailForm "register"}}
<label>Name <input name="name" autocomplete="name" maxlength="80" required></label>
<label>Account type <select name="kind"><option value="individual">Individual</option><option value="corporate">Corporate</option></select></label>
<label>Organization <input name="organization" autocomplete="organization" maxlength="80" aria-describedby="email-organization-help"><small id="email-organization-help">Required for a corporate account. Leave blank for an individual account.</small></label>
{{end}}
<label>Email address <input name="email" type="email" autocomplete="email" maxlength="254" required></label>
<button class="account-primary" type="submit" data-pending-label="Sending…">{{if eq .EmailForm "register"}}Send verification link{{else}}Send sign-in link{{end}}</button>
</fieldset>
</form>
<nav class="account-links" aria-label="Account options">
<a href="/login">All sign-in options</a>
{{if eq .EmailForm "register"}}<a href="/auth/setup/email">Sign in with email</a>{{else}}<a href="/auth/setup/register">Create an account</a>{{end}}
</nav>
{{else if .CorporateForm}}
<h1 id="account-heading">Corporate single sign-on</h1>
<p class="account-intro" id="corporate-form-status">Enter your work email to continue to your organization’s sign-in page.</p>
{{if .Message}}<p class="account-feedback" role="alert">{{.Message}}</p>{{end}}
<form method="post" action="/auth/setup/corporate">
<label>Work email <input type="email" name="email" autocomplete="email" maxlength="254" aria-describedby="corporate-form-status" required></label>
<button class="account-primary" type="submit">Continue with single sign-on</button>
</form>
<nav class="account-links" aria-label="Account options"><a href="/login">All sign-in options</a></nav>
{{else if .Profile}}
<h1 id="account-heading">Your profile</h1>
<p class="account-intro">{{.Profile.username}} · {{if eq .Profile.type "corporate"}}Corporate · {{.Profile.organization}}{{else}}Individual{{end}}</p>
<form method="post" action="/login">
<label>Display name <input name="display_name" autocomplete="name" value="{{.Profile.display_name}}" maxlength="80" required></label>
<button type="submit">Save display name</button>
</form>
{{if .Message}}<p class="account-feedback" role="status">{{.Message}}</p>{{end}}
{{if .CanSignOut}}<form method="post" action="/auth/logout"><button type="submit">Sign out</button></form>{{end}}
<p><a href="/app">Return to Database Analyzer</a></p>
{{else}}
<h1 id="account-heading">{{if .Guest}}Open your workspace{{else}}Sign in to Database Analyzer{{end}}</h1>
{{if .Guest}}
<p class="account-intro">{{if .Demo}}Explore the public demo without an account.{{else}}Connect databases, run queries, and build reports in your local workspace.{{end}}</p>
<a class="account-primary" href="{{if .GuestURL}}{{.GuestURL}}{{else}}/app{{end}}">Continue as guest <span aria-hidden="true">→</span></a>
{{end}}
{{if or .LocalPassword .Email .Google .Provider .Corporate .Token}}
{{if .Guest}}<h2 class="account-options-heading">Account access</h2>{{end}}
<ul class="account-options">
{{if or .LocalPassword .Email}}<li><span class="account-option-icon" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="5" width="18" height="14" rx="2"/><path d="m3 7 9 6 9-6"/></svg></span><a href="{{if .LocalPassword}}/auth/local/login{{else}}/auth/email{{end}}">{{if .LocalPassword}}Sign in with a password<small>Use your local account</small>{{else}}Sign in with email{{end}}</a></li>
<li><span class="account-option-icon" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M12 5v14M5 12h14"/></svg></span><a href="{{if .LocalPassword}}/auth/local/register{{else}}/auth/register{{end}}">Create an account{{if .LocalPassword}}<small>Create a local workspace</small>{{end}}</a></li>{{end}}
{{if .Google}}<li><span class="account-option-icon" aria-hidden="true">G</span><a href="/auth/login{{if .ConnectorID}}?connector={{.ConnectorID}}{{end}}">Continue with Google</a></li>{{end}}
{{if or .Corporate (and .Provider (not .Google))}}<li><span class="account-option-icon" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="5" y="3" width="14" height="18" rx="2"/><path d="M9 8h.01M15 8h.01M9 12h.01M15 12h.01M10 21v-5h4v5"/></svg></span><a href="/auth/setup/corporate">Corporate single sign-on</a></li>{{end}}
{{if .Token}}<li><span class="account-option-icon" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="15" r="4"/><path d="m11 12 8-8m-2 2 3 3m-6 0 3 3"/></svg></span><a href="/auth/token">Sign in with an access token</a></li>{{end}}
</ul>
{{end}}
{{end}}
<button type="button" id="account-tour-open" aria-haspopup="dialog" hidden>View feature tour</button>
</section>
<aside class="account-art account-tour" aria-labelledby="account-tour-title">
  <div class="account-showcase">
    <header class="account-tour-header">
      <h2 id="account-tour-title">Explore the workspace</h2>
      <p>Browse actual Database Analyzer screens using demo data.</p>
    </header>
    <div id="account-tour-slide" class="account-illustration account-tour-frame" role="group" aria-roledescription="slide" aria-label="Workspace overview">
      <img id="account-tour-image" src="/tour/00.webp" width="1259" height="794" alt="Database Analyzer workspace home">
    </div>
    <div class="account-tour-controls" hidden>
      <button type="button" id="account-tour-previous" aria-label="Previous feature" aria-controls="account-tour-slide">←</button>
      <p id="account-tour-status"><strong>Workspace overview</strong><span>1 / 24</span></p>
      <button type="button" id="account-tour-next" aria-label="Next feature" aria-controls="account-tour-slide">→</button>
      <button type="button" id="account-tour-rotation">Pause</button>
    </div>
    <div id="account-tour-dots" class="account-tour-dots" role="group" aria-label="Choose a feature slide" hidden></div>
  </div>
</aside>
<dialog id="account-tour-dialog" aria-labelledby="account-tour-title">
  <form method="dialog"><button type="submit">Close tour</button></form>
</dialog>
</main></body></html>`))

func renderHostedLogin(w http.ResponseWriter, options hostedLoginOptions) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = hostedLoginPage.Execute(w, options)
}

func serveAuthSetup(w http.ResponseWriter, r *http.Request, emailEnabled, googleEnabled bool) bool {
	target := "/login"
	switch r.URL.Path {
	case "/auth/setup/email":
		if emailEnabled {
			target = "/auth/email"
		}
	case "/auth/setup/register":
		if emailEnabled {
			target = "/auth/register"
		}
	case "/auth/setup/google":
		if googleEnabled {
			target = "/auth/login"
		}
	case "/auth/setup/token":
	default:
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
		return true
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
	return true
}

func serveCorporateForm(w http.ResponseWriter, r *http.Request, policy *hostedPolicy, sameOrigin bool) {
	var provider *hostedOIDC
	if policy != nil {
		provider = policy.corporate
		if provider == nil && policy.oidc != nil && !policy.oidc.google && policy.oidc.config.ClientID != "" {
			provider = policy.oidc
		}
	}
	options := hostedLoginOptions{CorporateForm: true}
	w.Header().Set("Referrer-Policy", "no-referrer")
	switch r.Method {
	case http.MethodGet:
		if provider == nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		renderHostedLogin(w, options)
	case http.MethodPost:
		if !sameOrigin {
			http.Error(w, "Invalid sign-in request.", http.StatusForbidden)
			return
		}
		if provider == nil {
			http.Error(w, "Corporate single sign-on is unavailable.", http.StatusServiceUnavailable)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid sign-in request.", http.StatusBadRequest)
			return
		}
		email := strings.TrimSpace(r.PostForm.Get("email"))
		address, err := mail.ParseAddress(email)
		if err != nil || len(email) > 254 || address.Address != email {
			options.Message = "Enter a valid work email address."
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			renderHostedLogin(w, options)
			return
		}
		provider.begin(w, r, oauth2.SetAuthURLParam("login_hint", email))
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
	}
}

func (p *hostedPolicy) serveOIDC(w http.ResponseWriter, r *http.Request, sameOrigin bool) bool {
	if p.oidc == nil {
		return false
	}
	switch r.URL.Path {
	case "/auth/login", "/auth/callback", "/auth/corporate/login", "/auth/corporate/callback", "/auth/token", "/auth/logout":
		w.Header().Set("Referrer-Policy", "no-referrer")
	default:
		return false
	}
	if r.Method == http.MethodGet {
		switch r.URL.Path {
		case "/auth/corporate/login", "/auth/corporate/callback":
			if p.corporate == nil {
				http.NotFound(w, r)
				return true
			}
			if r.URL.Path == "/auth/corporate/login" {
				p.corporate.begin(w, r)
			} else {
				p.corporate.completeLogin(w, r, p.accounts, p.oidc, true)
			}
			return true
		case "/auth/login":
			if p.oidc.config.ClientID == "" {
				http.NotFound(w, r)
				return true
			}
			p.oidc.begin(w, r)
			return true
		case "/auth/callback":
			if p.oidc.config.ClientID == "" {
				http.NotFound(w, r)
				return true
			}
			p.oidc.callback(w, r, p.accounts)
			return true
		case "/auth/token":
			return false
		}
	}
	if r.Method == http.MethodPost && r.URL.Path == "/auth/logout" {
		if !sameOrigin {
			http.Error(w, "Invalid sign-out request.", http.StatusForbidden)
			return true
		}
		p.oidc.mu.Lock()
		delete(p.oidc.sessions, oidcCookie(r, oidcSessionCookie))
		p.oidc.mu.Unlock()
		setOIDCCookie(w, oidcSessionCookie, "", 0)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return true
	}
	http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
	return true
}
