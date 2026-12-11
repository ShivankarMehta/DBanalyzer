package analyzer

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const localPasswordSchema = `
CREATE TABLE IF NOT EXISTS local_password_accounts(
 username TEXT PRIMARY KEY, salt BLOB NOT NULL, digest BLOB NOT NULL,
 workspace TEXT NOT NULL UNIQUE REFERENCES local_workspaces(id));
CREATE TABLE IF NOT EXISTS local_password_sessions(
 digest TEXT PRIMARY KEY, username TEXT NOT NULL REFERENCES local_password_accounts(username), expires INTEGER NOT NULL);
`
const localPasswordCookie = "analyzer-local-session"

var localUserPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{2,39}$`)
var localPasswordGate aiRequestGate
var errLocalCredentials = errors.New("The username or password is incorrect.")

func localPasswordDigest(password string, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, 600000, 32)
}

func randomWorkspaceID() string {
	var value [16]byte
	rand.Read(value[:])
	return hex.EncodeToString(value[:])
}

func (s *appState) localPasswordDirectory(ctx context.Context, directory localWorkspaceDirectory, workspace string) (localWorkspaceDirectory, error) {
	if workspace != "" {
		children, err := s.connectorWorkspaceIDs(ctx, "password:"+currentWorkspace(ctx).user, workspace)
		if err != nil {
			return directory, err
		}
		return (hostedAccount{Workspaces: append([]string{workspace}, children...)}).filterDirectory(directory), nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.workspace,w.owner FROM local_password_accounts a JOIN local_workspaces w ON w.id=a.workspace
		UNION SELECT c.workspace,w.owner FROM connector_workspaces c JOIN local_workspaces w ON w.id=c.workspace WHERE c.principal<>''`)
	if err != nil {
		return directory, err
	}
	defer rows.Close()
	protected, owners := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var id, owner string
		if err = rows.Scan(&id, &owner); err != nil {
			return directory, err
		}
		protected[id], owners[owner] = true, true
	}
	if err = rows.Err(); err != nil {
		return directory, err
	}
	visible := directory.Workspaces[:0]
	for _, entry := range directory.Workspaces {
		if !protected[entry.ID] {
			visible = append(visible, entry)
		}
	}
	directory.Workspaces = visible
	profiles := directory.Profiles[:0]
	for _, profile := range directory.Profiles {
		if !owners[profile.ID] {
			profiles = append(profiles, profile)
		}
	}
	directory.Profiles = profiles
	return directory, nil
}

func (s *appState) localPasswordAccount(ctx context.Context, username, password string, register bool) error {
	if !localUserPattern.MatchString(username) || len(password) < 12 || len(password) > 256 {
		if register {
			return errors.New("Use a username with 3–40 letters, digits, dots, dashes or underscores, and a password of 12–256 bytes.")
		}
		return errLocalCredentials
	}
	if !register {
		var salt, expected []byte
		lookupErr := s.db.QueryRowContext(ctx, "SELECT salt,digest FROM local_password_accounts WHERE username=?", username).Scan(&salt, &expected)
		if lookupErr != nil {
			salt = make([]byte, 16)
			expected = make([]byte, 32)
		}
		digest, err := localPasswordDigest(password, salt)
		if err != nil || lookupErr != nil || subtle.ConstantTimeCompare(digest, expected) != 1 {
			return errLocalCredentials
		}
		return nil
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	digest, err := localPasswordDigest(password, salt)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM local_password_accounts WHERE username=?)", username).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errors.New("That username is already in use. Choose another username or sign in.")
	}
	profile, workspace := randomWorkspaceID(), randomWorkspaceID()
	if _, err = tx.ExecContext(ctx, "INSERT INTO local_profiles(id,name) VALUES(?,?)", profile, "Local account · "+username); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO local_workspaces(id,name,owner) VALUES(?,?,?)", workspace, username+" · Personal workspace", profile); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO local_password_accounts VALUES(?,?,?,?)", username, salt, digest, workspace); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *appState) localPasswordIdentity(r *http.Request) (string, string) {
	token := oidcCookie(r, localPasswordCookie)
	if token == "" {
		return "", ""
	}
	var username, workspace string
	err := s.db.QueryRowContext(r.Context(), `SELECT a.username,a.workspace FROM local_password_sessions k
		JOIN local_password_accounts a ON a.username=k.username WHERE k.digest=? AND k.expires>?`, emailDigest(token), time.Now().Unix()).Scan(&username, &workspace)
	if err != nil {
		return "", ""
	}
	return username, workspace
}

func (s *appState) serveLocalPassword(w http.ResponseWriter, r *http.Request, originOK bool) bool {
	register := r.URL.Path == "/auth/local/register" || r.URL.Path == "/auth/setup/register"
	login := r.URL.Path == "/auth/local/login" || r.URL.Path == "/auth/setup/email"
	logout := r.URL.Path == "/auth/local/logout"
	if !register && !login && !logout {
		return false
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	options := hostedLoginOptions{Guest: true, LocalPassword: true, PasswordForm: true, RegisterPassword: register}
	if r.Method == http.MethodGet && !logout {
		renderHostedLogin(w, options)
		return true
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed.", 405)
		return true
	}
	if !originOK || r.Header.Get("Origin") != "http://"+r.Host {
		http.Error(w, "Invalid sign-in request.", 403)
		return true
	}
	ctx := r.Context()
	if logout {
		_, _ = s.db.ExecContext(ctx, "DELETE FROM local_password_sessions WHERE digest=?", emailDigest(oidcCookie(r, localPasswordCookie)))
		http.SetCookie(w, &http.Cookie{Name: localPasswordCookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if r.ParseForm() != nil {
		http.Error(w, "Invalid sign-in request.", 400)
		return true
	}
	username := strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
	password := r.PostForm.Get("password")
	if register && password != r.PostForm.Get("password_confirmation") {
		options.Message = "The passwords do not match."
		renderHostedLogin(w, options)
		return true
	}
	release, err := localPasswordGate.take("local-password", time.Now())
	if err != nil {
		http.Error(w, "Too many attempts. Try again shortly.", 429)
		return true
	}
	defer release()
	if err = s.localPasswordAccount(ctx, username, password, register); err != nil {
		options.Message = err.Error()
		var dbErr interface{ Code() int }
		if errors.As(err, &dbErr) || errors.Is(err, sql.ErrNoRows) {
			options.Message = "Could not complete the request. Try again."
		}
		renderHostedLogin(w, options)
		return true
	}
	token := rand.Text()
	now := time.Now()
	const lifetime = 8 * time.Hour
	if _, err = s.db.ExecContext(ctx, "DELETE FROM local_password_sessions WHERE expires<=? OR digest=?", now.Unix(), emailDigest(oidcCookie(r, localPasswordCookie))); err == nil {
		_, err = s.db.ExecContext(ctx, "INSERT INTO local_password_sessions VALUES(?,?,?)", emailDigest(token), username, now.Add(lifetime).Unix())
	}
	if err != nil {
		http.Error(w, "Could not start the session.", 500)
		return true
	}
	http.SetCookie(w, &http.Cookie{Name: localPasswordCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(lifetime.Seconds())})
	http.Redirect(w, r, "/app", http.StatusSeeOther)
	return true
}
