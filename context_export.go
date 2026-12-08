package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"
)

type contextExportRequest struct {
	Snapshot string   `json:"snapshot_id"`
	Tables   []string `json:"tables,omitempty"`
	Format   string   `json:"format,omitempty"`
	Include  []string `json:"include,omitempty"`
}

type contextExportPack struct {
	Generated string           `json:"generated"`
	Source    string           `json:"source_id"`
	Engine    string           `json:"engine"`
	Glossary  []workspaceItem  `json:"glossary,omitempty"`
	Objects   []contextObject  `json:"objects"`
	Policies  []string         `json:"policy_notes,omitempty"`
	Markdown  string           `json:"markdown,omitempty"`
}

type contextObject struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Description string   `json:"description,omitempty"`
	Columns     []string `json:"columns"`
	Approved    bool     `json:"approved"`
}

func (s *appState) exportAIContext(ctx context.Context, input contextExportRequest) (contextExportPack, error) {
	pack := contextExportPack{Generated: time.Now().UTC().Format(time.RFC3339), Objects: []contextObject{}}
	if input.Snapshot == "" {
		return pack, errors.New("inspect a source before exporting AI context")
	}
	c, err := s.loadCatalog(ctx, input.Snapshot)
	if err != nil {
		return pack, err
	}
	pack.Source, pack.Engine = c.SourceID, c.Engine
	include := map[string]bool{}
	for _, name := range input.Include {
		include[strings.ToLower(name)] = true
	}
	if len(include) == 0 {
		include["glossary"] = true
		include["schema"] = true
		include["policies"] = true
	}
	allowedTables := map[string]bool{}
	for _, name := range input.Tables {
		allowedTables[name] = true
	}
	policyColumns := map[string]map[string]bool{}
	if governedMode() {
		var rules []governedReader
		if err := json.Unmarshal([]byte(os.Getenv("ANALYZER_DATA_POLICIES")), &rules); err == nil {
			scope := currentWorkspace(ctx)
			for _, rule := range rules {
				if rule.User != "" && rule.User != scope.user {
					continue
				}
				if rule.Workspace != "" && rule.Workspace != scope.id {
					continue
				}
				if rule.Source != "" && rule.Source != c.SourceID {
					continue
				}
				cols := map[string]bool{}
				for _, column := range rule.Columns {
					cols[column] = true
				}
				policyColumns[rule.Table] = cols
				pack.Policies = append(pack.Policies, "Approved table "+rule.Table+" with restricted columns")
			}
		}
	}
	if include["glossary"] {
		items, _ := s.workspaceItems(ctx, input.Snapshot)
		for _, item := range items {
			if item.Kind != "term" && item.Kind != "metric" && item.Kind != "rule" {
				continue
			}
			if item.Approval != "" && item.Approval != "approved" && governedMode() {
				continue
			}
			safe := workspaceItem{ID: item.ID, Kind: item.Kind, Label: item.Label, Definition: maskPII(item.Definition), Owner: item.Owner, Approval: item.Approval}
			if item.Plan != nil {
				safe.Plan = &reportPlan{Table: item.Plan.Table, Operation: item.Plan.Operation, Group: item.Plan.Group, Measure: item.Plan.Measure}
			}
			pack.Glossary = append(pack.Glossary, safe)
			if len(pack.Glossary) >= 40 {
				break
			}
		}
	}
	if include["schema"] {
		for _, obj := range c.Objects {
			if len(allowedTables) > 0 && !allowedTables[obj.Name] {
				continue
			}
			if len(policyColumns) > 0 {
				if _, ok := policyColumns[obj.Name]; !ok && governedMode() {
					continue
				}
			}
			columns := []string{}
			for _, field := range obj.Fields {
				name := recordString(field, "name")
				if name == "" {
					continue
				}
				if cols, ok := policyColumns[obj.Name]; ok && !cols[name] {
					continue
				}
				if looksSensitiveColumn(name) {
					continue
				}
				columns = append(columns, name+":"+recordString(field, "type"))
				if len(columns) >= 24 {
					break
				}
			}
			pack.Objects = append(pack.Objects, contextObject{
				Name: obj.Name, Kind: obj.Kind, Description: maskPII(obj.Description), Columns: columns, Approved: len(policyColumns) == 0 || policyColumns[obj.Name] != nil,
			})
			if len(pack.Objects) >= 60 {
				break
			}
		}
	}
	if input.Format == "markdown" || input.Format == "both" || input.Format == "" {
		pack.Markdown = renderContextMarkdown(pack)
	}
	return pack, nil
}

func looksSensitiveColumn(name string) bool {
	lower := strings.ToLower(name)
	for _, tip := range []string{"password", "ssn", "social", "credit", "card", "cvv", "secret", "token", "api_key", "private"} {
		if strings.Contains(lower, tip) {
			return true
		}
	}
	return false
}

func renderContextMarkdown(pack contextExportPack) string {
	var b strings.Builder
	b.WriteString("# Governed AI context pack\n\n")
	b.WriteString("- Generated: " + pack.Generated + "\n")
	b.WriteString("- Source: " + pack.Source + " (" + pack.Engine + ")\n")
	if len(pack.Policies) > 0 {
		b.WriteString("\n## Policy notes\n")
		for _, note := range pack.Policies {
			b.WriteString("- " + note + "\n")
		}
	}
	if len(pack.Glossary) > 0 {
		b.WriteString("\n## Glossary and metrics\n")
		for _, item := range pack.Glossary {
			b.WriteString("- **" + item.Label + "** (" + item.Kind + ")")
			if item.Owner != "" {
				b.WriteString(" · owner " + item.Owner)
			}
			b.WriteString(": " + item.Definition + "\n")
		}
	}
	if len(pack.Objects) > 0 {
		b.WriteString("\n## Approved objects\n")
		for _, obj := range pack.Objects {
			b.WriteString("### " + obj.Name + " (" + obj.Kind + ")\n")
			if obj.Description != "" {
				b.WriteString(obj.Description + "\n")
			}
			if len(obj.Columns) > 0 {
				b.WriteString("- Columns: " + strings.Join(obj.Columns, ", ") + "\n")
			}
		}
	}
	b.WriteString("\n_Sensitive-looking columns were omitted. Do not paste raw production rows into external tools._\n")
	return b.String()
}
