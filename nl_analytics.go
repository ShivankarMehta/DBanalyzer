package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const nlAnalyticsSessionSchema = `
CREATE TABLE IF NOT EXISTS nl_analytics_sessions(
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, snapshot TEXT NOT NULL,
  title TEXT NOT NULL, turns BLOB NOT NULL, updated INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS nl_analytics_sessions_ws ON nl_analytics_sessions(workspace, updated DESC);
`

type schemaLinkHit struct {
	Table   string   `json:"table"`
	Columns []string `json:"columns,omitempty"`
	FKs     []string `json:"foreign_keys,omitempty"`
	Score   int      `json:"score"`
	Reason  string   `json:"reason,omitempty"`
}

type nlAnalyticsRequest struct {
	inspection
	Action   string `json:"action"`
	Snapshot string `json:"snapshot_id"`
	Question string `json:"question"`
	Session  string `json:"session_id,omitempty"`
	Dialect  string `json:"dialect,omitempty"`
	MaxLoops int    `json:"max_loops,omitempty"`
	Execute  bool   `json:"execute,omitempty"`
	Budget   int    `json:"schema_budget,omitempty"`
}

type nlCorrectionAttempt struct {
	Attempt int    `json:"attempt"`
	Status  string `json:"status"`
	Detail  string `json:"detail,omitempty"`
	SQL     string `json:"sql,omitempty"`
}

type nlAnalyticsResult struct {
	SessionID   string                `json:"session_id,omitempty"`
	Dialect     string                `json:"dialect"`
	Question    string                `json:"question"`
	SchemaLinks []schemaLinkHit       `json:"schema_links"`
	Glossary    []workspaceItem       `json:"glossary,omitempty"`
	Plan        *reportPlan           `json:"plan,omitempty"`
	SQL         string                `json:"sql,omitempty"`
	Mongosh     string                `json:"mongosh,omitempty"`
	Evidence    *reportData           `json:"evidence,omitempty"`
	Chart       string                `json:"chart,omitempty"`
	Answer      string                `json:"answer,omitempty"`
	Corrections []nlCorrectionAttempt `json:"corrections,omitempty"`
	Turns       []record              `json:"turns,omitempty"`
	UsedObjects []string              `json:"used_objects,omitempty"`
}

func normalizeSQLDialect(engine, requested string) string {
	requested = strings.ToLower(strings.TrimSpace(requested))
	if requested != "" {
		switch requested {
		case "sqlite", "mysql", "mariadb", "postgresql", "postgres", "sqlserver", "mssql", "oracle", "bigquery", "snowflake", "mongodb":
			if requested == "postgres" {
				return "postgresql"
			}
			if requested == "mssql" {
				return "sqlserver"
			}
			if requested == "mariadb" {
				return "mysql"
			}
			return requested
		}
	}
	switch strings.ToLower(engine) {
	case "demo", "demo-mysql":
		return "mysql"
	case "demo-postgresql":
		return "postgresql"
	case "demo-mongodb", "mongodb":
		return "mongodb"
	case "sqlite", "mysql", "postgresql", "sqlserver", "oracle", "bigquery":
		return strings.ToLower(engine)
	default:
		return "sqlite"
	}
}

func linkSchemaObjects(c catalog, question string, glossary []workspaceItem) []schemaLinkHit {
	terms := searchWords(glossarySearch(question, glossary))
	hits := make([]schemaLinkHit, 0, len(c.Objects))
	for _, obj := range c.Objects {
		score := 0
		matchedCols := []string{}
		fks := []string{}
		nameWords := searchWords(obj.Name)
		for _, term := range terms {
			for _, word := range nameWords {
				if word == term {
					score += 4
				}
			}
		}
		for _, field := range obj.Fields {
			name := recordString(field, "name")
			for _, term := range terms {
				for _, word := range searchWords(name) {
					if word == term {
						score += 2
						matchedCols = append(matchedCols, name)
						break
					}
				}
			}
		}
		for _, ref := range obj.References {
			target := recordString(ref, "table")
			if target == "" {
				target = recordString(ref, "referenced_table")
			}
			column := recordString(ref, "column")
			if target != "" {
				edge := obj.Name + "→" + target
				if column != "" {
					edge += "(" + column + ")"
				}
				fks = append(fks, edge)
				for _, term := range terms {
					if strings.Contains(strings.ToLower(target), term) {
						score++
					}
				}
			}
		}
		if score == 0 && len(terms) == 0 {
			score = 1
		}
		if score > 0 {
			reason := "name/column overlap with question tokens"
			if len(glossary) > 0 {
				reason += " + glossary RAG"
			}
			hits = append(hits, schemaLinkHit{
				Table: obj.Name, Columns: uniqueStrings(matchedCols), FKs: uniqueStrings(fks),
				Score: score, Reason: reason,
			})
		}
	}
	for i := 0; i < len(hits); i++ {
		for j := i + 1; j < len(hits); j++ {
			if hits[j].Score > hits[i].Score || (hits[j].Score == hits[i].Score && hits[j].Table < hits[i].Table) {
				hits[i], hits[j] = hits[j], hits[i]
			}
		}
	}
	if len(hits) > 12 {
		hits = hits[:12]
	}
	return hits
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func renderDialectSQL(dialect string, plan reportPlan, command reportCommand) string {
	if command.SQL != "" && (dialect == "sqlite" || dialect == "mysql" || dialect == "postgresql") {
		return adaptSQLDialect(command.SQL, dialect)
	}
	if dialect == "mongodb" {
		return command.Mongosh
	}
	quote := func(name string) string {
		switch dialect {
		case "mysql":
			return "`" + strings.ReplaceAll(name, "`", "``") + "`"
		case "sqlserver":
			return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
		default:
			return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
		}
	}
	table := quote(plan.Table)
	switch plan.Operation {
	case "count":
		return fmt.Sprintf("SELECT %s AS category, COUNT(*) AS value FROM %s GROUP BY 1 ORDER BY 2 DESC", quote(plan.Group), table)
	case "sum", "avg", "min", "max":
		return fmt.Sprintf("SELECT %s AS category, %s(%s) AS value FROM %s GROUP BY 1",
			quote(plan.Group), strings.ToUpper(plan.Operation), quote(plan.Measure), table)
	default:
		cols := plan.Columns
		if len(cols) == 0 {
			cols = []string{"*"}
		}
		quoted := make([]string, len(cols))
		for i, col := range cols {
			if col == "*" {
				quoted[i] = "*"
			} else {
				quoted[i] = quote(col)
			}
		}
		limit := " LIMIT 100"
		if dialect == "sqlserver" {
			return "SELECT TOP (100) " + strings.Join(quoted, ", ") + " FROM " + table
		}
		if dialect == "oracle" {
			limit = " FETCH FIRST 100 ROWS ONLY"
		}
		return "SELECT " + strings.Join(quoted, ", ") + " FROM " + table + limit
	}
}

func adaptSQLDialect(sql, dialect string) string {
	switch dialect {
	case "mysql":
		return strings.ReplaceAll(sql, `"`, "`")
	case "postgresql", "sqlite":
		return sql
	case "sqlserver":
		out := strings.ReplaceAll(sql, `"`, "")
		if strings.Contains(strings.ToUpper(out), " LIMIT ") {
			out = strings.Replace(out, "SELECT ", "SELECT TOP (100) ", 1)
			out = strings.Split(out, " LIMIT ")[0]
		}
		return out
	case "bigquery", "snowflake":
		return sql
	default:
		return sql
	}
}

func (s *appState) runNLAnalytics(ctx context.Context, input nlAnalyticsRequest) (nlAnalyticsResult, error) {
	result := nlAnalyticsResult{Question: strings.TrimSpace(input.Question)}
	if result.Question == "" || len([]rune(result.Question)) > 2000 {
		return result, errors.New("enter a question up to 2,000 characters")
	}
	if input.Snapshot == "" {
		return result, errors.New("inspect a source before asking")
	}
	switch input.Action {
	case "", "ask", "correct":
		if input.Action == "" {
			input.Action = "ask"
		}
		input.Execute = true
	case "plan", "link":
		input.Execute = false
	case "turns":
		return s.nlAnalyticsTurns(ctx, input.Session)
	default:
		return result, errors.New("choose ask, plan, link, correct, or turns")
	}

	budget := input.Budget
	if budget <= 0 {
		budget = schemaPromptBytes
	}
	if budget > schemaPromptBytes {
		budget = schemaPromptBytes
	}
	glossary := s.relevantGlossary(ctx, input.Snapshot, result.Question)
	docs, _ := s.relevantContext(ctx, input.Snapshot, result.Question)
	search := contextSearch(glossarySearch(result.Question, glossary), docs)
	scoped, names, err := s.retrieveCatalogWithin(ctx, input.Snapshot, search, "", budget)
	if err != nil {
		return result, err
	}
	result.Glossary = glossary
	result.UsedObjects = names
	result.SchemaLinks = linkSchemaObjects(scoped, result.Question, glossary)
	result.Dialect = normalizeSQLDialect(scoped.Engine, input.Dialect)
	if input.Action == "link" {
		return result, nil
	}
	if len(scoped.Objects) == 0 {
		result.Answer = "Which table, column, or metric should I use?"
		return result, nil
	}

	maxLoops := input.MaxLoops
	if maxLoops <= 0 {
		maxLoops = 3
	}
	if maxLoops > 5 {
		maxLoops = 5
	}

	draftInput := reportDraftInput{
		Description: result.Question,
		Snapshot:    input.Snapshot,
		Schema:      scoped,
		Glossary:    glossary,
		Context:     docs,
		Demo:        scoped.DemoID == "demo-mongodb",
	}
	var draft reportDraft
	var lastErr error
	for attempt := 1; attempt <= maxLoops; attempt++ {
		correction := nlCorrectionAttempt{Attempt: attempt, Status: "running"}
		if attempt > 1 && lastErr != nil {
			draftInput.PreviousRequest = "Previous attempt failed: " + lastErr.Error() + ". Rewrite a safer validated plan."
			correction.Detail = "Rewriting after: " + lastErr.Error()
		}
		draft, err = draftConfigured(ctx, draftInput)
		if err != nil {
			if attempt == 1 {
				if fallback, ok := heuristicNLPlan(scoped, result.SchemaLinks, result.Question); ok {
					draft = fallback
					err = nil
					correction.Detail = "Used schema-link heuristic plan (AI drafting unavailable)"
				}
			}
		}
		if err != nil {
			lastErr = err
			correction.Status = "failed"
			correction.Detail = err.Error()
			result.Corrections = append(result.Corrections, correction)
			continue
		}
		if draft.Plan == nil {
			result.Answer = draft.Clarification
			correction.Status = "clarification"
			correction.Detail = draft.Clarification
			result.Corrections = append(result.Corrections, correction)
			sessionID, turns, _ := s.saveNLAnalyticsTurn(ctx, input, result)
			result.SessionID, result.Turns = sessionID, turns
			return result, nil
		}
		result.Plan = draft.Plan
		result.SQL = draft.SQL
		result.Mongosh = draft.Mongosh
		result.Chart = draft.Plan.Chart
		if result.SQL == "" && draft.Plan != nil {
			result.SQL = renderDialectSQL(result.Dialect, *draft.Plan, draft.reportCommand)
		} else if result.SQL != "" {
			result.SQL = adaptSQLDialect(result.SQL, result.Dialect)
		}
		correction.SQL = result.SQL
		if !input.Execute && input.Action != "correct" {
			correction.Status = "planned"
			result.Corrections = append(result.Corrections, correction)
			result.Answer = "Validated plan ready. Enable execute to run the self-correcting observe loop."
			sessionID, turns, _ := s.saveNLAnalyticsTurn(ctx, input, result)
			result.SessionID, result.Turns = sessionID, turns
			return result, nil
		}

		reportInput := reportInput{inspection: input.inspection, Snapshot: input.Snapshot, reportPlan: *draft.Plan}
		meta, metaErr := s.catalogMeta(ctx, input.Snapshot)
		if metaErr == nil {
			reportInput.Engine = meta.Engine
			reportInput.ConnectorID = meta.ConnectorID
		}
		if bindErr := bindReport(ctx, s, &reportInput); bindErr != nil {
			lastErr = bindErr
			correction.Status = "observe_failed"
			correction.Detail = bindErr.Error()
			result.Corrections = append(result.Corrections, correction)
			continue
		}
		queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		data, runErr := buildReport(queryCtx, scaleSource(reportInput))
		cancel()
		if runErr != nil {
			lastErr = runErr
			correction.Status = "observe_failed"
			correction.Detail = runErr.Error()
			result.Corrections = append(result.Corrections, correction)
			continue
		}
		if len(data.Rows) == 0 {
			lastErr = errors.New("empty result set")
			correction.Status = "empty"
			correction.Detail = "No rows returned; rewriting"
			result.Corrections = append(result.Corrections, correction)
			draftInput.PreviousRequest = "The previous plan returned no rows. Choose a broader grouping or different filters."
			continue
		}
		result.Evidence = &data
		result.SQL = data.SQL
		if result.SQL == "" {
			result.SQL = renderDialectSQL(result.Dialect, *draft.Plan, reportCommand{SQL: data.SQL, Mongosh: data.Mongosh})
		}
		result.Mongosh = data.Mongosh
		correction.Status = "success"
		correction.Detail = fmt.Sprintf("%d evidence rows", len(data.Rows))
		correction.SQL = result.SQL
		result.Corrections = append(result.Corrections, correction)
		result.Answer = fmt.Sprintf("Answer grounded in %s with %d row preview.", strings.Join(names, ", "), len(data.Rows))
		if config, key, credErr := selectedCredentialsFor(ctx); credErr == nil {
			safe := maskReportEvidence(data)
			messages, fitErr := fitDataEvidence(withOutputBudget(ctx, 640), result.Question, draft.Plan, &safe)
			if fitErr == nil {
				if narrative, genErr := generateWith(ctx, analysisAIConfig(config), key, messages); genErr == nil && strings.TrimSpace(narrative) != "" {
					result.Answer = narrative
				}
			}
		}
		sessionID, turns, _ := s.saveNLAnalyticsTurn(ctx, input, result)
		result.SessionID = sessionID
		result.Turns = turns
		return result, nil
	}
	if lastErr != nil {
		result.Answer = "Could not produce a successful plan after self-correction: " + lastErr.Error()
		return result, nil
	}
	return result, errors.New("self-correction exhausted without a usable plan")
}

func (s *appState) saveNLAnalyticsTurn(ctx context.Context, input nlAnalyticsRequest, result nlAnalyticsResult) (string, []record, error) {
	workspace := currentWorkspace(ctx).id
	sessionID := strings.TrimSpace(input.Session)
	if sessionID == "" {
		sessionID = rand.Text()
	}
	turn := record{
		"question": result.Question, "answer": result.Answer, "sql": result.SQL,
		"objects": result.UsedObjects, "chart": result.Chart, "dialect": result.Dialect,
		"links": result.SchemaLinks, "at": time.Now().UTC().Format(time.RFC3339),
	}
	var raw []byte
	var title string
	err := s.db.QueryRowContext(ctx, "SELECT title, turns FROM nl_analytics_sessions WHERE id=? AND workspace=?", sessionID, workspace).Scan(&title, &raw)
	turns := []record{}
	if err == nil {
		_ = json.Unmarshal(raw, &turns)
	} else {
		title = "NL analytics"
		if len(result.Question) > 60 {
			title = result.Question[:60]
		} else if result.Question != "" {
			title = result.Question
		}
	}
	turns = append(turns, turn)
	if len(turns) > 20 {
		turns = turns[len(turns)-20:]
	}
	payload, err := json.Marshal(turns)
	if err != nil {
		return sessionID, turns, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO nl_analytics_sessions(id,workspace,snapshot,title,turns,updated)
		VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET turns=excluded.turns, updated=excluded.updated, snapshot=excluded.snapshot`,
		sessionID, workspace, input.Snapshot, title, payload, time.Now().Unix())
	return sessionID, turns, err
}

func heuristicNLPlan(c catalog, links []schemaLinkHit, question string) (reportDraft, bool) {
	if len(c.Objects) == 0 {
		return reportDraft{}, false
	}
	table := c.Objects[0].Name
	if len(links) > 0 {
		table = links[0].Table
	}
	var obj *object
	for i := range c.Objects {
		if c.Objects[i].Name == table {
			obj = &c.Objects[i]
			break
		}
	}
	if obj == nil {
		obj = &c.Objects[0]
		table = obj.Name
	}
	group := ""
	measure := ""
	for _, field := range obj.Fields {
		name := recordString(field, "name")
		kind := strings.ToLower(recordString(field, "type"))
		if group == "" && (strings.Contains(name, "status") || strings.Contains(name, "region") || strings.Contains(name, "name") || strings.Contains(name, "category")) {
			group = name
		}
		if measure == "" && (strings.Contains(kind, "int") || strings.Contains(kind, "real") || strings.Contains(kind, "num") || strings.Contains(kind, "decimal") || strings.Contains(name, "count") || strings.Contains(name, "total") || strings.Contains(name, "amount")) {
			measure = name
		}
	}
	q := strings.ToLower(question)
	plan := reportPlan{Table: table, Chart: "bar", Order: "value"}
	switch {
	case strings.Contains(q, "average") || strings.Contains(q, "avg"):
		if group == "" || measure == "" {
			return reportDraft{}, false
		}
		plan.Operation, plan.Group, plan.Measure = "avg", group, measure
	case measure != "" && (strings.Contains(q, "sum") || strings.Contains(q, "total") || strings.Contains(q, "revenue")):
		if group == "" {
			return reportDraft{}, false
		}
		plan.Operation, plan.Group, plan.Measure = "sum", group, measure
	case group != "":
		plan.Operation, plan.Group = "count", group
	default:
		cols := []string{}
		for _, field := range obj.Fields[:min(4, len(obj.Fields))] {
			cols = append(cols, recordString(field, "name"))
		}
		if len(cols) == 0 {
			return reportDraft{}, false
		}
		plan.Operation, plan.Columns, plan.Chart, plan.Order = "detail", cols, "table", "category"
	}
	if _, err := describeReport(plan); err != nil {
		return reportDraft{}, false
	}
	if _, err := validateReportCatalog(c, plan); err != nil {
		return reportDraft{}, false
	}
	command, _ := previewReportCommand(reportInput{inspection: inspection{Engine: c.Engine}, reportPlan: plan, Snapshot: c.SnapshotID})
	return reportDraft{Plan: &plan, UsedObjects: []string{table}, reportCommand: command}, true
}

func (s *appState) nlAnalyticsTurns(ctx context.Context, sessionID string) (nlAnalyticsResult, error) {
	workspace := currentWorkspace(ctx).id
	if sessionID == "" {
		return nlAnalyticsResult{}, errors.New("choose a session")
	}
	var raw []byte
	var snapshot string
	err := s.db.QueryRowContext(ctx, "SELECT snapshot, turns FROM nl_analytics_sessions WHERE id=? AND workspace=?", sessionID, workspace).Scan(&snapshot, &raw)
	if err != nil {
		return nlAnalyticsResult{}, errors.New("session not found")
	}
	var turns []record
	_ = json.Unmarshal(raw, &turns)
	return nlAnalyticsResult{SessionID: sessionID, Turns: turns, Question: snapshot}, nil
}
