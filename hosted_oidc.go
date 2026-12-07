package main

import (
	"context"
	"crypto/rand"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"os"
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
		config: oauth2.Config{ClientID: id, ClientSecret: secret, RedirectURL: origin + "/auth/callback",
			Endpoint: endpoint, Scopes: []string{oidc.ScopeOpenID}},
		verifier: provider.Verifier(&oidc.Config{ClientID: id}),
		google:   issuer == "https://accounts.google.com",
		logins:   make(map[string]oidcLogin), sessions: make(map[string]oidcSession),
	}, nil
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

func (a *hostedOIDC) begin(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	state := rand.Text()
	login := oidcLogin{nonce: rand.Text(), verifier: oauth2.GenerateVerifier(), expires: now.Add(5 * time.Minute)}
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
	http.Redirect(w, r, a.config.AuthCodeURL(state, oidc.Nonce(login.nonce), oauth2.S256ChallengeOption(login.verifier)), http.StatusSeeOther)
}

func (a *hostedOIDC) consumeLogin(state string, now time.Time) (oidcLogin, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	login, ok := a.logins[state]
	delete(a.logins, state)
	return login, ok && now.Before(login.expires)
}

func (a *hostedOIDC) callback(w http.ResponseWriter, r *http.Request, accounts map[string]hostedAccount) {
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
	var username string
	for name, account := range accounts {
		if account.OIDCSubject == identity.Subject {
			username = name
			break
		}
	}
	if username == "" {
		http.Error(w, "This identity has no Database Analyzer workspace access.", http.StatusForbidden)
		return
	}
	expires := time.Now().Add(time.Hour)
	if identity.Expiry.Before(expires) {
		expires = identity.Expiry
	}
	a.issueSession(w, r, username, expires)
}

func (a *hostedOIDC) issueSession(w http.ResponseWriter, r *http.Request, username string, expires time.Time) {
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
	http.Redirect(w, r, "/app", http.StatusSeeOther)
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
	Google, Provider, Email, Token bool
	Guest, Demo, CanSignOut        bool
	Profile                        record
	Message                        string
}

var hostedLoginPage = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en" data-theme="light"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Account · Database Analyzer</title><link rel="icon" href="/app-icon-192.png"><link rel="stylesheet" href="/login.css">
<script src="/login-theme.js"></script>
<script src="/login-tour.js" defer></script>
<body class="account-body">
<main class="account-layout">
<section class="account-panel{{if and .Guest (not .Profile)}} account-guest-panel{{end}}" aria-labelledby="account-heading">
<div class="account-top">
  <a class="account-brand" href="/login"><img src="/app-icon-192.png" alt="" width="36" height="36">Database Analyzer</a>
  <button class="account-theme" type="button" aria-label="Dark mode" aria-pressed="false" title="Dark mode" hidden>
    <span class="account-moon" aria-hidden="true">☾</span><span class="account-sun" aria-hidden="true">☀</span>
  </button>
</div>
{{if .Profile}}
<h1 id="account-heading">Your profile</h1>
<p class="account-intro">{{.Profile.username}} · {{if eq .Profile.type "corporate"}}Corporate · {{.Profile.organization}}{{else}}Individual{{end}}</p>
<form method="post" action="/login">
<label>Display name <input name="display_name" autocomplete="name" value="{{.Profile.display_name}}" maxlength="80" required></label>
<button type="submit">Save display name</button>
</form>
{{if .Message}}<p role="status">{{.Message}}</p>{{end}}
{{if .CanSignOut}}<form method="post" action="/auth/logout"><button type="submit">Sign out</button></form>{{end}}
<p><a href="/app">Return to Database Analyzer</a></p>
{{else}}
<h1 id="account-heading">{{if .Guest}}Open your workspace{{else}}Sign in to Database Analyzer{{end}}</h1>
{{if .Guest}}
<p class="account-intro">{{if .Demo}}Explore the public demo without an account.{{else}}Connect databases, run queries, and build reports in your local workspace.{{end}}</p>
<a class="account-primary" href="/app">Continue as guest <span aria-hidden="true">→</span></a>
<h2 class="account-options-heading">Account access</h2>
{{if not (or .Email .Provider .Token)}}<p class="account-options-note">Account sign-in requires setup. Guest access is ready to use.</p>{{end}}
{{end}}
<ul class="account-options">
<li><span class="account-option-icon" aria-hidden="true">✉</span>{{if .Email}}<a href="/auth/email">Sign in with email</a>{{else}}<span>Sign in with email<small>Requires a configured email service</small></span>{{end}}</li>
<li><span class="account-option-icon" aria-hidden="true">+</span>{{if .Email}}<a href="/auth/register">Create an account</a>{{else}}<span>Create an account<small>Requires a configured email service</small></span>{{end}}</li>
<li><span class="account-option-icon" aria-hidden="true">G</span>{{if and .Provider .Google}}<a href="/auth/login">Continue with Google</a>{{else}}<span>Continue with Google<small>Requires Google sign-in configuration</small></span>{{end}}</li>
<li><span class="account-option-icon" aria-hidden="true">▦</span>{{if and .Provider (not .Google)}}<a href="/auth/login">Corporate single sign-on</a>{{else}}<span>Corporate single sign-on<small>Requires a configured identity provider</small></span>{{end}}</li>
<li><span class="account-option-icon" aria-hidden="true">#</span>{{if .Token}}<a href="{{if or .Provider .Email}}/auth/token{{else}}/app{{end}}">Sign in with an access token</a>{{else}}<span>Sign in with an access token<small>Requires an operator-issued token</small></span>{{end}}</li>
</ul>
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
      <img id="account-tour-image" src="/tour/00.jpg" width="1259" height="794" alt="Database Analyzer workspace home">
    </div>
    <div class="account-tour-controls" hidden>
      <button type="button" id="account-tour-previous" aria-label="Previous feature" aria-controls="account-tour-slide">←</button>
      <p id="account-tour-status"><strong>Workspace overview</strong><span>1 / 22</span></p>
      <button type="button" id="account-tour-next" aria-label="Next feature" aria-controls="account-tour-slide">→</button>
      <button type="button" id="account-tour-rotation">Pause</button>
    </div>
    <div id="account-tour-dots" class="account-tour-dots" role="group" aria-label="Choose a feature slide" hidden></div>
    <label class="account-tour-chapters" hidden>Jump to a feature
      <select id="account-tour-chapter" aria-controls="account-tour-slide"></select>
    </label>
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

func (p *hostedPolicy) serveOIDC(w http.ResponseWriter, r *http.Request, sameOrigin bool) bool {
	if p.oidc == nil {
		return false
	}
	switch r.URL.Path {
	case "/auth/login", "/auth/callback", "/auth/token", "/auth/logout":
		w.Header().Set("Referrer-Policy", "no-referrer")
	default:
		return false
	}
	if r.Method == http.MethodGet {
		switch r.URL.Path {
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
