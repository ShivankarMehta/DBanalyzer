package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const maxReportRows = 500

type reportInput struct {
	inspection
	reportPlan
	Snapshot      string         `json:"snapshot_id,omitempty"`
	SharedFilters []reportFilter `json:"shared_filters,omitempty"`
	join          *reportJoin
	bucket        *reportBucket
	category      func(any)
	pageOffset    int
	pageOrder     []string
}

func (input reportInput) effectiveFilters() []reportFilter {
	return append(append([]reportFilter{}, input.Filters...), input.SharedFilters...)
}

type reportPlan struct {
	Table       string         `json:"table"`
	Group       string         `json:"group"`
	Measure     string         `json:"measure"`
	Operation   string         `json:"operation"`
	Chart       string         `json:"chart"`
	Order       string         `json:"order"`
	Columns     []string       `json:"columns"`
	Filters     []reportFilter `json:"filters,omitempty"`
	DateGroup   string         `json:"date_group,omitempty"`
	Unit        string         `json:"unit,omitempty"`
	Join        string         `json:"join,omitempty"`
	AllowFanout bool           `json:"allow_fanout,omitempty"`
}

type reportData struct {
	Title       string            `json:"title"`
	Chart       string            `json:"chart"`
	Headers     []string          `json:"headers"`
	Rows        [][]any           `json:"rows"`
	Limited     bool              `json:"limited"`
	SizeLimited bool              `json:"size_limited,omitempty"`
	ChartRows   int               `json:"chart_rows"`
	SQL         string            `json:"sql,omitempty"`
	Mongosh     string            `json:"mongosh,omitempty"`
	Parameters  []any             `json:"parameters,omitempty"`
	Operation   string            `json:"operation,omitempty"`
	DateGroup   string            `json:"date_group,omitempty"`
	Categories  []json.RawMessage `json:"categories,omitempty"`
	CacheHit    bool              `json:"cache_hit,omitempty"`
}

type reportCommand struct {
	SQL           string `json:"sql,omitempty"`
	Mongosh       string `json:"mongosh,omitempty"`
	Parameters    []any  `json:"parameters,omitempty"`
	ParameterJSON string `json:"parameter_json,omitempty"`
}

func previewReportCommand(input reportInput) (reportCommand, error) {
	input = scaleSource(input)
	if input.Join != "" && input.join == nil {
		return reportCommand{}, errors.New("choose a declared join from the current schema")
	}
	if _, err := describeReport(input.reportPlan); err != nil {
		return reportCommand{}, err
	}
	switch input.Engine {
	case "mongodb", "demo-mongodb":
		statement, err := buildMongoStatement(input)
		if err != nil {
			return reportCommand{}, err
		}
		command, err := statement.shell(input)
		return reportCommand{Mongosh: command}, err
	case "demo", "demo-mysql", "demo-postgresql", "sqlite", "mysql", "postgresql":
		statement := reportStatement(input)
		command := reportCommand{SQL: statement.Query, Parameters: statement.Args}
		if len(statement.Args) > 0 {
			parameters, err := json.Marshal(statement.Args)
			if err != nil {
				return reportCommand{}, err
			}
			command.ParameterJSON = string(parameters)
		}
		return command, nil
	default:
		return reportCommand{}, errors.New("this database connector does not support report commands")
	}
}

var chartLimits = map[string]int{
	"table": 0, "column": 30, "bar": 20, "line": 50, "area": 50, "pie": 12, "doughnut": 12,
	"dot": 30, "step": 50, "lollipop": 20,
}
var operations = map[string]string{"count": "COUNT", "sum": "SUM", "avg": "AVG", "min": "MIN", "max": "MAX"}

func validReportName(name string) bool {
	return name != "" && len(name) <= 512 && !strings.ContainsRune(name, 0)
}

func describeReport(input reportPlan) (reportData, error) {
	_, ok := chartLimits[input.Chart]
	if !ok || !validReportName(input.Table) {
		return reportData{}, errors.New("choose a table and a report format")
	}
	result := reportData{Title: input.Table, Chart: input.Chart, Rows: [][]any{}, Operation: input.Operation, DateGroup: input.DateGroup}
	if len([]rune(input.Unit)) > 30 {
		return result, errors.New("use a unit of up to 30 characters")
	}
	if len(input.Filters) > 8 {
		return result, errors.New("use up to eight report filters")
	}
	for _, filter := range input.Filters {
		if _, err := filter.value(); err != nil {
			return result, err
		}
	}
	switch input.DateGroup {
	case "", "day", "week", "month":
	default:
		return result, errors.New("choose a supported date grouping")
	}
	if input.Operation == "detail" {
		if input.DateGroup != "" {
			return result, errors.New("date grouping requires a summary report")
		}
		if input.Chart != "table" || len(input.Columns) == 0 || len(input.Columns) > 8 {
			return result, errors.New("choose one to eight columns for a detail report")
		}
		for _, name := range input.Columns {
			if !validReportName(name) {
				return result, errors.New("choose valid report columns")
			}
		}
		result.Headers = input.Columns
	} else {
		operation, ok := operations[input.Operation]
		if !ok || !validReportName(input.Group) || (input.Operation != "count" && !validReportName(input.Measure)) {
			return result, errors.New("choose a category and an aggregation measure")
		}
		label := "Count of rows"
		if input.Operation != "count" {
			label = fmt.Sprintf("%s of %s", operation, input.Measure)
		}
		if input.Unit != "" {
			label += " (" + input.Unit + ")"
		}
		result.Title = fmt.Sprintf("%s · %s by %s", input.Table, label, input.Group)
		result.Headers = []string{input.Group, label}
		if input.DateGroup != "" {
			result.Headers[0] += " (" + input.DateGroup + ")"
		}
	}
	return result, nil
}

func buildReport(ctx context.Context, input reportInput) (reportData, error) {
	result, err := describeReport(input.reportPlan)
	if err != nil {
		return result, err
	}
	const previewByteLimit = 4 << 20
	previewBytes := 0
	if input.Operation != "detail" && chartLimits[input.Chart] > 0 {
		input.category = func(value any) {
			if len(result.Categories) < chartLimits[input.Chart] {
				result.Categories = append(result.Categories, encodeReportCategory(input.Engine, value))
			}
		}
	}
	command, err := readReport(ctx, input, maxReportRows, func(row []any) error {
		if len(result.Rows) == maxReportRows {
			result.Limited = true
			return errPreviewComplete
		}
		encoded, err := json.Marshal(row)
		if err != nil {
			return err
		}
		previewBytes += len(encoded) + 1
		if previewBytes > previewByteLimit {
			result.Limited, result.SizeLimited = true, true
			return errPreviewComplete
		}
		result.Rows = append(result.Rows, row)
		return nil
	})
	result.SQL, result.Mongosh, result.Parameters = command.SQL, command.Mongosh, command.Parameters
	if err != nil {
		return result, err
	}
	result.ChartRows = min(len(result.Rows), chartLimits[input.Chart])
	result.Categories = result.Categories[:min(len(result.Categories), result.ChartRows)]
	if err := validateChart(result.Chart, result.Rows[:result.ChartRows]); err != nil {
		return result, err
	}
	return result, nil
}

var errPreviewComplete = errors.New("report preview limit reached")

func readReport(ctx context.Context, input reportInput, limit int, emit func([]any) error) (command reportCommand, err error) {
	input = scaleSource(input)
	if input.Join != "" && input.join == nil {
		return command, errors.New("inspect the database and choose a declared join")
	}
	start := time.Now()
	count := 0
	defer func() {
		failure := err
		if ctx.Err() != nil {
			failure = ctx.Err()
		}
		measureQuery(start, count, failure)
	}()
	visit := func(row []any) error { count++; return emit(row) }
	switch input.Engine {
	case "demo", "demo-mysql", "demo-postgresql", "sqlite", "mysql", "postgresql":
		statement := reportStatementForLimit(input, limit)
		command.SQL = statement.Query
		command.Parameters = statement.Args
		err = sqlReport(ctx, input, statement, visit)
	case "mongodb", "demo-mongodb":
		statement, statementErr := mongoStatementForLimit(input, limit)
		if statementErr != nil {
			return command, statementErr
		}
		command.Mongosh, err = statement.shell(input)
		if err != nil {
			return command, err
		}
		if input.Engine == "demo-mongodb" {
			err = sqlReport(ctx, input, reportStatementForLimit(input, limit), visit)
		} else {
			err = mongoReport(ctx, input, statement, visit)
		}
	default:
		return command, errors.New("this database connector does not support reports")
	}
	if errors.Is(err, errPreviewComplete) {
		return command, nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return command, errors.New("the report was canceled or took too long; choose a smaller source table or view")
		}
		var reportErr reportValidationError
		if errors.As(err, &reportErr) {
			return command, reportErr
		}
		return command, errors.New("could not run the read-only report; check permissions and the selected fields")
	}
	return command, nil
}

func validateChart(chart string, rows [][]any) error {
	if chart == "pie" || chart == "doughnut" {
		total := 0.0
		for _, row := range rows {
			value, ok := reportNumber(row[1])
			if !ok || value < 0 {
				return errors.New("pie and doughnut charts require non-negative numeric results")
			}
			total += value
		}
		if len(rows) > 0 && total == 0 {
			return errors.New("pie and doughnut charts require at least one positive value")
		}
	}
	return nil
}

type reportValidationError string

func (e reportValidationError) Error() string { return string(e) }

func quoteReportIdentifier(engine, name string) string {
	delimiter := `"`
	if engine == "mysql" {
		delimiter = "`"
	}
	return delimiter + strings.ReplaceAll(name, delimiter, delimiter+delimiter) + delimiter
}

type reportSQL struct {
	Query, Source, NumericMeasure string
	Args                          []any
}

func reportStatement(input reportInput) reportSQL {
	return reportStatementForLimit(input, maxReportRows)
}

func reportStatementForLimit(input reportInput, limit int) reportSQL {
	namespace := "main"
	switch input.Engine {
	case "mysql":
		namespace = input.Config.Database
	case "postgresql":
		namespace = input.Config.Namespace
		if namespace == "" {
			namespace = "public"
		}
	}
	quote := func(name string) string { return quoteReportIdentifier(input.Engine, name) }
	source := quote(namespace) + "." + quote(input.Table) + " AS source_table"
	if input.join != nil {
		on := []string{}
		for _, pair := range input.join.Pairs {
			on = append(on, "source_table."+quote(pair.From)+" = joined_table."+quote(pair.To))
		}
		source += "\nLEFT JOIN " + quote(namespace) + "." + quote(input.join.Table) + " AS joined_table ON " + strings.Join(on, " AND ")
	}
	statement := reportSQL{Source: source}
	column := func(name string) string {
		if input.join != nil && strings.HasPrefix(name, joinedFieldPrefix) {
			return "joined_table." + quote(strings.TrimPrefix(name, joinedFieldPrefix))
		}
		return "source_table." + quote(name)
	}
	where := ""
	for _, filter := range input.effectiveFilters() {
		value, _ := filter.value()
		statement.Args = append(statement.Args, value)
		param := "?"
		if input.Engine == "postgresql" {
			param = "$" + strconv.Itoa(len(statement.Args))
		}
		field := column(filter.Field)
		if filter.Type == "date" {
			field = sqlDateGroup(input.Engine, field, "day")
		}
		if where == "" {
			where = "\nWHERE "
		} else {
			where += " AND "
		}
		where += field + " " + filterOperators[filter.Operator] + " " + param
	}
	if input.bucket != nil {
		field := column(input.bucket.Group)
		if input.bucket.DateGroup != "" {
			field = sqlDateGroup(input.Engine, field, input.bucket.DateGroup)
		}
		condition := field + " IS NULL"
		if input.bucket.Value != nil {
			statement.Args = append(statement.Args, input.bucket.Value)
			param := "?"
			if input.Engine == "postgresql" {
				param = "$" + strconv.Itoa(len(statement.Args))
			}
			condition = field + " = " + param
		}
		if where == "" {
			where = "\nWHERE "
		} else {
			where += " AND "
		}
		where += condition
	}
	var query string
	if input.Operation == "detail" {
		columns := make([]string, len(input.Columns))
		for i, name := range input.Columns {
			columns[i] = column(name)
		}
		order := "1"
		if len(input.pageOrder) > 0 {
			ordered := make([]string, len(input.pageOrder))
			for i, field := range input.pageOrder {
				ordered[i] = column(field)
			}
			order = strings.Join(ordered, ", ")
		}
		query = "SELECT " + strings.Join(columns, ",\n       ") + "\nFROM " + source + where + "\nORDER BY " + order
	} else {
		group := column(input.Group)
		if input.DateGroup != "" {
			group = sqlDateGroup(input.Engine, group, input.DateGroup)
		}
		expression := "COUNT(*)"
		if input.Operation != "count" {
			measure := column(input.Measure)
			if usesSQLite(input.Engine) {
				measure = "CASE WHEN typeof(" + measure + ") IN ('integer','real') THEN " + measure + " END"
			} else {
				statement.NumericMeasure = measure
			}
			expression = operations[input.Operation] + "(" + measure + ")"
		}
		order := "1"
		if input.Order == "value" {
			order = "CASE WHEN report_value IS NULL THEN 1 ELSE 0 END, report_value DESC, report_category"
		}
		query = "SELECT " + group + " AS report_category,\n       " + expression + " AS report_value\nFROM " + source + where +
			"\nGROUP BY " + group
		if input.Order == "value" {
			query = "SELECT report_category, report_value\nFROM (\n  " + strings.ReplaceAll(query, "\n", "\n  ") + "\n) AS report_groups"
		}
		query += "\nORDER BY " + order
	}
	statement.Query = query + "\nLIMIT " + strconv.Itoa(limit+1)
	if input.pageOffset > 0 {
		statement.Query += "\nOFFSET " + strconv.Itoa(input.pageOffset)
	}
	return statement
}

func usesSQLite(engine string) bool {
	_, demo := demos[engine]
	return engine == "sqlite" || demo
}

func sqlReport(ctx context.Context, input reportInput, statement reportSQL, emit func([]any) error) error {
	var db *sql.DB
	var err error
	var release func()
	if usesSQLite(input.Engine) {
		_, db, release, err = leaseSQLite(ctx, input.inspection)
	} else {
		db, release, err = leaseSQL(ctx, input.inspection)
	}
	if err != nil {
		return err
	}
	defer release()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if statement.NumericMeasure != "" {
		if err := ensureNumeric(ctx, tx, statement.Source, statement.NumericMeasure); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, statement.Query, statement.Args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return err
		}
		if input.category != nil {
			input.category(values[0])
		}
		for i, value := range values {
			if input.Operation != "detail" && i == 1 && value != nil {
				number, ok := reportNumber(value)
				if !ok {
					return reportValidationError("the selected measure did not produce numeric results")
				}
				values[i] = number
			} else {
				values[i] = reportCell(value)
			}
		}
		if err := emit(values); err != nil {
			return err
		}
	}
	return rows.Err()
}

func ensureNumeric(ctx context.Context, tx *sql.Tx, source, measure string) error {
	rows, err := tx.QueryContext(ctx, "SELECT "+measure+" FROM "+source+" WHERE 1=0")
	if err != nil {
		return err
	}
	defer rows.Close()
	columns, err := rows.ColumnTypes()
	if err != nil {
		return err
	}
	switch strings.TrimPrefix(strings.ToUpper(columns[0].DatabaseTypeName()), "UNSIGNED ") {
	case "TINYINT", "SMALLINT", "INT", "INTEGER", "MEDIUMINT", "BIGINT", "INT2", "INT4", "INT8",
		"DECIMAL", "NUMERIC", "NEWDECIMAL", "FLOAT", "FLOAT4", "FLOAT8", "DOUBLE", "REAL", "DOUBLE PRECISION", "YEAR":
		return nil
	}
	return reportValidationError("choose a numeric measure for this aggregation")
}

func reportNumber(value any) (float64, bool) {
	n, err := strconv.ParseFloat(fmt.Sprint(reportCell(value)), 64)
	return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

func reportCell(value any) any {
	switch raw := value.(type) {
	case []byte:
		return string(raw)
	case time.Time:
		return raw.Format(time.RFC3339Nano)
	case float64:
		if math.IsNaN(raw) || math.IsInf(raw, 0) {
			return fmt.Sprint(raw)
		}
		return raw
	case int64:
		if raw > 999999999999999 || raw < -999999999999999 {
			return strconv.FormatInt(raw, 10)
		}
		return raw
	case uint64:
		if raw > 999999999999999 {
			return strconv.FormatUint(raw, 10)
		}
		return raw
	case nil, string, bool, int32:
		return raw
	default:
		return fmt.Sprint(raw)
	}
}
