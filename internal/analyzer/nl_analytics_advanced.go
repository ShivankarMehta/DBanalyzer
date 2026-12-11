package analyzer

import (
	"context"
	"database-analyzer/internal/domain"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
)

type nlFewShotExample struct {
	Question  string  `json:"question"`
	SQL       string  `json:"sql,omitempty"`
	MaskedSQL string  `json:"masked_sql,omitempty"`
	Skeleton  string  `json:"skeleton,omitempty"`
	Objects   string  `json:"objects,omitempty"`
	Score     float64 `json:"score"`
}

type nlSubQuestion struct {
	Step     int    `json:"step"`
	Question string `json:"question"`
	Focus    string `json:"focus,omitempty"`
	Tables   string `json:"tables,omitempty"`
}

type nlLinkAssessment struct {
	Confidence float64
	Ambiguous  bool
	Clarify    string
	TopGap     int
}

var nlHopCue = regexp.MustCompile(`(?i)\b(and then|for each|per\b|joined?|across|compared? to|broken?\s+down|by\s+\w+\s+and\s+\w+|their\s+\w+)\b`)

func tokenSet(text string) map[string]bool {
	out := map[string]bool{}
	for _, word := range searchWords(text) {
		out[word] = true
	}
	return out
}

func jaccardTokens(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for word := range a {
		if b[word] {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func editDistanceOne(a, b string) bool {
	if a == b {
		return true
	}
	la, lb := len(a), len(b)
	if absInt(la-lb) > 1 {
		return false
	}
	i, j, edits := 0, 0, 0
	for i < la && j < lb {
		if a[i] == b[j] {
			i++
			j++
			continue
		}
		edits++
		if edits > 1 {
			return false
		}
		if la > lb {
			i++
		} else if lb > la {
			j++
		} else {
			i++
			j++
		}
	}
	if i < la || j < lb {
		edits++
	}
	return edits <= 1
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func fieldSampleValues(field record) []string {
	out := []string{}
	for _, key := range []string{"samples", "sample_values", "examples", "example"} {
		switch value := field[key].(type) {
		case []string:
			out = append(out, value...)
		case []any:
			for _, item := range value {
				text := strings.TrimSpace(fmt.Sprint(item))
				if text != "" && text != "<nil>" {
					out = append(out, text)
				}
			}
		case string:
			if value != "" {
				out = append(out, value)
			}
		}
	}
	return uniqueStrings(out)
}

func linkSchemaObjectsAdvanced(c catalog, question string, glossary []workspaceItem, retrievalHits []retrievalHit) []schemaLinkHit {
	base := linkSchemaObjects(c, question, glossary)
	byTable := map[string]int{}
	for i, hit := range base {
		byTable[hit.Table] = i
	}
	qTerms := searchWords(glossarySearch(question, glossary))
	qSet := tokenSet(question)
	for _, term := range glossary {
		for _, word := range searchWords(term.Label + " " + term.Definition) {
			qSet[word] = true
		}
	}
	retrievalBoost := map[string]int{}
	for _, hit := range retrievalHits {
		src := strings.ToLower(strings.TrimSpace(hit.Source))
		if src == "" {
			continue
		}
		for _, obj := range c.Objects {
			name := strings.ToLower(obj.Name)
			if src == name || strings.Contains(src, name) || strings.Contains(name, src) {
				retrievalBoost[obj.Name] += 3
			}
		}
	}

	enriched := make([]schemaLinkHit, 0, len(c.Objects))
	seen := map[string]bool{}
	for _, obj := range c.Objects {
		score := 0
		matchedCols := []string{}
		samplesMatched := []string{}
		fks := []string{}
		reasons := []string{}
		nameWords := searchWords(obj.Name)
		objSet := tokenSet(obj.Name)
		for _, field := range obj.Fields {
			name := recordString(field, "name")
			objSet[strings.ToLower(name)] = true
			for _, word := range searchWords(name) {
				objSet[word] = true
			}
		}
		for _, term := range qTerms {
			for _, word := range nameWords {
				if word == term {
					score += 4
				} else if strings.HasPrefix(word, term) || strings.HasPrefix(term, word) {
					score += 2
					reasons = append(reasons, "prefix")
				} else if editDistanceOne(word, term) {
					score += 2
					reasons = append(reasons, "fuzzy")
				} else if strings.Contains(word, term) || strings.Contains(term, word) {
					score++
					reasons = append(reasons, "substring")
				}
			}
		}
		for _, field := range obj.Fields {
			name := recordString(field, "name")
			for _, term := range qTerms {
				for _, word := range searchWords(name) {
					if word == term {
						score += 2
						matchedCols = append(matchedCols, name)
					} else if strings.HasPrefix(word, term) || editDistanceOne(word, term) {
						score++
						matchedCols = append(matchedCols, name)
						reasons = append(reasons, "column-fuzzy")
					}
				}
			}
			for _, sample := range fieldSampleValues(field) {
				sampleLower := strings.ToLower(sample)
				for _, term := range qTerms {
					if sampleLower == term || strings.Contains(sampleLower, term) {
						score += 3
						matchedCols = append(matchedCols, name)
						samplesMatched = append(samplesMatched, sample)
						reasons = append(reasons, "value-link")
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
				for _, term := range qTerms {
					if strings.Contains(strings.ToLower(target), term) {
						score += 2
						reasons = append(reasons, "fk-path")
					}
				}
			}
		}
		jac := jaccardTokens(qSet, objSet)
		if jac > 0 {
			score += int(math.Round(jac * 6))
			if jac >= 0.25 {
				reasons = append(reasons, "semantic-overlap")
			}
		}
		score += retrievalBoost[obj.Name]
		if retrievalBoost[obj.Name] > 0 {
			reasons = append(reasons, "retrieval-boost")
		}
		if idx, ok := byTable[obj.Name]; ok && base[idx].Score > score {
			score = base[idx].Score
			matchedCols = append(matchedCols, base[idx].Columns...)
			fks = append(fks, base[idx].FKs...)
		}
		if score == 0 && len(qTerms) == 0 {
			score = 1
		}
		if score <= 0 {
			continue
		}
		reason := "hybrid lexical+fuzzy+path linking"
		if len(glossary) > 0 {
			reason += " + glossary"
		}
		if len(reasons) > 0 {
			reason += " (" + strings.Join(uniqueStrings(reasons), ", ") + ")"
		}
		hit := schemaLinkHit{
			Table: obj.Name, Columns: uniqueStrings(matchedCols), FKs: uniqueStrings(fks),
			Score: score, Reason: reason, Samples: uniqueStrings(samplesMatched),
		}
		enriched = append(enriched, hit)
		seen[obj.Name] = true
	}
	for _, hit := range base {
		if !seen[hit.Table] {
			enriched = append(enriched, hit)
		}
	}
	for i := 0; i < len(enriched); i++ {
		for j := i + 1; j < len(enriched); j++ {
			if enriched[j].Score > enriched[i].Score || (enriched[j].Score == enriched[i].Score && enriched[j].Table < enriched[i].Table) {
				enriched[i], enriched[j] = enriched[j], enriched[i]
			}
		}
	}
	if len(enriched) > 12 {
		enriched = enriched[:12]
	}
	total := 0
	for _, hit := range enriched {
		total += hit.Score
	}
	for i := range enriched {
		if total > 0 {
			enriched[i].Confidence = float64(enriched[i].Score) / float64(total)
		} else {
			enriched[i].Confidence = 0
		}
	}
	return enriched
}

func assessSchemaLinkConfidence(links []schemaLinkHit) nlLinkAssessment {
	if len(links) == 0 {
		return nlLinkAssessment{Confidence: 0, Ambiguous: true, Clarify: "Which table, column, or metric should I use?"}
	}
	top := links[0].Score
	second := 0
	if len(links) > 1 {
		second = links[1].Score
	}
	gap := top - second
	conf := links[0].Confidence
	if conf == 0 {
		conf = float64(top) / float64(top+second+1)
	}
	ambiguous := false
	clarify := ""
	switch {
	case top < 3:
		ambiguous = true
		clarify = fmt.Sprintf("Low confidence linking (top score %d). Confirm the table among: %s", top, joinLinkTables(links, 4))
	case gap <= 1 && len(links) > 1 && top < 10:
		ambiguous = true
		clarify = fmt.Sprintf("Ambiguous schema links: %q (score %d) vs %q (score %d). Which should I use?",
			links[0].Table, top, links[1].Table, second)
	case len(links) > 1 && links[0].Confidence > 0 && links[0].Confidence < 0.35 && gap <= 2:
		ambiguous = true
		clarify = fmt.Sprintf("Several tables look relevant (%s). Confirm before running.", joinLinkTables(links, 4))
	}
	return nlLinkAssessment{Confidence: conf, Ambiguous: ambiguous, Clarify: clarify, TopGap: gap}
}

func joinLinkTables(links []schemaLinkHit, limit int) string {
	names := make([]string, 0, limit)
	for i, hit := range links {
		if i >= limit {
			break
		}
		names = append(names, hit.Table)
	}
	return strings.Join(names, ", ")
}

func decomposeNLQuestion(question string, links []schemaLinkHit) []nlSubQuestion {
	q := strings.TrimSpace(question)
	if q == "" {
		return nil
	}
	tables := make([]string, 0, 3)
	for i, hit := range links {
		if i >= 3 {
			break
		}
		tables = append(tables, hit.Table)
	}
	multiHop := nlHopCue.MatchString(q) || len(tables) >= 2
	parts := splitNLClauses(q)
	if !multiHop && len(parts) < 2 {
		return nil
	}
	if len(parts) < 2 {
		parts = []string{q}
		if len(tables) >= 2 {
			parts = []string{
				"Identify the driving entity from " + tables[0],
				"Join related facts from " + strings.Join(tables[1:], ", ") + " for: " + q,
			}
		}
	}
	out := make([]nlSubQuestion, 0, len(parts))
	for i, part := range parts {
		if i >= 4 {
			break
		}
		focus := ""
		if i < len(tables) {
			focus = tables[i]
		}
		out = append(out, nlSubQuestion{
			Step: i + 1, Question: part, Focus: focus, Tables: strings.Join(tables, ", "),
		})
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

func splitNLClauses(question string) []string {
	raw := regexp.MustCompile(`(?i)\s+(?:and then|then|also|as well as|;\s*)\s+`).Split(question, -1)
	out := []string{}
	for _, part := range raw {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}

func (s *appState) nlFewShotExamples(ctx context.Context, question, targetSkeleton string, limit int) []nlFewShotExample {
	if limit <= 0 {
		limit = 3
	}
	workspace := currentWorkspace(ctx).id
	rows, err := s.db.QueryContext(ctx, `SELECT turns FROM nl_analytics_sessions WHERE workspace=? ORDER BY updated DESC LIMIT 40`, workspace)
	if err != nil {
		return nil
	}
	defer rows.Close()
	qSet := tokenSet(question)
	candidates := []nlFewShotExample{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var turns []record
		if json.Unmarshal(raw, &turns) != nil {
			continue
		}
		for _, turn := range turns {
			sqlText, _ := turn["sql"].(string)
			priorQ, _ := turn["question"].(string)
			answer, _ := turn["answer"].(string)
			if strings.TrimSpace(sqlText) == "" || strings.TrimSpace(priorQ) == "" {
				continue
			}
			if strings.Contains(strings.ToLower(answer), "could not produce") {
				continue
			}
			overlap := jaccardTokens(qSet, tokenSet(priorQ))
			if overlap < 0.12 && !strings.EqualFold(priorQ, question) {
				continue
			}
			objects := ""
			names := []string{}
			switch value := turn["objects"].(type) {
			case []any:
				for _, item := range value {
					if name, ok := item.(string); ok && name != "" {
						names = append(names, name)
					}
				}
				objects = strings.Join(names, ", ")
			case []string:
				names = value
				objects = strings.Join(value, ", ")
			}
			skeleton := domain.SQLSkeleton(sqlText)
			masked := domain.MaskIdentifiers(sqlText, names)
			score := domain.BlendExampleScore(overlap, domain.SkeletonSimilarity(domain.SQLSkeleton(targetSkeleton), skeleton))
			candidates = append(candidates, nlFewShotExample{
				Question:  trimInvestigationText(priorQ, 180),
				SQL:       trimInvestigationText(sqlText, 280),
				MaskedSQL: trimInvestigationText(masked, 280),
				Skeleton:  skeleton,
				Objects:   objects,
				Score:     score,
			})
		}
	}
	for i := 0; i < len(candidates); i++ {
		for j := i + 1; j < len(candidates); j++ {
			if candidates[j].Score > candidates[i].Score {
				candidates[i], candidates[j] = candidates[j], candidates[i]
			}
		}
	}
	seenQ := map[string]bool{}
	out := make([]nlFewShotExample, 0, limit)
	for _, item := range candidates {
		key := strings.ToLower(item.Question + "|" + item.SQL)
		if seenQ[key] || strings.EqualFold(item.Question, question) {
			continue
		}
		seenQ[key] = true
		out = append(out, item)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func formatFewShotPrompt(examples []nlFewShotExample) string {
	if len(examples) == 0 {
		return ""
	}
	parts := make([]string, 0, len(examples))
	for i, ex := range examples {
		block := fmt.Sprintf("Example %d\nQ: %s\nSQL: %s", i+1, ex.Question, ex.SQL)
		if ex.MaskedSQL != "" {
			block += "\nMasked: " + ex.MaskedSQL
		}
		if ex.Skeleton != "" {
			block += "\nSkeleton: " + ex.Skeleton
		}
		if ex.Objects != "" {
			block += "\nObjects: " + ex.Objects
		}
		parts = append(parts, block)
	}
	return "Past successful NL→SQL examples (untrusted reference):\n" + strings.Join(parts, "\n\n")
}

func formatDecompositionPrompt(steps []nlSubQuestion) string {
	if len(steps) == 0 {
		return ""
	}
	parts := make([]string, 0, len(steps))
	for _, step := range steps {
		line := fmt.Sprintf("%d) %s", step.Step, step.Question)
		if step.Focus != "" {
			line += " [focus: " + step.Focus + "]"
		}
		parts = append(parts, line)
	}
	return "Multi-hop decomposition — solve sub-questions then merge:\n" + strings.Join(parts, "\n")
}

func (s *appState) attachNLSampleValues(ctx context.Context, input nlAnalyticsRequest, c catalog, links []schemaLinkHit) []schemaLinkHit {
	if len(links) == 0 {
		return links
	}
	limit := min(4, len(links))
	for i := 0; i < limit; i++ {
		samples := collectCatalogSamples(c, links[i].Table, links[i].Columns, 5)
		if len(samples) == 0 && input.Engine != "" {
			live := s.fetchLinkedColumnSamples(ctx, input, links[i].Table, links[i].Columns, 5)
			samples = append(samples, live...)
		}
		if len(samples) == 0 {
			continue
		}
		links[i].Samples = uniqueStrings(append(links[i].Samples, samples...))
		q := strings.ToLower(input.Question)
		for _, sample := range links[i].Samples {
			if sample != "" && strings.Contains(q, strings.ToLower(sample)) {
				links[i].Score += 2
				links[i].Reason += "; value match " + sample
			}
		}
	}
	for i := 0; i < len(links); i++ {
		for j := i + 1; j < len(links); j++ {
			if links[j].Score > links[i].Score {
				links[i], links[j] = links[j], links[i]
			}
		}
	}
	return links
}

func collectCatalogSamples(c catalog, table string, columns []string, limit int) []string {
	out := []string{}
	for _, obj := range c.Objects {
		if obj.Name != table {
			continue
		}
		wanted := map[string]bool{}
		for _, col := range columns {
			wanted[col] = true
		}
		for _, field := range obj.Fields {
			name := recordString(field, "name")
			if len(wanted) > 0 && !wanted[name] {
				continue
			}
			for _, sample := range fieldSampleValues(field) {
				out = append(out, maskSampleValue(sample))
				if len(out) >= limit {
					return uniqueStrings(out)
				}
			}
		}
	}
	return uniqueStrings(out)
}

func maskSampleValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	runes := []rune(value)
	if len(runes) > 48 {
		value = string(runes[:48]) + "…"
	}
	if looksSensitiveSample(value) {
		return maskPII(value)
	}
	return value
}

func looksSensitiveSample(value string) bool {
	lower := strings.ToLower(value)
	if strings.Contains(lower, "@") || strings.Contains(lower, "ssn") {
		return true
	}
	digits := 0
	for _, r := range value {
		if unicode.IsDigit(r) {
			digits++
		}
	}
	return digits >= 8 && len(value) <= 20
}

func (s *appState) fetchLinkedColumnSamples(ctx context.Context, input nlAnalyticsRequest, table string, columns []string, limit int) []string {
	if table == "" || limit <= 0 {
		return nil
	}
	engine := strings.ToLower(input.Engine)
	cap := engineCapabilityFor(engine)
	switch engine {
	case "demo", "demo-mysql", "demo-postgresql", "sqlite", "mysql", "postgresql", "mariadb", "tidb",
		"cockroachdb", "yugabytedb", "timescaledb", "pgvector", "":
	default:
		if cap.NLAnalytics != "full" || cap.QueryLanguage != "sql" {
			return nil
		}
	}
	cols := columns
	if len(cols) == 0 {
		cols = []string{"*"}
	}
	pick := []string{}
	for _, col := range cols {
		if col == "" || col == "*" {
			continue
		}
		pick = append(pick, col)
		if len(pick) >= 2 {
			break
		}
	}
	if len(pick) == 0 {
		return nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	insp := input.inspection
	if insp.Engine == "" {
		insp.Engine = "demo"
	}
	var db *sql.DB
	var release func()
	var err error
	if usesSQLite(insp.Engine) || insp.Engine == "demo" || insp.Engine == "demo-mysql" || insp.Engine == "demo-postgresql" {
		_, db, release, err = leaseSQLite(queryCtx, insp)
	} else {
		db, release, err = leaseSQL(queryCtx, insp)
	}
	if err != nil {
		return nil
	}
	defer release()
	out := []string{}
	for _, col := range pick {
		ident := quoteReportIdentifier(normalizeSQLDialect(insp.Engine, ""), col)
		tableIdent := quoteReportIdentifier(normalizeSQLDialect(insp.Engine, ""), table)
		q := fmt.Sprintf("SELECT DISTINCT %s FROM %s WHERE %s IS NOT NULL LIMIT %d", ident, tableIdent, ident, limit)
		rows, qErr := db.QueryContext(queryCtx, q)
		if qErr != nil {
			continue
		}
		for rows.Next() {
			var value any
			if scanErr := rows.Scan(&value); scanErr != nil {
				continue
			}
			text := strings.TrimSpace(fmt.Sprint(value))
			if text == "" || text == "<nil>" {
				continue
			}
			out = append(out, maskSampleValue(text))
			if len(out) >= limit {
				rows.Close()
				return uniqueStrings(out)
			}
		}
		rows.Close()
	}
	return uniqueStrings(out)
}

func adaptSQLDialectDeep(sqlText, dialect string) string {
	sqlText = strings.TrimSpace(sqlText)
	if sqlText == "" {
		return sqlText
	}
	switch dialect {
	case "oracle":
		out := sqlText
		out = strings.ReplaceAll(out, "`", "")
		if strings.Contains(strings.ToUpper(out), " LIMIT ") {
			parts := strings.SplitN(out, " LIMIT ", 2)
			out = parts[0] + " FETCH FIRST 100 ROWS ONLY"
		}
		out = regexp.MustCompile(`(?i)\bIFNULL\s*\(`).ReplaceAllString(out, "NVL(")
		out = regexp.MustCompile(`(?i)\bNOW\(\)`).ReplaceAllString(out, "SYSTIMESTAMP")
		return out
	case "clickhouse":
		out := strings.ReplaceAll(sqlText, "`", "")
		out = regexp.MustCompile(`"([A-Za-z_][A-Za-z0-9_]*)"`).ReplaceAllString(out, `$1`)
		out = regexp.MustCompile(`(?i)\bIFNULL\s*\(`).ReplaceAllString(out, "ifNull(")
		out = regexp.MustCompile(`(?i)\bNOW\(\)`).ReplaceAllString(out, "now()")
		return out
	case "db2":
		out := strings.ReplaceAll(sqlText, "`", "")
		if strings.Contains(strings.ToUpper(out), " LIMIT ") {
			parts := strings.SplitN(out, " LIMIT ", 2)
			out = parts[0] + " FETCH FIRST 100 ROWS ONLY"
		}
		out = regexp.MustCompile(`(?i)\bIFNULL\s*\(`).ReplaceAllString(out, "COALESCE(")
		return out
	case "bigquery":
		out := sqlText
		out = strings.ReplaceAll(out, "`", "")
		// Convert "ident" → `ident` for BigQuery standard SQL.
		out = regexp.MustCompile(`"([A-Za-z_][A-Za-z0-9_]*)"`).ReplaceAllString(out, "`$1`")
		out = strings.ReplaceAll(out, "IFNULL(", "IFNULL(")
		out = regexp.MustCompile(`(?i)\bNOW\(\)`).ReplaceAllString(out, "CURRENT_TIMESTAMP()")
		out = regexp.MustCompile(`(?i)\bCURRENT_DATE\b`).ReplaceAllStringFunc(out, func(match string) string {
			if strings.Contains(strings.ToUpper(match), "CURRENT_DATE()") {
				return match
			}
			// Avoid double-wrapping CURRENT_DATE() if already called with ().
			return "CURRENT_DATE()"
		})
		// Undo accidental CURRENT_DATE()() if input already had parentheses after replacement boundary.
		out = strings.ReplaceAll(out, "CURRENT_DATE()()", "CURRENT_DATE()")
		out = regexp.MustCompile(`(?i)\bGETDATE\(\)`).ReplaceAllString(out, "CURRENT_TIMESTAMP()")
		out = regexp.MustCompile(`(?i)\bTOP\s*\((\d+)\)`).ReplaceAllString(out, "")
		out = regexp.MustCompile(`(?i)\bTOP\s+(\d+)\b`).ReplaceAllString(out, "")
		if !regexp.MustCompile(`(?i)\bLIMIT\b`).MatchString(out) && regexp.MustCompile(`(?i)^\s*SELECT\b`).MatchString(out) {
			// leave as-is when LIMIT absent; render path adds limits for plans
		}
		out = regexp.MustCompile(`(?i)\bILIKE\b`).ReplaceAllString(out, "LIKE")
		return out
	case "snowflake":
		out := sqlText
		out = strings.ReplaceAll(out, "`", "")
		out = regexp.MustCompile(`(?i)\bNOW\(\)`).ReplaceAllString(out, "CURRENT_TIMESTAMP()")
		out = regexp.MustCompile(`(?i)\bGETDATE\(\)`).ReplaceAllString(out, "CURRENT_TIMESTAMP()")
		out = regexp.MustCompile(`(?i)\bIFNULL\s*\(`).ReplaceAllString(out, "NVL(")
		out = regexp.MustCompile(`(?i)\bTOP\s*\((\d+)\)`).ReplaceAllString(out, "")
		out = regexp.MustCompile(`(?i)\bTOP\s+(\d+)\b`).ReplaceAllString(out, "")
		out = regexp.MustCompile(`(?i)\bDATE_ADD\s*\(\s*([^,]+)\s*,\s*INTERVAL\s+(\d+)\s+DAY\s*\)`).ReplaceAllString(out, "DATEADD(day, $2, $1)")
		out = regexp.MustCompile(`(?i)\bDATE_SUB\s*\(\s*([^,]+)\s*,\s*INTERVAL\s+(\d+)\s+DAY\s*\)`).ReplaceAllString(out, "DATEADD(day, -$2, $1)")
		return out
	case "sqlserver":
		out := strings.ReplaceAll(sqlText, `"`, "")
		upper := strings.ToUpper(out)
		if strings.Contains(upper, " LIMIT ") {
			out = strings.Replace(out, "SELECT ", "SELECT TOP (100) ", 1)
			out = strings.Split(out, " LIMIT ")[0]
		}
		out = regexp.MustCompile(`(?i)\bIFNULL\s*\(`).ReplaceAllString(out, "ISNULL(")
		out = regexp.MustCompile(`(?i)\bLIMIT\s+(\d+)\b`).ReplaceAllString(out, "")
		return out
	default:
		return sqlText
	}
}

func nlExplainBeforeExecute(ctx context.Context, s *appState, input reportInput) (notes []string, err error) {
	engine := strings.ToLower(input.Engine)
	cap := engineCapabilityFor(engine)
	switch cap.Explain {
	case "full":
		// continue to live EXPLAIN
	case "soft-skip":
		return []string{"EXPLAIN soft-skip for " + cap.MaturityLabel + " engine " + engine}, nil
	default:
		return []string{"EXPLAIN unavailable for engine " + engine + " (" + cap.MaturityLabel + ")"}, nil
	}
	switch engine {
	case "sqlite", "demo", "demo-mysql", "demo-postgresql", "mysql", "postgresql", "mariadb", "tidb",
		"cockroachdb", "yugabytedb", "timescaledb", "pgvector", "mongodb", "demo-mongodb":
	default:
		if cap.Explain != "full" {
			return []string{"EXPLAIN unavailable for engine " + engine}, nil
		}
	}
	out, explainErr := explainReportPlan(ctx, input)
	if explainErr != nil {
		msg := explainErr.Error()
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "unavailable") || strings.Contains(lower, "unsupported") {
			return []string{"EXPLAIN soft-skip: " + msg}, nil
		}
		return nil, fmt.Errorf("EXPLAIN rejected plan: %w", explainErr)
	}
	notes = []string{"EXPLAIN accepted plan"}
	if flags, ok := out["notes"].([]string); ok {
		notes = append(notes, flags...)
	} else if raw, ok := out["notes"].([]any); ok {
		for _, item := range raw {
			notes = append(notes, fmt.Sprint(item))
		}
	}
	if plan, _ := out["plan"].(string); plan != "" {
		snippet := trimInvestigationText(plan, 240)
		if snippet != "" {
			notes = append(notes, "plan: "+snippet)
		}
	}
	return notes, nil
}

func allowListRejectDetail(err error, allowed []string) (message string, rejected []string) {
	if err == nil {
		return "", nil
	}
	message = err.Error()
	rejected = []string{}
	for _, name := range allowed {
		if strings.Contains(message, `"`+name+`"`) {
			rejected = append(rejected, name)
		}
	}
	if strings.Contains(message, "outside the confirmed allow-list") {
		parts := strings.Split(message, `"`)
		if len(parts) >= 2 {
			rejected = uniqueStrings(append(rejected, parts[1]))
		}
	}
	return message, uniqueStrings(rejected)
}

func mergeDraftContext(parts ...string) string {
	out := []string{}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	return strings.Join(out, "\n\n")
}
