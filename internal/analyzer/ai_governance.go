package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

type governedReader struct {
	User      string   `json:"user"`
	Workspace string   `json:"workspace"`
	Source    string   `json:"source_id"`
	Table     string   `json:"table"`
	Columns   []string `json:"columns"`
	RowField  string   `json:"row_field"`
	RowValue  string   `json:"row_value"`
}

func governedMode() bool { return strings.TrimSpace(os.Getenv("ANALYZER_DATA_POLICIES")) != "" }

func permittedGovernedRoute(path string) bool {
	switch path {
	case "/inspect", "/connection-readiness", "/bounded-read", "/workspace-databases/open", "/report", "/report-command", "/report-explain",
		"/report-draft", "/ask", "/semantic-map", "/chat", "/chat-data", "/ai-audit", "/product-help", "/agent-memory", "/agent-tools",
		"/nl-analytics", "/retrieval-ai", "/investigation", "/autonomous-ops", "/data-dba-agents":
		return true
	}
	return false
}

func enforceReportPolicy(ctx context.Context, catalog catalog, input *reportInput) error {
	if !governedMode() {
		return nil
	}
	if input.Snapshot == "" || catalog.SourceID == "" || input.Join != "" {
		return errors.New("governed queries need an approved source and one table")
	}
	var rules []governedReader
	if err := json.Unmarshal([]byte(os.Getenv("ANALYZER_DATA_POLICIES")), &rules); err != nil {
		return errors.New("the configured data policy is invalid")
	}
	scope := currentWorkspace(ctx)
	for _, rule := range rules {
		if rule.User != scope.user || rule.Workspace != scope.id || rule.Source != catalog.SourceID || rule.Table != input.Table {
			continue
		}
		columns := append([]string(nil), input.Columns...)
		if input.Group != "" {
			columns = append(columns, input.Group)
		}
		if input.Measure != "" {
			columns = append(columns, input.Measure)
		}
		for _, filter := range input.effectiveFilters() {
			columns = append(columns, filter.Field)
		}
		for _, column := range columns {
			if !slices.Contains(rule.Columns, column) {
				return errors.New("a requested column is restricted by the data policy")
			}
		}
		if rule.RowField == "" || rule.RowValue == "" {
			return errors.New("the data policy must specify a row restriction")
		}
		row := reportFilter{Field: rule.RowField, Operator: "eq", Type: "text", Value: rule.RowValue}
		policyPlan := input.reportPlan
		policyPlan.Filters = append(input.effectiveFilters(), row)
		if _, err := row.ParsedValue(); err != nil {
			return errors.New("the configured row restriction is invalid")
		}
		if _, err := validateReportCatalog(catalog, policyPlan); err != nil {
			return errors.New("the configured row restriction is outside the catalog")
		}
		input.SharedFilters = append(append([]reportFilter(nil), input.SharedFilters...), row)
		return nil
	}
	return errors.New("this account has no approved data policy for the table")
}

var piiPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b[A-Z0-9._%+\-]+@[A-Z0-9.\-]+\.[A-Z]{2,}\b`),
	regexp.MustCompile(`\b[0-9]{3}-[0-9]{2}-[0-9]{4}\b`),
	regexp.MustCompile(`\b[0-9]{3}[-. ][0-9]{3}[-. ][0-9]{4}\b`),
	regexp.MustCompile(`\b(?:[0-9][ -]?){12,18}[0-9]\b`),
}

func maskPII(value string) string {
	for _, pattern := range piiPatterns {
		value = pattern.ReplaceAllString(value, "[redacted]")
	}
	return value
}

func maskedPrompt(messages []message) []message {
	clean := append([]message(nil), messages...)
	for i := range clean {
		if clean[i].Role != "system" {
			clean[i].Content = maskPII(clean[i].Content)
		}
	}
	return clean
}

func maskReportEvidence(evidence reportData) reportData {
	safe := evidence
	safe.Rows = make([][]any, len(evidence.Rows))
	for i, row := range evidence.Rows {
		safe.Rows[i] = append([]any(nil), row...)
		for j, value := range row {
			if j < len(evidence.Headers) {
				header := strings.NewReplacer("_", " ", "-", " ").Replace(strings.ToLower(evidence.Headers[j]))
				for _, term := range []string{"email", "phone", "social security", "ssn", "passport", "address", "full name", "first name", "last name", "date of birth", "credit card"} {
					if strings.Contains(header, term) && !strings.HasPrefix(header, "count of ") {
						safe.Rows[i][j] = "[redacted]"
						break
					}
				}
			}
			if text, ok := value.(string); ok && safe.Rows[i][j] != "[redacted]" {
				safe.Rows[i][j] = maskPII(text)
			}
		}
	}
	return safe
}

func inferenceEndpoint() (string, error) {
	configured := strings.TrimSpace(os.Getenv("ANALYZER_OLLAMA_URL"))
	if configured == "" {
		return "http://127.0.0.1:11434/api/chat", nil
	}
	endpoint, err := url.Parse(configured)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" ||
		endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Path != "" && endpoint.Path != "/") {
		return "", errors.New("the managed inference URL must be an HTTPS origin")
	}
	endpoint.Path = "/api/chat"
	return endpoint.String(), nil
}

func logAIEvent(ctx context.Context, event, detail, outcome string) {
	scope := currentWorkspace(ctx)
	if scope.state == nil {
		return
	}
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, _ = scope.state.db.ExecContext(logCtx, "INSERT INTO ai_audit(scope,event,detail,outcome,created) VALUES(?,?,?,?,?)",
		agentDataScope(ctx), event, detail, outcome, time.Now().Unix())
}

func auditQueryDetail(command reportCommand) string {
	if command.SQL != "" {
		text := []rune(maskPII(command.SQL))
		return string(text[:min(len(text), 2000)])
	}
	if command.Mongosh != "" {
		return "MongoDB command fingerprint: " + contentID(command.Mongosh)
	}
	return ""
}

func (s *appState) listAIAudit(ctx context.Context) ([]record, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT event,detail,outcome,created FROM ai_audit WHERE scope=? ORDER BY id DESC LIMIT 100", agentDataScope(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := []record{}
	for rows.Next() {
		var event, detail, outcome string
		var created int64
		if err := rows.Scan(&event, &detail, &outcome, &created); err != nil {
			return nil, err
		}
		results = append(results, record{"event": event, "detail": detail, "outcome": outcome, "created": created})
	}
	return results, rows.Err()
}
