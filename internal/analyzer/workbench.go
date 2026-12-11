package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

var queryStart = regexp.MustCompile("(?i)^(select|with)\\b")
var queryUnsupported = regexp.MustCompile("(?i)\\binto\\b|/\\*")

func workbenchStatement(query string) (string, error) {
	query = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(query), ";"))
	if len(query) > 16<<10 || !queryStart.MatchString(query) || strings.ContainsAny(query, ";\x00") || queryUnsupported.MatchString(query) {
		return "", errors.New("enter one SELECT or WITH query, up to 16 KiB, without embedded semicolons, INTO, or block comments")
	}
	return query, nil
}

func workbenchSQL(ctx context.Context, target inspection, action, query string, result *runnerResult, parameters ...any) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var db *sql.DB
	var err error
	prefix := "EXPLAIN QUERY PLAN "
	switch target.Engine {
	case "sqlite", "demo", "demo-mysql", "demo-postgresql":
		_, db, err = openSQLite(ctx, target)
	case "mysql", "postgresql":
		db, err = openRelational(target)
		prefix = "EXPLAIN (FORMAT JSON) "
		if target.Engine == "mysql" {
			prefix = "EXPLAIN FORMAT=JSON "
		}
	default:
		result.Status = "SQL is unavailable for this connector"
		return
	}
	if err != nil {
		result.Status = "Could not open database"
		return
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		result.Status = "Could not start a read-only transaction"
		return
	}
	defer tx.Rollback()
	if target.Engine == "postgresql" {
		namespace := target.Config.Namespace
		if namespace == "" {
			namespace = "public"
		}
		if _, err := tx.ExecContext(ctx, "SELECT pg_catalog.set_config('search_path', $1, true)",
			"pg_catalog,"+quoteReportIdentifier("postgresql", namespace)); err != nil {
			result.Status = "Could not select the PostgreSQL schema"
			return
		}
	}
	if action == "explain" {
		query = prefix + query
	}
	start := time.Now()
	rows, err := tx.QueryContext(ctx, query, parameters...)
	if err != nil {
		result.Status = "Query rejected: " + workbenchError(err)
		return
	}
	defer rows.Close()
	headers, err := rows.Columns()
	if err != nil || len(headers) > 64 {
		result.Status = "Select up to 64 result columns"
		return
	}
	values, pointers := make([]any, len(headers)), make([]any, len(headers))
	for i := range pointers {
		pointers[i] = &values[i]
	}
	var data [][]any
	size := 0
	truncated := false
	for rows.Next() {
		if len(data) == 100 {
			truncated = true
			break
		}
		if err := rows.Scan(pointers...); err != nil {
			result.Status = "Could not read query results"
			return
		}
		row := append([]any(nil), values...)
		for i, value := range row {
			if raw, ok := value.([]byte); ok {
				row[i] = string(raw)
			}
		}
		encoded, err := json.Marshal(row)
		if err != nil {
			result.Status = "Could not encode query results"
			return
		}
		size += len(encoded)
		if size > 128<<10 {
			truncated = true
			break
		}
		data = append(data, row)
	}
	if err := rows.Err(); err != nil {
		result.Status = "Query interrupted: " + workbenchError(err)
		return
	}
	result.Headers, result.Rows = headers, data
	result.Status = fmt.Sprintf("%d rows · %d ms", len(data), time.Since(start).Milliseconds())
	if truncated {
		result.Status += " · result capped"
	}
}

func workbenchError(err error) string {
	message := []rune(err.Error())
	return string(message[:min(len(message), 300)])
}

func workbenchHealth(ctx context.Context, target inspection, result *runnerResult) {
	sample, err := checkHealth(ctx, target)
	if err != nil {
		result.Status = "Health check unavailable"
		return
	}
	result.Status = sample.Status
	result.Headers = []string{"Metric", "Value"}
	result.Rows = [][]any{{"Latency (ms)", sample.LatencyMS}}
	names := make([]string, 0, len(sample.Stats))
	for name := range sample.Stats {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		result.Rows = append(result.Rows, []any{name, sample.Stats[name]})
	}
}

func workbenchStructure(c catalog, name string, result *runnerResult) {
	for _, obj := range c.Objects {
		if obj.Name != name {
			continue
		}
		result.Headers = []string{"Kind", "Name", "Definition"}
		for _, group := range []struct {
			label   string
			entries []record
		}{
			{"Column", obj.Fields}, {"Index", obj.Indexes}, {"Relationship", obj.References}, {"Constraint", obj.Constraints},
		} {
			for _, item := range group.entries {
				if len(result.Rows) == 100 {
					result.Status = "Structure shown · result capped"
					return
				}
				detail, _ := json.Marshal(item)
				label := recordString(item, "name")
				if label == "" {
					label = recordString(item, "column_name")
				}
				result.Rows = append(result.Rows, []any{group.label, label, string(detail[:min(len(detail), 1000)])})
			}
		}
		result.Status = "Structure shown"
		return
	}
	result.Status = "Table or collection unavailable"
}
