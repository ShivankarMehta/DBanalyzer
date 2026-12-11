package analyzer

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
	PasswordSHA256       string   `json:"password_sha256"`
	Workspaces           []string `json:"workspaces"`
	Type                 string   `json:"type,omitempty"`
	Organization         string   `json:"organization,omitempty"`
	OIDCSubject          string   `json:"oidc_subject,omitempty"`
	GoogleEmail          string   `json:"google_email,omitempty"`
	CorporateOIDCSubject string   `json:"corporate_oidc_subject,omitempty"`
	emailManaged         bool
}

type hostedPolicy struct {
	origin      string
	accounts    map[string]hostedAccount
	publicDemo  bool
	localGoogle bool
	localGuest  bool
	oidc        *hostedOIDC
	corporate   *hostedOIDC
	email       *hostedEmail
}

var workspaceIDPattern = regexp.MustCompile("^[a-f0-9]{32}$")
var googleMailboxPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.]*@gmail\.com$`)

func loadHostedPolicy() (*hostedPolicy, error) {
	path, origin := os.Getenv("ANALYZER_ACCOUNTS_FILE"), os.Getenv("ANALYZER_PUBLIC_ORIGIN")
	renderDemo := os.Getenv("ANALYZER_RENDER_DEMO") == "1"
	localGoogle := os.Getenv("ANALYZER_LOCAL_GOOGLE_OAUTH") == "1"
	corporateID, corporateSecret, corporateIssuer := os.Getenv("ANALYZER_CORPORATE_OIDC_CLIENT_ID"), os.Getenv("ANALYZER_CORPORATE_OIDC_CLIENT_SECRET"), os.Getenv("ANALYZER_CORPORATE_OIDC_ISSUER")
	corporateConfigured := corporateID != "" || corporateSecret != "" || corporateIssuer != ""
	if renderDemo {
		origin = os.Getenv("RENDER_EXTERNAL_URL")
	}
	if localGoogle {
		if renderDemo || os.Getenv("RENDER") == "true" || origin != "" || corporateConfigured ||
			os.Getenv("ANALYZER_AUTH_SMTP_HOST") != "" || os.Getenv("ANALYZER_OIDC_ISSUER") != "" {
			return nil, errors.New("local Google sign-in requires a standalone loopback configuration")
		}
		if path == "" || os.Getenv("ANALYZER_OIDC_CLIENT_ID") == "" || os.Getenv("ANALYZER_OIDC_CLIENT_SECRET") == "" {
			return nil, errors.New("local Google sign-in requires a Google OAuth client and an approved accounts file")
		}
		origin = "http://localhost:" + listenPort()
	}
	if !renderDemo && path == "" && origin == "" {
		if os.Getenv("ANALYZER_AUTH_SMTP_HOST") != "" {
			return nil, errors.New("email sign-in requires an HTTPS hosted origin")
		}
		if corporateConfigured || os.Getenv("ANALYZER_OIDC_CLIENT_ID") != "" || os.Getenv("ANALYZER_OIDC_CLIENT_SECRET") != "" || os.Getenv("ANALYZER_OIDC_ISSUER") != "" {
			return nil, errors.New("OIDC requires hosted mode")
		}
		return nil, nil
	}
	endpoint, err := url.Parse(origin)
	if err != nil || (!localGoogle && endpoint.Scheme != "https") || endpoint.Hostname() == "" ||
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
	var corporate *hostedOIDC
	if corporateConfigured {
		if corporateIssuer == "" {
			return nil, errors.New("corporate OpenID Connect requires an issuer")
		}
		corporate, err = loadOIDCProvider(corporateID, corporateSecret, corporateIssuer, origin+"/auth/corporate/callback")
		if err != nil {
			return nil, err
		}
	}
	if oidc == nil && (email != nil || corporate != nil) {
		oidc = &hostedOIDC{sessions: make(map[string]oidcSession)}
	}
	subjects := make(map[string]bool)
	googleEmails := make(map[string]bool)
	corporateSubjects := make(map[string]bool)
	for user, account := range accounts {
		digest, err := hex.DecodeString(account.PasswordSHA256)
		if strings.TrimSpace(user) == "" || strings.HasPrefix(user, "email/") || strings.ContainsAny(user, ":\r\n") || len(account.Workspaces) == 0 ||
			(account.PasswordSHA256 != "" && (err != nil || len(digest) != sha256.Size)) ||
			(account.PasswordSHA256 == "" && account.OIDCSubject == "" && account.CorporateOIDCSubject == "" && account.GoogleEmail == "") {
			return nil, errors.New("each hosted account needs a username, valid authentication credentials, and workspace membership")
		}
		if account.GoogleEmail != "" {
			account.GoogleEmail = strings.ToLower(strings.TrimSpace(account.GoogleEmail))
			if oidc == nil || !oidc.google || account.OIDCSubject != "" || !googleMailboxPattern.MatchString(account.GoogleEmail) || googleEmails[account.GoogleEmail] {
				return nil, errors.New("Google email accounts require a unique Gmail address, a configured Google provider, and no separate OIDC subject")
			}
			googleEmails[account.GoogleEmail] = true
		}
		if subject := account.OIDCSubject; subject != "" {
			if oidc == nil || oidc.config.ClientID == "" || subjects[subject] || len(subject) > 255 || strings.TrimSpace(subject) != subject || strings.ContainsFunc(subject, unicode.IsControl) {
				return nil, errors.New("OIDC subjects must be valid, unique, and assigned to a configured provider")
			}
			subjects[subject] = true
		}
		if subject := account.CorporateOIDCSubject; subject != "" {
			if corporate == nil || corporateSubjects[subject] || len(subject) > 255 || strings.TrimSpace(subject) != subject || strings.ContainsFunc(subject, unicode.IsControl) {
				return nil, errors.New("corporate OIDC subjects must be valid, unique, and assigned to the configured corporate provider")
			}
			corporateSubjects[subject] = true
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
	return &hostedPolicy{origin: origin, accounts: accounts, oidc: oidc, corporate: corporate, email: email, localGoogle: localGoogle}, nil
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
	case "/nl-analytics":
		return true
	case "/inspect", "/connection-readiness", "/bounded-read", "/workspace-databases/open", "/table-page", "/health", "/report", "/report-command", "/report-explain", "/dashboard-drill", "/quality-check", "/product-help":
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
	case "/account-profile", "/local-workspaces", "/database-context", "/workspace", "/workspace-databases", "/schema-versions", "/schema-diff",
		"/report-joins", "/health-history", "/health-events", "/connectors", "/ai-settings", "/sql-fixtures":
		return true
	default:
		return strings.HasPrefix(path, "/catalogs/") || strings.HasPrefix(path, "/jobs/")
	}
}

func hostedWriteRoute(path string) bool {
	switch path {
	case "/account-profile", "/inspect", "/connection-readiness", "/bounded-read", "/workspace-databases/open", "/table-page", "/health", "/report", "/report-command", "/report-explain", "/dashboard-drill", "/quality-check", "/quality-gate", "/export-jobs", "/database-runner", "/product-help",
		"/workspace", "/database-context", "/health-policy", "/dashboard-xlsx", "/report-xlsx", "/share-qr", "/cancel-job", "/agent-memory", "/ai-audit", "/developer-workflows", "/operations-center", "/agent-tools", "/agent-migrations", "/agent-checkpoints",
		"/schedules", "/source-compare", "/ai-context-export", "/keyspace-report", "/search-report", "/investigation",
		"/nl-analytics", "/retrieval-ai", "/autonomous-ops", "/data-dba-agents", "/sql-fixtures":
		return true
	}
	return false
}

type appRequestDecoder struct {
	*json.Decoder
	hosted    bool
	liveLocal bool
	path      string
}

func (d appRequestDecoder) Decode(input any) error {
	if err := d.Decoder.Decode(input); err != nil {
		return err
	}
	if !d.hosted {
		return nil
	}
	switch d.path {
	case "/inspect", "/connection-readiness", "/bounded-read", "/table-page", "/health", "/report", "/report-command", "/report-explain", "/dashboard-drill", "/quality-check", "/export-jobs":
		typed, ok := input.(interface{ AsInspection() *inspection })
		if !ok || (!d.liveLocal && !allowHostedSource(typed.AsInspection())) {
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
			if _, demo := demos[target.Engine]; !d.liveLocal && (!demo || !allowHostedSource(target)) {
				return errors.New("hosted SQL runner supports only built-in demos")
			}
		}
	}
	return nil
}
