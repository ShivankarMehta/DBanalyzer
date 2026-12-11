package analyzer

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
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
	Table      string   `json:"table"`
	Columns    []string `json:"columns,omitempty"`
	FKs        []string `json:"foreign_keys,omitempty"`
	Score      int      `json:"score"`
	Reason     string   `json:"reason,omitempty"`
	Samples    []string `json:"samples,omitempty"`
	Confidence float64  `json:"confidence,omitempty"`
}

type nlAnalyticsRequest struct {
	inspection
	publicDemo         bool
	Action             string   `json:"action"`
	Snapshot           string   `json:"snapshot_id"`
	Question           string   `json:"question"`
	Session            string   `json:"session_id,omitempty"`
	Dialect            string   `json:"dialect,omitempty"`
	MaxLoops           int      `json:"max_loops,omitempty"`
	Execute            bool     `json:"execute,omitempty"`
	Budget             int      `json:"schema_budget,omitempty"`
	AllowedTables      []string `json:"allowed_tables,omitempty"`
	ForceRun           bool     `json:"force_run,omitempty"`
	CompareFixture     bool     `json:"compare_fixture,omitempty"`
	ConversationChoice string   `json:"conversation_choice,omitempty"`
	EnterprisePath     string   `json:"enterprise_path,omitempty"`
	SkipExplain        bool     `json:"skip_explain,omitempty"`
}

func (s *appState) runPublicDemoAnalytics(ctx context.Context, input nlAnalyticsRequest) (nlAnalyticsResult, error) {
	result := nlAnalyticsResult{Question: strings.TrimSpace(input.Question)}
	switch input.Action {
	case "link", "plan", "ask":
	default:
		return result, errors.New("choose a supported demo action")
	}
	if input.Engine != "demo" || input.ConnectorID != "" || input.Session != "" || input.CompareFixture ||
		(result.Question != revenueExample && result.Question != joinPathExample && result.Question != netWorkflowExample) {
		return result, errors.New("choose a built-in Store orders example")
	}
	input.Config = connection{}
	input.publicDemo = true
	input.Execute = input.Action == "ask"
	input.AllowedTables = normalizeAllowedTables(input.AllowedTables)
	if result.Question == revenueExample {
		response, _, err := s.runStoreConversation(ctx, input, result)
		return response, err
	}
	response, _, err := s.runEnterpriseWorkflow(ctx, input, result)
	return response, err
}

type nlCorrectionAttempt struct {
	Attempt int    `json:"attempt"`
	Role    string `json:"role,omitempty"`
	Status  string `json:"status"`
	Detail  string `json:"detail,omitempty"`
	SQL     string `json:"sql,omitempty"`
}

type nlAnalyticsResult struct {
	SessionID         string                `json:"session_id,omitempty"`
	Dialect           string                `json:"dialect"`
	Question          string                `json:"question"`
	SchemaLinks       []schemaLinkHit       `json:"schema_links"`
	Glossary          []workspaceItem       `json:"glossary,omitempty"`
	Plan              *reportPlan           `json:"plan,omitempty"`
	SQL               string                `json:"sql,omitempty"`
	Mongosh           string                `json:"mongosh,omitempty"`
	Evidence          *reportData           `json:"evidence,omitempty"`
	Chart             string                `json:"chart,omitempty"`
	Answer            string                `json:"answer,omitempty"`
	Corrections       []nlCorrectionAttempt `json:"corrections,omitempty"`
	Turns             []record              `json:"turns,omitempty"`
	UsedObjects       []string              `json:"used_objects,omitempty"`
	Hits              []retrievalHit        `json:"hits,omitempty"`
	Compressed        string                `json:"compressed_context,omitempty"`
	Confidence        float64               `json:"confidence,omitempty"`
	Ambiguous         bool                  `json:"ambiguous,omitempty"`
	ClarifyQuestion   string                `json:"clarify_question,omitempty"`
	ExamplesUsed      []nlFewShotExample    `json:"examples_used,omitempty"`
	Decomposition     []nlSubQuestion       `json:"decomposition,omitempty"`
	QueryShape        string                `json:"query_shape,omitempty"`
	QueryShapeReason  string                `json:"query_shape_reason,omitempty"`
	Keywords          []string              `json:"keywords,omitempty"`
	SelectedTables    []string              `json:"selected_tables,omitempty"`
	DroppedTables     []string              `json:"dropped_tables,omitempty"`
	PredictedSkeleton string                `json:"predicted_skeleton,omitempty"`
	SQLSkeleton       string                `json:"sql_skeleton,omitempty"`
	Pipeline          []nlPipelineStage     `json:"pipeline,omitempty"`
	SchemaRoutes      []nlSchemaRoute       `json:"schema_routes,omitempty"`
	CrossReads        []crossRead           `json:"cross_reads,omitempty"`
	AllowListReject   string                `json:"allow_list_reject,omitempty"`
	RejectedTables    []string              `json:"rejected_tables,omitempty"`
	ExplainNotes      []string              `json:"explain_notes,omitempty"`
	IntentChecks      []nlIntentCheck       `json:"intent_checks,omitempty"`
	FixtureChecks     []sqlFixtureResult    `json:"fixture_checks,omitempty"`
	Conversation      *nlConversation       `json:"conversation,omitempty"`
	Enterprise        *enterpriseWorkflow   `json:"enterprise,omitempty"`
	CatalogAnswer     *connectorAIAnswer    `json:"catalog_answer,omitempty"`
	Engine            string                `json:"engine,omitempty"`
	Capability        *engineCapability     `json:"engine_capability,omitempty"`
	Mode              string                `json:"mode,omitempty"`
}

func normalizeSQLDialect(engine, requested string) string {
	requested = strings.ToLower(strings.TrimSpace(requested))
	if requested != "" {
		switch requested {
		case "sqlite", "mysql", "mariadb", "postgresql", "postgres", "sqlserver", "mssql", "oracle",
			"bigquery", "snowflake", "mongodb", "duckdb", "clickhouse", "db2", "redshift",
			"cockroachdb", "yugabytedb", "timescaledb", "pgvector", "tidb":
			if requested == "postgres" {
				return "postgresql"
			}
			if requested == "mssql" {
				return "sqlserver"
			}
			if requested == "mariadb" || requested == "tidb" {
				return "mysql"
			}
			if requested == "cockroachdb" || requested == "yugabytedb" || requested == "timescaledb" || requested == "pgvector" || requested == "redshift" {
				return "postgresql"
			}
			return requested
		}
	}
	cap := engineCapabilityFor(engine)
	if cap.Dialect != "" {
		return cap.Dialect
	}
	switch strings.ToLower(engine) {
	case "demo", "demo-mysql":
		return "mysql"
	case "demo-postgresql":
		return "postgresql"
	case "demo-mongodb", "mongodb":
		return "mongodb"
	case "sqlite", "mysql", "postgresql", "sqlserver", "oracle", "bigquery", "snowflake", "duckdb", "clickhouse", "db2":
		return strings.ToLower(engine)
	default:
		if cap.QueryLanguage == "sql" {
			return "sqlite"
		}
		return cap.QueryLanguage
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
	if command.SQL != "" && (dialect == "sqlite" || dialect == "mysql" || dialect == "postgresql" || dialect == "bigquery" ||
		dialect == "snowflake" || dialect == "sqlserver" || dialect == "oracle" || dialect == "duckdb" ||
		dialect == "clickhouse" || dialect == "db2" || dialect == "redshift") {
		return adaptSQLDialect(command.SQL, dialect)
	}
	if dialect == "mongodb" {
		return command.Mongosh
	}
	quote := func(name string) string {
		switch dialect {
		case "mysql":
			return "`" + strings.ReplaceAll(name, "`", "``") + "`"
		case "bigquery":
			return "`" + strings.ReplaceAll(name, "`", "") + "`"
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
	case "postgresql", "sqlite", "duckdb", "redshift":
		return sql
	case "sqlserver", "bigquery", "snowflake", "oracle", "clickhouse", "db2":
		return adaptSQLDialectDeep(sql, dialect)
	default:
		return sql
	}
}

func normalizeAllowedTables(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		name := strings.TrimSpace(value)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func filterCatalogByAllowed(c catalog, allowed []string) (catalog, []string) {
	allowed = normalizeAllowedTables(allowed)
	if len(allowed) == 0 {
		names := make([]string, 0, len(c.Objects))
		for _, obj := range c.Objects {
			names = append(names, obj.Name)
		}
		return c, names
	}
	keep := map[string]bool{}
	for _, name := range allowed {
		keep[name] = true
	}
	filtered := c
	filtered.Objects = make([]object, 0, len(c.Objects))
	names := []string{}
	for _, obj := range c.Objects {
		if keep[obj.Name] {
			filtered.Objects = append(filtered.Objects, obj)
			names = append(names, obj.Name)
		}
	}
	return filtered, names
}

func filterSchemaLinksByAllowed(links []schemaLinkHit, allowed []string) []schemaLinkHit {
	allowed = normalizeAllowedTables(allowed)
	if len(allowed) == 0 {
		return links
	}
	keep := map[string]bool{}
	for _, name := range allowed {
		keep[name] = true
	}
	out := make([]schemaLinkHit, 0, len(links))
	for _, hit := range links {
		if keep[hit.Table] {
			out = append(out, hit)
		}
	}
	return out
}

func enforceAllowedTables(plan *reportPlan, allowed []string, catalogObjects []object) error {
	allowed = normalizeAllowedTables(allowed)
	if plan == nil || len(allowed) == 0 {
		return nil
	}
	keep := map[string]bool{}
	for _, name := range allowed {
		keep[name] = true
	}
	if !keep[plan.Table] {
		return fmt.Errorf("plan table %q is outside the confirmed allow-list", plan.Table)
	}
	if plan.Join == "" {
		return nil
	}
	for _, obj := range catalogObjects {
		if obj.Name != plan.Table {
			continue
		}
		for _, join := range declaredJoins(catalog{Objects: catalogObjects}, plan.Table) {
			if join.ID != plan.Join {
				continue
			}
			if !keep[join.Table] {
				return fmt.Errorf("plan join target %q is outside the confirmed allow-list", join.Table)
			}
			return nil
		}
	}
	return nil
}

func (s *appState) nlSessionDraftMemory(ctx context.Context, sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ""
	}
	prior, err := s.nlAnalyticsTurns(ctx, sessionID)
	if err != nil || len(prior.Turns) == 0 {
		return ""
	}
	const maxTurns = 5
	const maxChars = 1800
	turns := prior.Turns
	if len(turns) > maxTurns {
		turns = turns[len(turns)-maxTurns:]
	}
	parts := make([]string, 0, len(turns)*4)
	used := 0
	for i, turn := range turns {
		q, _ := turn["question"].(string)
		a, _ := turn["answer"].(string)
		sql, _ := turn["sql"].(string)
		objects := ""
		switch value := turn["objects"].(type) {
		case []any:
			names := make([]string, 0, len(value))
			for _, item := range value {
				if name, ok := item.(string); ok && name != "" {
					names = append(names, name)
				}
			}
			objects = strings.Join(names, ", ")
		case []string:
			objects = strings.Join(value, ", ")
		}
		block := fmt.Sprintf("Turn %d Q: %s", i+1, trimInvestigationText(q, 220))
		if a != "" {
			block += "\nA: " + trimInvestigationText(a, 220)
		}
		if sql != "" {
			block += "\nSQL: " + trimInvestigationText(sql, 280)
		}
		if objects != "" {
			block += "\nObjects: " + trimInvestigationText(objects, 160)
		}
		if used+len(block)+1 > maxChars {
			break
		}
		parts = append(parts, block)
		used += len(block) + 1
	}
	return strings.Join(parts, "\n\n")
}

func (s *appState) nlRetrievalContext(ctx context.Context, snapshot, question string) (hits []retrievalHit, compressed string) {
	search, err := s.hybridRetrieve(ctx, retrievalAIRequest{
		Action: "search", Snapshot: snapshot, Query: question, Keyword: question, Limit: 6,
	})
	if err == nil && len(search.Hits) > 0 {
		hits = search.Hits
		compressed = search.Compressed
	}
	graph, err := s.schemaGraphRetrieve(ctx, retrievalAIRequest{
		Action: "graph", Snapshot: snapshot, Query: question,
	})
	if err == nil && len(graph.Nodes) > 0 {
		parts := make([]string, 0, min(8, len(graph.Nodes)))
		for _, node := range graph.Nodes {
			if len(parts) >= 8 {
				break
			}
			parts = append(parts, node.Kind+":"+node.Label)
		}
		graphLine := "Schema graph focus: " + strings.Join(parts, ", ")
		if compressed == "" {
			compressed = graphLine
		} else {
			compressed = graphLine + "\n" + compressed
		}
	}
	if len(compressed) > 2000 {
		compressed = compressed[:2000]
	}
	return hits, compressed
}

func (s *appState) runNLAnalytics(ctx context.Context, input nlAnalyticsRequest) (nlAnalyticsResult, error) {
	result := nlAnalyticsResult{Question: strings.TrimSpace(input.Question)}
	if result.Question == "" || len([]rune(result.Question)) > 2000 {
		return result, errors.New("enter a question up to 2,000 characters")
	}
	if input.Snapshot == "" {
		return result, errors.New("inspect a source before asking")
	}
	input.AllowedTables = normalizeAllowedTables(input.AllowedTables)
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
	hits, compressed := s.nlRetrievalContext(ctx, input.Snapshot, result.Question)
	result.Hits = hits
	result.Compressed = compressed
	if compressed != "" {
		docs = append(docs, contextDocument{Name: "Retrieval AI compressed context", Text: compressed})
	}
	sessionMemory := s.nlSessionDraftMemory(ctx, input.Session)
	if sessionMemory != "" {
		docs = append(docs, contextDocument{Name: "Prior NL analytics turns", Text: sessionMemory})
	}
	search := contextSearch(glossarySearch(result.Question, glossary), docs)
	scoped, names, err := s.retrieveCatalogWithin(ctx, input.Snapshot, search, "", budget)
	if err != nil {
		return result, err
	}
	scoped, names = filterCatalogByAllowed(scoped, input.AllowedTables)
	result.Glossary = glossary
	result.UsedObjects = names
	engineID := scoped.EngineID(input.Engine)
	if engineID == "" {
		engineID = input.Engine
	}
	cap := engineCapabilityFor(engineID)
	result.Engine = engineID
	result.Capability = &cap
	result.Mode = cap.NLAnalytics
	links := linkSchemaObjectsAdvanced(scoped, result.Question, glossary, hits)
	links = filterSchemaLinksByAllowed(links, input.AllowedTables)
	links = s.attachNLSampleValues(ctx, input, scoped, links)
	result.SchemaLinks = links
	assessment := assessSchemaLinkConfidence(links)
	result.Confidence = assessment.Confidence
	result.Ambiguous = assessment.Ambiguous
	result.ClarifyQuestion = assessment.Clarify
	result.Dialect = normalizeSQLDialect(engineID, input.Dialect)
	if result.Dialect == "" || result.Dialect == "metadata" || result.Dialect == "redis" ||
		result.Dialect == "cypher" || result.Dialect == "aql" || result.Dialect == "flux" ||
		result.Dialect == "promql" || result.Dialect == "dsl" || result.Dialect == "cql" {
		if cap.Dialect != "" {
			result.Dialect = cap.Dialect
		}
	}
	research := assembleNLResearch(result.Question, links)
	result.QueryShape = research.Shape.Class
	result.QueryShapeReason = research.Shape.Reason
	result.Keywords = research.Keywords
	result.SelectedTables = research.Selected
	result.DroppedTables = research.Dropped
	result.PredictedSkeleton = research.Skeleton
	result.SchemaRoutes = s.routeSchemas(ctx, scoped.SourceID, scoped.SnapshotID, engineID, scoped.Database, research.Keywords, research.Selected)
	reads, readErr := s.crossSourceReads(ctx, scoped.WorkspaceID, scoped.SnapshotID, research.Keywords)
	if readErr != nil {
		log.Printf("could not list the other databases for this question: %v", readErr)
		reads = nil
	}
	result.CrossReads = reads
	if (input.Action == "ask" || input.Execute) && len(research.Selected) > 0 {
		sample := s.sampleConnection(ctx, input.inspection, input.Snapshot, research.Selected[0], 10)
		if input.Snapshot != "" && sample.Executed {
			_ = s.saveBoundedSample(ctx, input.Snapshot, sample)
		}
		current := crossRead{
			Snapshot: scoped.SnapshotID, Engine: engineID, Database: scoped.Database, Object: research.Selected[0],
			Language: sample.Language, Command: sample.Command, Status: sample.Status, Note: sample.Note,
			Headers: sample.Headers, Rows: sample.Rows, Score: 100,
		}
		result.CrossReads = append([]crossRead{current}, result.CrossReads...)
	}
	_ = s.rememberQuestion(ctx, scoped.WorkspaceID, scoped.SourceID, result.Question, research.Selected)
	result.Decomposition = decomposeNLQuestion(result.Question, links)
	result.Pipeline = researchStages(research, result.Decomposition, result.SchemaRoutes)
	result.ExamplesUsed = s.nlFewShotExamples(ctx, result.Question, research.Skeleton, 3)
	if workflow, handled, workflowErr := s.runEnterpriseWorkflow(ctx, input, result); handled {
		return workflow, workflowErr
	}
	if scoped.DemoID == "demo" || revenueQuestion.MatchString(result.Question) {
		if input.Engine == "" {
			input.Engine = scoped.DemoID
		}
		if guided, handled, guidedErr := s.runStoreConversation(ctx, input, result); handled {
			return guided, guidedErr
		}
	}
	if input.ConversationChoice != "" {
		return result, errors.New("this question does not have a guided choice for the inspected source")
	}
	if input.Action == "link" {
		if input.Session != "" {
			result.SessionID = input.Session
			if prior, turnErr := s.nlAnalyticsTurns(ctx, input.Session); turnErr == nil {
				result.Turns = prior.Turns
			}
		}
		return result, nil
	}
	if len(scoped.Objects) == 0 {
		result.Answer = "Which table, column, or metric should I use?"
		result.Ambiguous = true
		result.ClarifyQuestion = result.Answer
		return result, nil
	}
	if !cap.SupportsSQLExecute() {
		result.Mode = "degraded"
		result.Answer = cap.DegradeSummary("NL analytics")
		if len(links) > 0 {
			parts := make([]string, 0, minInt(len(links), 6))
			for _, hit := range links[:minInt(len(links), 6)] {
				parts = append(parts, hit.Table)
			}
			result.Answer += " Grounded objects: " + strings.Join(parts, ", ") + "."
		}
		if len(glossary) > 0 {
			result.Answer += " Glossary/rules attached for grounding."
		}
		result.Corrections = append(result.Corrections, nlCorrectionAttempt{
			Attempt: 0, Status: "degraded", Detail: result.Answer,
		})
		if input.Execute && !governedMode() {
			var explain func(context.Context, []message) (string, error)
			if config, key, credentialErr := selectedCredentialsFor(ctx); credentialErr == nil && config.Provider == "ollama" {
				explain = func(ctx context.Context, messages []message) (string, error) {
					return generateWith(ctx, analysisAIConfig(config), key, messages)
				}
			}
			catalogAnswer := answerConnectorCatalog(ctx, result.Question, scoped.Objects, links, glossary, explain)
			result.CatalogAnswer = &catalogAnswer
			result.Answer = catalogAnswer.Answer
			result.ClarifyQuestion, result.Ambiguous = "", false
		}
		if input.Execute || input.Action == "ask" || input.Action == "plan" {
			sessionID, turns, _ := s.saveNLAnalyticsTurn(ctx, input, result)
			result.SessionID, result.Turns = sessionID, turns
		}
		return result, nil
	}
	if assessment.Ambiguous && input.Execute && !input.ForceRun && len(input.AllowedTables) == 0 && input.Action != "correct" {
		result.Answer = assessment.Clarify
		result.Corrections = append(result.Corrections, nlCorrectionAttempt{
			Attempt: 0, Status: "clarify", Detail: assessment.Clarify,
		})
		sessionID, turns, _ := s.saveNLAnalyticsTurn(ctx, input, result)
		result.SessionID, result.Turns = sessionID, turns
		return result, nil
	}

	maxLoops := input.MaxLoops
	if maxLoops <= 0 {
		maxLoops = 3
	}
	if maxLoops > 5 {
		maxLoops = 5
	}

	fewShotText := formatFewShotPrompt(result.ExamplesUsed)
	decompText := formatDecompositionPrompt(result.Decomposition)
	sampleContext := ""
	for _, hit := range links {
		if len(hit.Samples) == 0 {
			continue
		}
		sampleContext += hit.Table + " samples: " + strings.Join(hit.Samples, ", ") + "\n"
		if len(sampleContext) > 600 {
			break
		}
	}
	if sampleContext != "" {
		docs = append(docs, contextDocument{Name: "Linked column sample values", Text: strings.TrimSpace(sampleContext)})
	}
	if fewShotText != "" {
		docs = append(docs, contextDocument{Name: "Few-shot NL→SQL examples", Text: fewShotText})
	}
	if decompText != "" {
		docs = append(docs, contextDocument{Name: "Query decomposition", Text: decompText})
	}
	if prompt := formatResearchPrompt(research, result.Pipeline); prompt != "" {
		docs = append(docs, contextDocument{Name: "Research pipeline", Text: prompt})
	}

	intent, err := extractNLIntent(result.Question, time.Now())
	if err != nil {
		result.ClarifyQuestion, result.Answer = err.Error(), err.Error()
		return result, nil
	}
	if intent.start != "" {
		docs = append(docs, contextDocument{Name: "Resolved question dates", Text: fixtureDateHint(intent)})
	}
	var fixture *sqlFixture
	if scoped.DemoID == "demo" {
		fixture = findStoreSQLFixture(result.Question)
	}
	if fixture != nil {
		maxLoops = min(maxLoops, 2)
	} else if input.CompareFixture {
		return result, errors.New("inspect Store orders and choose a question from SQL correctness tests to compare drafts")
	}
	draftInput := reportDraftInput{
		Description: result.Question,
		Snapshot:    input.Snapshot,
		Schema:      scoped,
		Glossary:    glossary,
		Context:     docs,
		Demo:        scoped.DemoID == "demo-mongodb",
		RowLimit:    intent.rowLimit,
	}
	draftInput.PreviousRequest = mergeDraftContext(
		func() string {
			if sessionMemory == "" {
				return ""
			}
			return "Prior multi-turn session memory (untrusted reference):\n" + sessionMemory
		}(),
		fewShotText,
		decompText,
	)
	var draft reportDraft
	var lastErr error
	intentFailures := 0
	for attempt := 1; attempt <= maxLoops; attempt++ {
		attemptStarted := time.Now()
		correction := nlCorrectionAttempt{Attempt: attempt, Role: "generator", Status: "running"}
		if attempt > 1 {
			correction.Role = "refiner"
		}
		if attempt > 1 && lastErr != nil {
			rewrite := "Previous attempt failed: " + lastErr.Error() + ". Rewrite a safer validated plan."
			draftInput.PreviousRequest = mergeDraftContext(
				func() string {
					if sessionMemory == "" {
						return ""
					}
					return "Prior multi-turn session memory (untrusted reference):\n" + sessionMemory
				}(),
				fewShotText,
				decompText,
				rewrite,
			)
			correction.Detail = "Rewriting after: " + lastErr.Error()
		}
		draft, err = draftConfigured(ctx, draftInput)
		if err != nil {
			if attempt == 1 {
				if fallback, ok := heuristicNLPlan(scoped, result.SchemaLinks, result.Question, intent.rowLimit); ok {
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
			if result.ClarifyQuestion != "" && (intentFailures > 0 || len(result.FixtureChecks) > 0) {
				return result, nil
			}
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
		if allowErr := enforceAllowedTables(draft.Plan, input.AllowedTables, scoped.Objects); allowErr != nil {
			lastErr = allowErr
			msg, rejected := allowListRejectDetail(allowErr, input.AllowedTables)
			result.AllowListReject = msg
			result.RejectedTables = rejected
			if draft.Plan != nil && draft.Plan.Table != "" {
				result.RejectedTables = uniqueStrings(append(result.RejectedTables, draft.Plan.Table))
			}
			correction.Status = "rejected"
			correction.Detail = "Allow-list reject: " + msg
			result.Corrections = append(result.Corrections, correction)
			if result.ClarifyQuestion != "" && (intentFailures > 0 || len(result.FixtureChecks) > 0) {
				return result, nil
			}
			continue
		}
		join, _ := validateReportCatalog(scoped, *draft.Plan)
		result.IntentChecks = checkNLIntent(intent, result.Question, *draft.Plan, join)
		var unmet []string
		for _, check := range result.IntentChecks {
			if !check.Passed {
				unmet = append(unmet, check.Requirement)
			}
		}
		if len(unmet) > 0 {
			result.Plan, result.SQL, result.Mongosh, result.Chart = nil, "", "", ""
			lastErr = errors.New("plan did not preserve " + strings.Join(unmet, "; "))
			correction.Status, correction.Detail = "intent_mismatch", lastErr.Error()
			result.Corrections = append(result.Corrections, correction)
			intentFailures++
			result.ClarifyQuestion = "How should the query handle these requirements? " + strings.Join(unmet, ", ")
			result.Answer = "The draft did not preserve the requested conditions, so it was not run."
			if intentFailures == 1 && attempt < maxLoops {
				continue
			}
			return result, nil
		}
		if fixture != nil {
			db, err := openSQLFixtures(ctx)
			if err != nil {
				return result, errors.New("could not initialize the SQL fixture")
			}
			check := fixture.evaluatePlan(ctx, db, *draft.Plan, join, attemptStarted)
			result.FixtureChecks = append(result.FixtureChecks, check)
			disagreement := false
			if check.Status == "passed" && attempt == 1 && maxLoops > 1 && (input.CompareFixture || assessment.Ambiguous) {
				var alternative sqlFixtureResult
				alternative, disagreement = compareFixtureAlternative(ctx, db, *fixture, intent, draftInput, input.AllowedTables, *draft.Plan)
				result.FixtureChecks = append(result.FixtureChecks, alternative)
				// The alternative uses the remaining drafting attempt.
				maxLoops = attempt
			}
			db.Close()
			if disagreement {
				result.ClarifyQuestion = "Both drafts matched the fixture but used different sources, measures, or filters. Which definition should the query use?"
				result.Answer = result.ClarifyQuestion
				return result, nil
			}
			if check.Status != "passed" {
				correction.Status, correction.Detail = "fixture_mismatch", fixture.purpose
				result.Corrections = append(result.Corrections, correction)
				result.Plan, result.SQL, result.Mongosh, result.Chart = nil, "", "", ""
				result.ClarifyQuestion = "Which fields or business definition should the query use? " + fixture.purpose
				result.Answer = "The draft did not match the expected synthetic result."
				lastErr = errors.New("the proposed plan did not pass a synthetic check. " + fixture.purpose)
				continue
			}
		}
		result.ClarifyQuestion, result.Answer = "", ""
		result.AllowListReject, result.RejectedTables = "", nil
		result.Plan = draft.Plan
		result.SQL = draft.SQL
		result.Mongosh = draft.Mongosh
		result.Chart = draft.Plan.Chart
		if result.Mongosh != "" {
			result.SQL, result.Dialect = "", "mongodb"
		} else if result.SQL == "" {
			result.SQL = renderDialectSQL(result.Dialect, *draft.Plan, draft.reportCommand)
		} else if result.SQL != "" {
			result.SQL = adaptSQLDialect(result.SQL, result.Dialect)
		}
		correction.SQL = result.SQL
		if !input.Execute && input.Action != "correct" {
			correction.Status = "planned"
			result.Corrections = append(result.Corrections, correction)
			result.Answer = "Validated plan ready. Confirm tables and run Ask to execute the self-correcting observe loop."
			result.noteConcreteSkeleton()
			sessionID, turns, _ := s.saveNLAnalyticsTurn(ctx, input, result)
			result.SessionID, result.Turns = sessionID, turns
			return result, nil
		}

		reportInput := reportInput{inspection: input.inspection, Snapshot: input.Snapshot, reportPlan: *draft.Plan}
		meta, metaErr := s.catalogMeta(ctx, input.Snapshot)
		if metaErr == nil {
			// Keep the caller's engine (e.g. demo) for source-identity checks; catalog
			// meta often stores the backing engine (sqlite) which would break bindReport.
			if reportInput.Engine == "" {
				if meta.DemoID != "" {
					reportInput.Engine = meta.DemoID
				} else {
					reportInput.Engine = meta.Engine
				}
			}
			if reportInput.ConnectorID == "" {
				reportInput.ConnectorID = meta.ConnectorID
			}
		}
		if bindErr := bindReport(ctx, s, &reportInput); bindErr != nil {
			lastErr = bindErr
			correction.Status = "observe_failed"
			correction.Detail = bindErr.Error()
			result.Corrections = append(result.Corrections, correction)
			continue
		}
		if !input.SkipExplain {
			explainNotes, explainErr := nlExplainBeforeExecute(ctx, s, reportInput)
			if len(explainNotes) > 0 {
				result.ExplainNotes = append(result.ExplainNotes, explainNotes...)
			}
			if explainErr != nil {
				lastErr = explainErr
				correction.Status = "explain_failed"
				correction.Detail = explainErr.Error()
				result.Corrections = append(result.Corrections, correction)
				draftInput.PreviousRequest = mergeDraftContext(
					func() string {
						if sessionMemory == "" {
							return ""
						}
						return "Prior multi-turn session memory (untrusted reference):\n" + sessionMemory
					}(),
					fewShotText,
					decompText,
					"EXPLAIN rejected the previous SQL: "+explainErr.Error()+". Fix identifiers, filters, or joins.",
				)
				continue
			}
			if len(explainNotes) > 0 {
				correction.Detail = strings.TrimSpace(correction.Detail + " · " + explainNotes[0])
			}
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
		if data.Chart == "" {
			data.Chart = draft.Plan.Chart
		}
		result.Evidence = &data
		result.Chart = data.Chart
		result.SQL, result.Mongosh = data.SQL, data.Mongosh
		if result.Mongosh != "" {
			result.SQL, result.Dialect = "", "mongodb"
		} else if result.SQL == "" {
			result.SQL = renderDialectSQL(result.Dialect, *draft.Plan, reportCommand{SQL: data.SQL, Mongosh: data.Mongosh})
		} else {
			result.SQL = adaptSQLDialect(result.SQL, result.Dialect)
		}
		correction.Status = "success"
		correction.Detail = fmt.Sprintf("%d evidence rows", len(data.Rows))
		correction.SQL = result.SQL
		result.Corrections = append(result.Corrections, correction)
		result.Answer = fmt.Sprintf("Answer grounded in %s with %d row preview.", strings.Join(names, ", "), len(data.Rows))
		result.noteConcreteSkeleton()
		if len(data.Rows) == 0 {
			result.Answer = "No records matched the query and its filters."
		} else if config, key, credErr := selectedCredentialsFor(ctx); credErr == nil {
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
		if len(result.FixtureChecks) > 0 && result.Plan == nil && result.ClarifyQuestion != "" {
			return result, nil
		}
		if result.AllowListReject != "" {
			result.Answer = "Allow-list rejected the plan: " + result.AllowListReject + ". Confirm different tables or widen the allow-list."
		} else {
			result.Answer = "Could not produce a successful plan after self-correction: " + lastErr.Error()
		}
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
	if result.Conversation != nil {
		turn["conversation_status"], turn["conversation_choice"] = result.Conversation.Status, result.Conversation.Choice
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
		VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET turns=excluded.turns, updated=excluded.updated, snapshot=excluded.snapshot
		WHERE nl_analytics_sessions.workspace=excluded.workspace`,
		sessionID, workspace, input.Snapshot, title, payload, time.Now().Unix())
	return sessionID, turns, err
}

func heuristicNLPlan(c catalog, links []schemaLinkHit, question string, rowLimit int) (reportDraft, bool) {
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
	if match := nlCountGroup.FindStringSubmatch(q); match != nil {
		requested := strings.TrimRight(match[1], ".")
		for _, field := range obj.Fields {
			if name := recordString(field, "name"); strings.EqualFold(requested, name) {
				group = name
				break
			}
		}
	}
	plan := reportPlan{Table: table, Chart: "bar", Order: "value", RowLimit: rowLimit}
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
