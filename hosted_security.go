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
)

const renderDemoWorkspace = "c55016942aff49d99033c91dda6477781"

type hostedAccount struct {
	PasswordSHA256 string   `json:"password_sha256"`
	Workspaces     []string `json:"workspaces"`
}

type hostedPolicy struct {
	origin   string
	accounts map[string]hostedAccount
}

var workspaceIDPattern = regexp.MustCompile("^[a-f0-9]{32}$")

func loadHostedPolicy() (*hostedPolicy, error) {
	path, origin := os.Getenv("ANALYZER_ACCOUNTS_FILE"), os.Getenv("ANALYZER_PUBLIC_ORIGIN")
	renderDemo := os.Getenv("ANALYZER_RENDER_DEMO") == "1"
	if renderDemo {
		origin = os.Getenv("RENDER_EXTERNAL_URL")
	}
	if !renderDemo && path == "" && origin == "" {
		return nil, nil
	}
	endpoint, err := url.Parse(origin)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" ||
		endpoint.User != nil || endpoint.Path != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.String() != origin {
		return nil, errors.New("hosted mode requires an accounts file and an HTTPS origin without a path")
	}
	if renderDemo {
		digestText := os.Getenv("ANALYZER_DEMO_TOKEN_SHA256")
		digest, err := hex.DecodeString(digestText)
		if err != nil || len(digest) != sha256.Size {
			return nil, errors.New("Render demo requires ANALYZER_DEMO_TOKEN_SHA256")
		}
		return &hostedPolicy{origin: origin, accounts: map[string]hostedAccount{
			"reviewer": {PasswordSHA256: digestText, Workspaces: []string{renderDemoWorkspace}},
		}}, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("could not open the hosted accounts file")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 1<<20))
	var accounts map[string]hostedAccount
	if err != nil || len(data) >= 1<<20 || json.Unmarshal(data, &accounts) != nil || len(accounts) == 0 {
		return nil, errors.New("invalid hosted accounts file")
	}
	for user, account := range accounts {
		digest, err := hex.DecodeString(account.PasswordSHA256)
		if strings.TrimSpace(user) == "" || strings.ContainsAny(user, ":\r\n") || err != nil || len(digest) != sha256.Size || len(account.Workspaces) == 0 {
			return nil, errors.New("each hosted account needs a username, password digest, and workspace membership")
		}
		for _, id := range account.Workspaces {
			if !workspaceIDPattern.MatchString(id) {
				return nil, errors.New("invalid hosted workspace ID")
			}
		}
	}
	return &hostedPolicy{origin: origin, accounts: accounts}, nil
}

func (p *hostedPolicy) authenticate(r *http.Request) (hostedAccount, bool) {
	user, password, ok := r.BasicAuth()
	account, known := p.accounts[user]
	if !ok || len(password) != 64 {
		return hostedAccount{}, false
	}
	if _, err := hex.DecodeString(password); err != nil {
		return hostedAccount{}, false
	}
	expected := [sha256.Size]byte{}
	if known {
		digest, _ := hex.DecodeString(account.PasswordSHA256)
		copy(expected[:], digest)
	}
	received := sha256.Sum256([]byte(password))
	return account, subtle.ConstantTimeCompare(expected[:], received[:]) == 1 && known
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
	case "/local-workspaces", "/database-context", "/workspace", "/schema-versions", "/schema-diff",
		"/report-joins", "/health-history", "/health-events", "/connectors", "/ai-settings":
		return true
	default:
		return strings.HasPrefix(path, "/catalogs/") || strings.HasPrefix(path, "/jobs/")
	}
}

func hostedWriteRoute(path string) bool {
	switch path {
	case "/inspect", "/table-page", "/health", "/report", "/report-command", "/report-explain", "/dashboard-drill", "/quality-check", "/export-jobs", "/database-runner",
		"/workspace", "/database-context", "/health-policy", "/dashboard-xlsx", "/report-xlsx", "/share-qr", "/cancel-job":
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
	case "/inspect", "/table-page", "/health", "/report", "/report-command", "/report-explain", "/dashboard-drill", "/quality-check", "/export-jobs":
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
