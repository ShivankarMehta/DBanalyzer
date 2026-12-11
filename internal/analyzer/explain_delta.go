package analyzer

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

func measureRewritePlans(ctx context.Context, input inspection, suggestions []rewriteSuggestion) []rewriteSuggestion {
	if input.Engine == "" {
		return suggestions
	}
	for i, item := range suggestions {
		if item.Technique != "optimizer-hint" {
			continue
		}
		before, after, note := measureHintPlan(ctx, input, item.Original, hintStatement(item.Rewritten))
		suggestions[i].ExplainBefore = before
		suggestions[i].ExplainAfter = after
		suggestions[i].ExplainNote = note
	}
	return suggestions
}

func hintStatement(rewritten string) string {
	lines := []string{}
	for _, line := range strings.Split(rewritten, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func measureHintPlan(ctx context.Context, input inspection, query, hint string) (before, after, note string) {
	statement, ok := soleSelect(query)
	if !ok {
		return "", "", "Explain needs one SELECT or WITH statement. The hint was not applied."
	}
	prefix := "EXPLAIN "
	engine := input.Engine
	if engine == "demo" || engine == "demo-mysql" || engine == "demo-postgresql" || engine == "sqlite" {
		prefix = "EXPLAIN QUERY PLAN "
		engine = "sqlite"
	}
	current, err := runExplain(ctx, input, prefix+statement)
	if err != nil {
		return "", "", "The current plan was not read. " + clipText(err.Error(), 200)
	}
	if engine != "postgresql" && engine != "mysql" {
		return current, current, "Both plans are the current statement. The session hint was not applied."
	}
	if !sessionHint(hint) {
		return current, current, "The hint text is not a session setting this connection can measure. It was not applied."
	}
	hinted, err := runHintedExplain(ctx, input, prefix+statement, hint)
	if err != nil {
		return current, "", "The current plan was read. The hinted plan was not. " + clipText(err.Error(), 200)
	}
	return current, hinted, "The hinted plan used a temporary session setting and was rolled back or closed. It was not left in effect."
}

func soleSelect(query string) (string, bool) {
	statement := strings.TrimSpace(query)
	if statement == "" || strings.Contains(statement, ";") {
		return "", false
	}
	upper := strings.ToUpper(statement)
	if strings.HasPrefix(upper, "SELECT ") || strings.HasPrefix(upper, "WITH ") {
		return statement, true
	}
	return "", false
}

func sessionHint(hint string) bool {
	hint = strings.TrimSpace(hint)
	if hint == "" {
		return false
	}
	for _, line := range strings.Split(hint, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, ";"))
		upper := strings.ToUpper(line)
		if !strings.HasPrefix(upper, "SET ") {
			return false
		}
	}
	return true
}

func runExplain(ctx context.Context, input inspection, query string) (string, error) {
	db, release, err := explainDB(ctx, input)
	if err != nil {
		return "", err
	}
	defer release()
	headers, rows, err := queryTable(ctx, db, query)
	if err != nil {
		return "", err
	}
	return formatPlan(headers, rows), nil
}

func runHintedExplain(ctx context.Context, input inspection, query, hint string) (string, error) {
	db, err := openRelational(input)
	if err != nil {
		return "", err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	for _, line := range strings.Split(hint, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, ";"))
		if line == "" {
			continue
		}
		if input.Engine == "postgresql" {
			line = strings.Replace(line, "SET ", "SET LOCAL ", 1)
		}
		if _, err := tx.ExecContext(ctx, line); err != nil {
			return "", err
		}
	}
	headers, rows, err := queryTx(ctx, tx, query)
	if err != nil {
		return "", err
	}
	return formatPlan(headers, rows), nil
}

func explainDB(ctx context.Context, input inspection) (*sql.DB, func(), error) {
	switch input.Engine {
	case "mysql", "postgresql":
		db, release, err := leaseSQL(ctx, input)
		return db, release, err
	default:
		_, db, release, err := leaseSQLite(ctx, input)
		return db, release, err
	}
}

func queryTx(ctx context.Context, tx *sql.Tx, query string) ([]string, [][]any, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, nil, err
	}
	return scanRows(rows)
}

func formatPlan(headers []string, rows [][]any) string {
	lines := []string{strings.Join(headers, " | ")}
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, cell := range row {
			cells[i] = clipText(strings.TrimSpace(toString(cell)), 180)
		}
		lines = append(lines, strings.Join(cells, " | "))
	}
	return strings.Join(lines, "\n")
}

func toString(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case string:
		return value
	case []byte:
		return string(value)
	default:
		return fmt.Sprint(value)
	}
}
