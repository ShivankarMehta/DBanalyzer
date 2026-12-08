package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"unicode"
)

const renderDemoWorkspace = "5dd50948fcb84506b1ac0626d304481a"

type hostedAccount struct {
	PasswordSHA256 string   `json:"password_sha256"`
	Workspaces     []string `json:"workspaces"`
	Type           string   `json:"type,omitempty"`
	Organization   string   `json:"organization,omitempty"`
	OIDCSubject    string   `json:"oidc_subject,omitempty"`
	emailManaged   bool
}

type hostedPolicy struct {
	origin     string
	accounts   map[string]hostedAccount
	publicDemo bool
	oidc       *hostedOIDC
	email      *hostedEmail
}

var workspaceIDPattern = regexp.MustCompile("^[a-f0-9]{32}$")

func loadHostedPolicy() (*hostedPolicy, error) {
	path, origin := os.Getenv("ANALYZER_ACCOUNTS_FILE"), os.Getenv("ANALYZER_PUBLIC_ORIGIN")
	renderDemo := os.Getenv("ANALYZER_RENDER_DEMO") == "1"
	if renderDemo {
		origin = os.Getenv("RENDER_EXTERNAL_URL")
	}
	if !renderDemo && path == "" && origin == "" {
		if os.Getenv("ANALYZER_AUTH_SMTP_HOST") != "" {
			return nil, errors.New("email sign-in requires an HTTPS hosted origin")
		}
		if os.Getenv("ANALYZER_OIDC_CLIENT_ID") != "" || os.Getenv("ANALYZER_OIDC_CLIENT_SECRET") != "" || os.Getenv("ANALYZER_OIDC_ISSUER") != "" {
			return nil, errors.New("OIDC requires hosted mode")
		}
		return nil, nil
	}
	endpoint, err := url.Parse(origin)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" ||
		endpoint.User != nil || endpoint.Path != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.String() != origin {
		return nil, errors.New("hosted mode requires an HTTPS origin without a path")
	}
	if renderDemo {
		return &hostedPolicy{origin: origin, publicDemo: true}, nil
	}
	email, err := loadHostedEmail()
	if err != nil {
		return nil, err
	}
	accounts := make(map[string]hostedAccount)
	if path != "" {
		file, err := os.Open(path)
		if err != nil {
			return nil, errors.New("could not open the hosted accounts file")
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, 1<<20))
		if err != nil || len(data) >= 1<<20 || json.Unmarshal(data, &accounts) != nil {
			return nil, errors.New("invalid hosted accounts file")
		}
	}
	if len(accounts) == 0 && email == nil {
		return nil, errors.New("configure hosted accounts or email registration")
	}
	oidc, err := loadHostedOIDC(origin)
	if err != nil {
		return nil, err
	}
	if oidc == nil && email != nil {
		oidc = &hostedOIDC{sessions: make(map[string]oidcSession)}
	}
	subjects := make(map[string]bool)
	for user, account := range accounts {
		digest, err := hex.DecodeString(account.PasswordSHA256)
		if strings.TrimSpace(user) == "" || strings.HasPrefix(user, "email/") || strings.ContainsAny(user, ":\r\n") || len(account.Workspaces) == 0 ||
			(account.PasswordSHA256 != "" && (err != nil || len(digest) != sha256.Size)) ||
			(account.PasswordSHA256 == "" && account.OIDCSubject == "") {
			return nil, errors.New("each hosted account needs a username, valid authentication credentials, and workspace membership")
		}
		if subject := account.OIDCSubject; subject != "" {
			if oidc == nil || oidc.config.ClientID == "" || subjects[subject] || len(subject) > 255 || strings.TrimSpace(subject) != subject || strings.ContainsFunc(subject, unicode.IsControl) {
				return nil, errors.New("OIDC subjects must be valid, unique, and assigned to a configured provider")
			}
			subjects[subject] = true
		}
		if account.Type == "" {
			account.Type = "individual"
		}
		account.Organization = strings.TrimSpace(account.Organization)
		switch account.Type {
		case "individual":
			if account.Organization != "" {
				return nil, errors.New("individual accounts cannot have an organization")
			}
		case "corporate":
			if !validAccountDisplayName(account.Organization) {
				return nil, errors.New("corporate accounts need a valid organization name")
			}
		default:
			return nil, errors.New("choose individual or corporate for the account type")
		}
		accounts[user] = account
		for _, id := range account.Workspaces {
			if !workspaceIDPattern.MatchString(id) {
				return nil, errors.New("invalid hosted workspace ID")
			}
		}
	}
	return &hostedPolicy{origin: origin, accounts: accounts, oidc: oidc, email: email}, nil
}

func (p *hostedPolicy) authenticate(r *http.Request) (string, hostedAccount, bool) {
	if p.publicDemo {
		return "", hostedAccount{Workspaces: []string{renderDemoWorkspace}}, true
	}
	if p.oidc != nil {
		if username := p.oidc.username(r); username != "" {
			account, known := p.accounts[username]
			return username, account, known
		}
	}
	user, password, ok := r.BasicAuth()
	account, known := p.accounts[user]
	if !ok || len(password) != 64 {
		return "", hostedAccount{}, false
	}
	if _, err := hex.DecodeString(password); err != nil {
		return "", hostedAccount{}, false
	}
	expected := [sha256.Size]byte{}
	if known {
		digest, _ := hex.DecodeString(account.PasswordSHA256)
		copy(expected[:], digest)
	}
	received := sha256.Sum256([]byte(password))
	return user, account, subtle.ConstantTimeCompare(expected[:], received[:]) == 1 && known && account.PasswordSHA256 != ""
}

func (p *hostedPolicy) hasAccessTokens() bool {
	for _, account := range p.accounts {
		if account.PasswordSHA256 != "" {
			return true
		}
	}
	return false
}

func publicDemoPost(path string) bool {
	switch path {
	case "/inspect", "/connection-readiness", "/table-page", "/health", "/report", "/report-command", "/report-explain", "/dashboard-drill", "/quality-check", "/product-help":
		return true
	}
	return false
}

func (a hostedAccount) allows(id string) bool {
	for _, workspace := range a.Workspaces {
		if workspace == id {
			return true
		}
	}
	return false
}

func (a hostedAccount) filterDirectory(directory localWorkspaceDirectory) localWorkspaceDirectory {
	filtered := localWorkspaceDirectory{Profiles: []localProfile{}, Workspaces: []localWorkspace{}, Managed: true, DefaultWorkspace: a.Workspaces[0]}
	for _, workspace := range directory.Workspaces {
		if a.allows(workspace.ID) {
			if a.emailManaged {
				workspace.Name = "My workspace"
			}
			filtered.Workspaces = append(filtered.Workspaces, workspace)
		}
	}
	return filtered
}

func (input *inspection) hostedSource() *inspection { return input }

func allowHostedSource(input *inspection) bool {
	if input == nil || input.ConnectorID != "" {
		return false
	}
	if _, demo := demos[input.Engine]; !demo {
		if _, fixture := scaleFixtures[input.Engine]; !fixture {
			return false
		}
	}
	input.Config = connection{}
	return true
}

func hostedReadRoute(path string) bool {
	switch path {
	case "/account-profile", "/local-workspaces", "/database-context", "/workspace", "/schema-versions", "/schema-diff",
		"/report-joins", "/health-history", "/health-events", "/connectors", "/ai-settings":
		return true
	default:
		return strings.HasPrefix(path, "/catalogs/") || strings.HasPrefix(path, "/jobs/")
	}
}

func hostedWriteRoute(path string) bool {
	switch path {
	case "/account-profile", "/inspect", "/connection-readiness", "/table-page", "/health", "/report", "/report-command", "/report-explain", "/dashboard-drill", "/quality-check", "/quality-gate", "/export-jobs", "/database-runner", "/product-help",
		"/workspace", "/database-context", "/health-policy", "/dashboard-xlsx", "/report-xlsx", "/share-qr", "/cancel-job", "/agent-memory", "/ai-audit", "/developer-workflows", "/operations-center", "/agent-tools", "/agent-migrations", "/agent-checkpoints",
		"/schedules", "/source-compare", "/ai-context-export", "/keyspace-report", "/search-report", "/investigation",
		"/nl-analytics", "/retrieval-ai", "/autonomous-ops", "/data-dba-agents":
		return true
	}
	return false
}

type appRequestDecoder struct {
	*json.Decoder
	hosted bool
	path   string
}

func (d appRequestDecoder) Decode(input any) error {
	if err := d.Decoder.Decode(input); err != nil {
		return err
	}
	if !d.hosted {
		return nil
	}
	switch d.path {
	case "/inspect", "/connection-readiness", "/table-page", "/health", "/report", "/report-command", "/report-explain", "/dashboard-drill", "/quality-check", "/export-jobs":
		typed, ok := input.(interface{ hostedSource() *inspection })
		if !ok || !allowHostedSource(typed.hostedSource()) {
			return errors.New("use an operator-approved database source")
		}
	case "/database-runner":
		request, ok := input.(*runnerRequest)
		if !ok {
			return errors.New("invalid database group")
		}
		switch request.Action {
		case "query", "explain", "compare", "browse", "health", "structure":
		default:
			return errors.New("hosted database groups are read-only")
		}
		for i := range request.Targets {
			target := &request.Targets[i].inspection
			if _, demo := demos[target.Engine]; !demo || !allowHostedSource(target) {
				return errors.New("hosted SQL runner supports only built-in demos")
			}
		}
	}
	return nil
}
