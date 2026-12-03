package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const emailLinkCookie = "__Host-analyzer-email-link"
const emailLinkLifetime = 15 * time.Minute
const emailTokenLength = 43

type hostedEmail struct {
	send func(context.Context, string, string) error
}

func loadHostedEmail() (*hostedEmail, error) {
	host := os.Getenv("ANALYZER_AUTH_SMTP_HOST")
	if host == "" {
		return nil, nil
	}
	config := shareMailSettings{Host: host, From: os.Getenv("ANALYZER_AUTH_SMTP_FROM"),
		Username: os.Getenv("ANALYZER_AUTH_SMTP_USERNAME"), Password: os.Getenv("ANALYZER_AUTH_SMTP_PASSWORD"),
		Security: os.Getenv("ANALYZER_AUTH_SMTP_SECURITY")}
	if config.Security == "" {
		config.Security = "starttls"
	}
	port := os.Getenv("ANALYZER_AUTH_SMTP_PORT")
	if port == "" {
		port = "587"
		if config.Security == "tls" {
			port = "465"
		}
	}
	config.Port, _ = strconv.Atoi(port)
	if len(host) > 253 || strings.ContainsAny(host, " \t\r\n/:") || !shareMailbox(config.From) ||
		config.Port < 1 || config.Port > 65535 || (config.Security != "starttls" && config.Security != "tls") ||
		(config.Username == "") != (config.Password == "") {
		return nil, errors.New("invalid hosted authentication SMTP settings")
	}
	return &hostedEmail{send: func(ctx context.Context, to, link string) error {
		message := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: Your Database Analyzer sign-in link\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\nOpen this link to verify your email and continue to Database Analyzer. It expires in 15 minutes.\r\n\r\n%s\r\n\r\nIf you did not request this email, you can ignore it.\r\n",
			config.From, to, link)
		return sendSMTPMessage(ctx, config, to, []byte(message))
	}}, nil
}

type emailRegistration struct {
	email, purpose, name, kind, organization string
}

func emailDigest(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func (s *appState) issueEmailLink(ctx context.Context, input emailRegistration, now time.Time) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM hosted_email_accounts WHERE email=?)", input.email).Scan(&exists); err != nil {
		return "", err
	}
	if exists != (input.purpose == "signin") {
		return "", nil
	}
	var last int64
	err = tx.QueryRowContext(ctx, "SELECT issued FROM hosted_email_links WHERE email=?", input.email).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if last > now.Add(-time.Minute).Unix() {
		return "", nil
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM hosted_email_links WHERE issued<=?", now.Add(-emailLinkLifetime).Unix()); err != nil {
		return "", err
	}
	hour := now.Unix() / 3600
	if _, err = tx.ExecContext(ctx, "DELETE FROM hosted_email_quota WHERE hour<?", hour); err != nil {
		return "", err
	}
	quota, err := tx.ExecContext(ctx, `INSERT INTO hosted_email_quota(hour,requests) VALUES(?,1)
		ON CONFLICT(hour) DO UPDATE SET requests=requests+1 WHERE requests<60`, hour)
	if err != nil {
		return "", err
	}
	count, err := quota.RowsAffected()
	if err != nil || count == 0 {
		return "", err
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(random[:])
	_, err = tx.ExecContext(ctx, `INSERT INTO hosted_email_links(email,digest,issued,purpose,name,kind,organization)
		VALUES(?,?,?,?,?,?,?) ON CONFLICT(email) DO UPDATE SET digest=excluded.digest,issued=excluded.issued,
		purpose=excluded.purpose,name=excluded.name,kind=excluded.kind,organization=excluded.organization`,
		input.email, emailDigest(token), now.Unix(), input.purpose, input.name, input.kind, input.organization)
	if err != nil {
		return "", err
	}
	return token, tx.Commit()
}

func (s *appState) redeemEmailLink(ctx context.Context, token string, now time.Time) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var item emailRegistration
	err = tx.QueryRowContext(ctx, `DELETE FROM hosted_email_links WHERE digest=? AND issued>?
		RETURNING email,purpose,name,kind,organization`, emailDigest(token), now.Add(-emailLinkLifetime).Unix()).
		Scan(&item.email, &item.purpose, &item.name, &item.kind, &item.organization)
	if err != nil {
		return "", err
	}
	username := "email/" + item.email
	if item.purpose == "register" {
		owner, workspace := contentID("email-owner", rand.Text()), contentID("email-workspace", rand.Text())
		if _, err := tx.ExecContext(ctx, "INSERT INTO local_profiles(id,name) VALUES(?,?)", owner, "Email account "+owner); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO local_workspaces(id,name,owner) VALUES(?,?,?)", workspace, "Workspace "+workspace, owner); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO hosted_email_accounts VALUES(?,?,?,?,?)",
			item.email, username, workspace, item.kind, item.organization); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO hosted_profile_settings VALUES(?,?)", username, item.name); err != nil {
			return "", err
		}
	}
	return username, tx.Commit()
}

func (s *appState) emailAccount(ctx context.Context, username string) (hostedAccount, error) {
	account := hostedAccount{emailManaged: true}
	var workspace string
	err := s.db.QueryRowContext(ctx, "SELECT workspace,kind,organization FROM hosted_email_accounts WHERE username=?", username).
		Scan(&workspace, &account.Type, &account.Organization)
	account.Workspaces = []string{workspace}
	return account, err
}

type emailPageData struct {
	Page, Email, Proof string
}

var emailAuthPage = template.Must(template.New("email-auth").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Database Analyzer account</title><link rel="stylesheet" href="/login.css"><body><main>
{{if eq .Page "register"}}<h1>Create an account</h1><form method="post">
<p><label>Name <input name="name" autocomplete="name" maxlength="80" required></label></p>
<p><label>Account type <select name="kind"><option value="individual">Individual</option><option value="corporate">Corporate</option></select></label></p>
<p><label>Organization (required for corporate accounts) <input name="organization" autocomplete="organization" maxlength="80"></label></p>
<p><label>Email <input name="email" type="email" autocomplete="email" maxlength="254" required></label></p>
<button>Send verification link</button></form>
{{else if eq .Page "signin"}}<h1>Sign in with email</h1><form method="post">
<p><label>Email <input name="email" type="email" autocomplete="email" maxlength="254" required></label></p>
<button>Send sign-in link</button></form>
{{else if eq .Page "sent"}}<h1>Check your email</h1><p>If this address is eligible, a link will arrive shortly. It expires in 15 minutes.</p>
{{else if eq .Page "verify"}}<h1>Verify your email</h1><p>Continue as <strong>{{.Email}}</strong>.</p>
<form method="post"><input type="hidden" name="proof" value="{{.Proof}}"><button>Verify and continue</button></form>
{{else}}<h1>Link unavailable</h1><p>Request a new verification or sign-in link.</p>{{end}}
<p><a href="/login">Back to sign-in options</a></p></main></body></html>`))

func (p *hostedPolicy) serveHostedEmail(w http.ResponseWriter, r *http.Request, state *appState, sameOrigin bool) bool {
	purpose := ""
	switch r.URL.Path {
	case "/auth/register":
		purpose = "register"
	case "/auth/email":
		purpose = "signin"
	case "/auth/verify":
		purpose = "verify"
	default:
		return false
	}
	if p.email == nil || state == nil {
		http.NotFound(w, r)
		return true
	}
	w.Header().Set("Referrer-Policy", "same-origin")
	render := func(data emailPageData, status int) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_ = emailAuthPage.Execute(w, data)
	}
	if r.Method == http.MethodGet {
		if purpose == "verify" {
			if token := r.URL.Query().Get("token"); len(token) == emailTokenLength {
				w.Header().Set("Referrer-Policy", "no-referrer")
				setOIDCCookie(w, emailLinkCookie, token, emailLinkLifetime)
				http.Redirect(w, r, "/auth/verify", http.StatusSeeOther)
				return true
			}
			token := oidcCookie(r, emailLinkCookie)
			proof := emailDigest(token)
			var email string
			if len(token) != emailTokenLength || state.db.QueryRowContext(r.Context(),
				"SELECT email FROM hosted_email_links WHERE digest=? AND issued>?",
				proof, time.Now().Add(-emailLinkLifetime).Unix()).Scan(&email) != nil {
				render(emailPageData{Page: "invalid"}, http.StatusBadRequest)
				return true
			}
			render(emailPageData{Page: "verify", Email: email, Proof: proof}, http.StatusOK)
			return true
		}
		render(emailPageData{Page: purpose}, http.StatusOK)
		return true
	}
	if r.Method != http.MethodPost || !sameOrigin {
		http.Error(w, "Invalid authentication request.", http.StatusForbidden)
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid account details.", http.StatusBadRequest)
		return true
	}
	if purpose == "verify" {
		token := oidcCookie(r, emailLinkCookie)
		if len(token) != emailTokenLength || r.PostForm.Get("proof") != emailDigest(token) {
			render(emailPageData{Page: "invalid"}, http.StatusBadRequest)
			return true
		}
		setOIDCCookie(w, emailLinkCookie, "", 0)
		username, err := state.redeemEmailLink(r.Context(), token, time.Now())
		if err != nil {
			render(emailPageData{Page: "invalid"}, http.StatusBadRequest)
			return true
		}
		p.oidc.issueSession(w, r, username, time.Now().Add(time.Hour))
		return true
	}
	value := strings.TrimSpace(r.PostForm.Get("email"))
	local, domain, _ := strings.Cut(value, "@")
	input := emailRegistration{email: local + "@" + strings.ToLower(domain), purpose: purpose}
	if purpose == "register" {
		input.name = strings.TrimSpace(r.PostForm.Get("name"))
		input.kind = r.PostForm.Get("kind")
		input.organization = strings.TrimSpace(r.PostForm.Get("organization"))
	}
	if len(value) > 254 || domain == "" || !shareMailbox(value) ||
		(purpose == "register" && (!validAccountDisplayName(input.name) ||
			!(input.kind == "individual" && input.organization == "" || input.kind == "corporate" && validAccountDisplayName(input.organization)))) {
		http.Error(w, "Enter valid account details and an email address.", http.StatusBadRequest)
		return true
	}
	token, err := state.issueEmailLink(r.Context(), input, time.Now())
	if err != nil {
		log.Print("could not create an email authentication link")
	}
	if token != "" && err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if err := p.email.send(ctx, input.email, p.origin+"/auth/verify?token="+token); err != nil {
			log.Print("could not send an email authentication link")
		}
	}
	render(emailPageData{Page: "sent"}, http.StatusOK)
	return true
}
