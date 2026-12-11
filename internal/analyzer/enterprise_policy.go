package analyzer

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

type metricPolicyEvidence struct {
	Source  string `json:"source"`
	Page    int    `json:"page,omitempty"`
	Passage string `json:"passage"`
	Choice  string `json:"choice"`
}

var revenuePolicy = regexp.MustCompile(`(?i)^revenue\s+(?:means|is(?: defined as)?|equals)\s+(gross order value|settled payments)\s+(?:by|using)\s+(?:the\s+)?(order date|payment date)$`)

func revenuePolicyPassages(source string, page int, text string) []metricPolicyEvidence {
	var evidence []metricPolicyEvidence
	for _, sentence := range strings.FieldsFunc(text, func(r rune) bool {
		return r == '.' || r == '!' || r == '?'
	}) {
		match := revenuePolicy.FindStringSubmatch(strings.Join(strings.Fields(sentence), " "))
		if match == nil {
			continue
		}
		choice := "gross"
		if strings.EqualFold(match[1], "settled payments") {
			choice = "settled"
		}
		if (choice == "gross") != strings.EqualFold(match[2], "order date") {
			continue
		}
		evidence = append(evidence, metricPolicyEvidence{source, page, match[0], choice})
		if len(evidence) == 8 {
			break
		}
	}
	return evidence
}

func (s *appState) revenuePolicies(ctx context.Context, snapshot string) ([]metricPolicyEvidence, error) {
	docs, err := s.contextDocuments(ctx, snapshot)
	if err != nil {
		return nil, err
	}
	var evidence []metricPolicyEvidence
	for _, doc := range docs {
		evidence = append(evidence, revenuePolicyPassages(doc.Name, 0, doc.Text)...)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT d.name,c.page,c.content FROM local_documents d
		JOIN local_document_chunks c ON c.document_id=d.id
		WHERE d.workspace=? AND instr(lower(c.content),'revenue')>0
		ORDER BY d.created DESC,d.id,c.ordinal LIMIT 256`, currentWorkspace(ctx).id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, text string
		var page int
		if err := rows.Scan(&name, &page, &text); err != nil {
			return nil, err
		}
		evidence = append(evidence, revenuePolicyPassages(name, page, text)...)
	}
	return evidence, rows.Err()
}

func applyRevenuePolicies(c catalog, allowed []string, glossary []workspaceItem, question, choice string, base *nlConversation, evidence []metricPolicyEvidence) (*nlConversation, error) {
	if len(evidence) == 0 {
		return base, nil
	}
	choices := map[string]bool{}
	for _, item := range evidence {
		choices[item.Choice] = true
	}
	if choice == "" {
		if base.definitionConflict || len(choices) > 1 || base.Choice != "" && !choices[base.Choice] {
			base.Status, base.Message, base.Choice, base.plan = "clarify", "Revenue definitions disagree. Review the sources and choose which definition applies.", "", nil
		} else if base.Choice == "" {
			for selected := range choices {
				resolved, err := storeConversation(c, allowed, glossary, question, selected)
				if err != nil {
					return nil, errors.New("the document definition requires a source outside the confirmed tables")
				}
				resolved.Definition = base.Definition
				base = resolved
			}
		}
	}
	seen := map[metricPolicyEvidence]bool{}
	shown := map[string]int{}
	for _, item := range evidence {
		if !seen[item] && shown[item.Choice] < 6 {
			base.Policy = append(base.Policy, item)
			shown[item.Choice]++
			seen[item] = true
		}
	}
	return base, nil
}
