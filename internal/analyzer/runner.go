package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type runnerTarget struct {
	inspection
	Label string
}

type runnerRequest struct {
	Targets                                        []runnerTarget
	Action, Table, Key, Column, KeyValue, NewValue string
	Confirm, Review                                string
	SQL                                            string
	Parameters                                     []any
	ParameterJSON                                  string `json:"parameter_json"`
}

type runnerResult struct {
	Label   string   `json:"label"`
	Status  string   `json:"status"`
	Objects int      `json:"objects"`
	Tables  []string `json:"tables,omitempty"`
	Current any      `json:"current"`
	Headers []string `json:"headers,omitempty"`
	Rows    [][]any  `json:"rows,omitempty"`
}

type runnerResponse struct {
	Outcomes    []runnerResult `json:"outcomes"`
	ReviewToken string         `json:"review_token,omitempty"`
}

func normalizeRunnerTarget(target *runnerTarget) {
	if target.ConnectorID != "" {
		return
	}
	for _, engine := range connectors {
		if engine.ID == target.Engine && engine.Driver != "" {
			target.ConnectorID = engine.ID
			target.Engine = engine.Driver
			return
		}
	}
}

func knownConnector(id string) bool {
	if id == "" {
		return false
	}
	if _, ok := scaleFixtures[id]; ok {
		return true
	}
	for _, engine := range connectors {
		if engine.ID == id {
			return true
		}
	}
	return false
}

func acceptRunnerTarget(target *runnerTarget, action string) error {
	normalizeRunnerTarget(target)
	switch target.Engine {
	case "redis", "valkey":
		if action != "health" && action != "structure" {
			return errors.New("use Redis and Valkey for health and structure; browse keys in Explore tables")
		}
	case "sqlite", "mysql", "postgresql", "mongodb", "demo", "demo-mysql", "demo-postgresql", "demo-mongodb":
	default:
		if action != "health" && action != "structure" && action != "compare" {
			return errors.New("this database supports catalog inspection from Connections; run SQL on SQLite, MySQL, PostgreSQL, and their presets")
		}
		if !knownConnector(target.Engine) && !knownConnector(target.ConnectorID) {
			return errors.New("choose a supported runner connector")
		}
	}
	return nil
}

func catalogHealth(ctx context.Context, target inspection, result *runnerResult) {
	c, err := inspect(ctx, target)
	if err != nil {
		result.Status = "Health check unavailable"
		return
	}
	result.Status = "Catalog reachable"
	result.Objects = len(c.Objects)
	result.Headers = []string{"Metric", "Value"}
	result.Rows = [][]any{{"Visible objects", len(c.Objects)}}
}

func runnerObjectNames(c catalog) []string {
	var names []string
	var other []string
	for _, obj := range c.Objects {
		if obj.Kind == "table" || obj.Kind == "view" || obj.Kind == "collection" {
			names = append(names, obj.Name)
			continue
		}
		if obj.Name != "" {
			other = append(other, obj.Name)
		}
	}
	if len(names) == 0 {
		return other
	}
	return names
}

func runnerCatalogShape(c catalog) string {
	objects := c.Objects
	for i := range objects {
		objects[i].Description = ""
		objects[i].SampleCount = nil
		if c.Engine == "mysql" {
			for _, reference := range objects[i].References {
				if recordString(reference, "target_schema") == c.Database {
					reference["target_schema"] = nil
				}
			}
		}
	}
	sort.Slice(objects, func(i, j int) bool {
		return objects[i].Namespace+"\x00"+objects[i].Name < objects[j].Namespace+"\x00"+objects[j].Name
	})
	data, _ := json.Marshal(objects)
	return string(data)
}

func runnerSQLiteDefinitions(ctx context.Context, request inspection) (string, error) {
	_, db, release, err := leaseSQLite(ctx, request)
	if err != nil {
		return "", err
	}
	defer release()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	definitions, err := rows(ctx, tx, "SELECT type, name, sql FROM main.sqlite_schema WHERE name NOT GLOB 'sqlite_*' ORDER BY type, name")
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(definitions)
	return string(encoded), err
}

func executeRunner(ctx context.Context, input runnerRequest) (*runnerResponse, error) {
	minimum := 2
	query := ""
	switch input.Action {
	case "compare", "browse", "preview":
	case "query", "explain":
		minimum = 1
		if input.ParameterJSON != "" {
			if len(input.Parameters) != 0 || !json.Valid([]byte(input.ParameterJSON)) {
				return nil, errors.New("invalid SQL parameters")
			}
			decoder := json.NewDecoder(strings.NewReader(input.ParameterJSON))
			decoder.UseNumber()
			if err := decoder.Decode(&input.Parameters); err != nil {
				return nil, errors.New("invalid SQL parameters")
			}
		}
		if len(input.Parameters) > 32 {
			return nil, errors.New("use up to 32 SQL parameters")
		}
		for i, parameter := range input.Parameters {
			switch value := parameter.(type) {
			case nil, string, int64, float64, bool:
			case json.Number:
				if integer, err := value.Int64(); err == nil {
					input.Parameters[i] = integer
				} else if decimal, err := value.Float64(); err == nil {
					input.Parameters[i] = decimal
				} else {
					return nil, errors.New("SQL parameter number is out of range")
				}
			default:
				return nil, errors.New("use scalar SQL parameters")
			}
		}
		var err error
		query, err = workbenchStatement(input.SQL)
		if err != nil {
			return nil, err
		}
	case "health", "structure":
		minimum = 1
	case "apply":
		if input.Confirm != "APPLY" || input.Review == "" {
			return nil, errors.New("preview the update and type APPLY to confirm")
		}
	default:
		return nil, errors.New("choose a runner operation")
	}
	if len(input.Targets) < minimum || len(input.Targets) > 8 {
		return nil, fmt.Errorf("choose %d to 8 databases", minimum)
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	results := make([]runnerResult, len(input.Targets))
	catalogs := make([]catalog, len(results))
	shapes := make([]string, len(results))
	keys := map[string]bool{}
	labels := map[string]bool{}
	var files []os.FileInfo
	for i, target := range input.Targets {
		label := strings.TrimSpace(target.Label)
		if label == "" || len(label) > 100 || labels[label] {
			return nil, errors.New("give each database a unique label of up to 100 characters")
		}
		labels[label] = true
		if target.ConnectorID != "" && (input.Action == "preview" || input.Action == "apply") {
			return nil, errors.New("reviewed writes are unavailable through SQL compatibility presets")
		}
		if err := acceptRunnerTarget(&target, input.Action); err != nil {
			return nil, err
		}
		input.Targets[i] = target
		identity := target.inspection
		if target.Engine == "mysql" || target.Engine == "postgresql" {
			identity.Config.User = ""
		}
		id := sourceIdentity(identity)
		if keys[id] {
			return nil, errors.New("the group contains the same database twice")
		}
		keys[id] = true
		if target.Engine == "sqlite" {
			file, err := os.Stat(target.Config.Path)
			if err != nil || !file.Mode().IsRegular() {
				return nil, errors.New("choose an existing SQLite file for " + label)
			}
			for _, previous := range files {
				if os.SameFile(previous, file) {
					return nil, errors.New("the group contains the same SQLite file twice")
				}
			}
			files = append(files, file)
		}
		result := &results[i]
		result.Label = label
		switch input.Action {
		case "query", "explain":
			workbenchSQL(ctx, target.inspection, input.Action, query, result, input.Parameters...)
			continue
		case "health":
			workbenchHealth(ctx, target.inspection, result)
			if result.Status == "Health check unavailable" {
				catalogHealth(ctx, target.inspection, result)
			}
			continue
		}
		c, err := inspect(ctx, target.inspection)
		if err != nil {
			results[i] = runnerResult{Label: label, Status: "Inspection failed"}
			continue
		}
		if input.Action == "structure" {
			workbenchStructure(c, input.Table, result)
			result.Objects = len(c.Objects)
			continue
		}
		shapes[i] = runnerCatalogShape(c)
		if target.Engine == "sqlite" {
			definitions, err := runnerSQLiteDefinitions(ctx, target.inspection)
			if err != nil {
				results[i] = runnerResult{Label: label, Status: "Could not inspect SQLite definitions"}
				continue
			}
			shapes[i] = contentID(shapes[i], definitions)
		}
		catalogs[i] = c
		results[i] = runnerResult{Label: label, Status: "Schema matches", Objects: len(c.Objects)}
		results[i].Tables = runnerObjectNames(c)
	}
	switch input.Action {
	case "query", "explain", "health", "structure":
		return &runnerResponse{Outcomes: results}, nil
	}
	match := catalogs[0].Engine != "" && len(catalogs[0].Objects) > 0
	baseline := shapes[0]
	for i, c := range catalogs {
		if c.Engine == "" {
			match = false
			continue
		}
		if input.Targets[i].Engine != input.Targets[0].Engine || len(c.Objects) == 0 || shapes[i] != baseline {
			results[i].Status = "Schema differs"
			match = false
		}
	}
	if !match {
		for i := range results {
			if results[i].Status == "Schema matches" {
				results[i].Status = "Inspected; group does not match"
			}
		}
	}
	if input.Action == "compare" || !match {
		return &runnerResponse{Outcomes: results}, nil
	}
	if input.Action == "browse" {
		return browseRunner(ctx, input, catalogs[0], results)
	}
	engine := input.Targets[0].Engine
	if engine != "sqlite" && engine != "mysql" && engine != "postgresql" {
		return nil, errors.New("updates require live SQLite, MySQL, or PostgreSQL databases")
	}
	if !runnerUpdateFields(catalogs[0], input) {
		return nil, errors.New("choose a table, its single-column primary key, and a different existing column")
	}
	for i := range results {
		results[i].Status = "Pending row check"
	}
	txs := make([]*sql.Tx, len(results))
	updates := make([]func() error, len(results))
	for i, target := range input.Targets {
		db, err := openRunnerDB(target.inspection)
		if err != nil {
			results[i].Status = "Could not open a write connection"
			return blockedRunner(results, i), nil
		}
		defer db.Close()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			results[i].Status = "Could not start transaction"
			return blockedRunner(results, i), nil
		}
		defer tx.Rollback()
		txs[i] = tx
		current, update, err := runnerRecord(ctx, tx, target.inspection, input)
		if err != nil {
			results[i].Status = "Update blocked: row unavailable or statement rejected"
			return blockedRunner(results, i), nil
		}
		results[i].Current = current
		updates[i] = update
		if input.Action == "preview" {
			results[i].Status = "Ready to update"
		} else {
			results[i].Status = "Prepared"
		}
	}
	review := runnerReviewToken(input, baseline, results)
	if input.Action == "preview" {
		return &runnerResponse{Outcomes: results, ReviewToken: review}, nil
	}
	if review != input.Review {
		for i := range results {
			results[i].Status = "Preview is stale; transaction rolled back"
		}
		return &runnerResponse{Outcomes: results}, nil
	}
	for i, update := range updates {
		if err := update(); err != nil {
			for j := range results {
				results[j].Status = "Group update blocked; transaction rolled back"
			}
			results[i].Status = "Update rejected; transaction rolled back"
			return &runnerResponse{Outcomes: results}, nil
		}
	}
	for i, tx := range txs {
		if err := tx.Commit(); err != nil {
			results[i].Status = "Commit failed or unconfirmed; verify before retrying"
			for j := i + 1; j < len(results); j++ {
				results[j].Status = "Rolled back"
			}
			return &runnerResponse{Outcomes: results}, nil
		}
		results[i].Status = "Committed"
	}
	return &runnerResponse{Outcomes: results}, nil
}

func browseRunner(ctx context.Context, input runnerRequest, catalog catalog, results []runnerResult) (*runnerResponse, error) {
	var headers []string
	for _, obj := range catalog.Objects {
		if obj.Name != input.Table {
			continue
		}
		for _, field := range obj.Fields {
			if qualitySampleField(catalog.Engine, field) && len(headers) < 12 {
				headers = append(headers, recordString(field, "name"))
			}
		}
		break
	}
	if len(headers) == 0 {
		return nil, errors.New("choose a table or collection with readable fields")
	}
	for i, target := range input.Targets {
		result := &results[i]
		query := reportInput{inspection: target.inspection, reportPlan: reportPlan{
			Table: input.Table, Operation: "detail", Columns: headers,
		}}
		size := 0
		_, err := readReport(ctx, query, 5, func(row []any) error {
			if len(result.Rows) == 5 {
				return errPreviewComplete
			}
			encoded, err := json.Marshal(row)
			if err != nil {
				return err
			}
			size += len(encoded)
			if size > 64<<10 {
				return errPreviewComplete
			}
			result.Rows = append(result.Rows, row)
			return nil
		})
		if err != nil {
			result.Rows = nil
			result.Status = "Could not read sample"
			continue
		}
		result.Headers = headers
		result.Status = fmt.Sprintf("%d sample rows", len(result.Rows))
	}
	return &runnerResponse{Outcomes: results}, nil
}

func blockedRunner(results []runnerResult, failed int) *runnerResponse {
	for i := range results[:failed] {
		results[i].Status = "Group update blocked; transaction rolled back"
	}
	for i := failed + 1; i < len(results); i++ {
		results[i].Status = "Skipped"
	}
	return &runnerResponse{Outcomes: results}
}

func runnerReviewToken(input runnerRequest, schema string, results []runnerResult) string {
	parts := []string{input.Table, input.Key, input.KeyValue, input.Column, input.NewValue, schema}
	for i, target := range input.Targets {
		key := sourceKey(target.inspection)
		current, _ := json.Marshal(results[i].Current)
		parts = append(parts, fmt.Sprintf("%x", key), target.Label, string(current))
	}
	return contentID(parts...)
}

func runnerUpdateFields(c catalog, input runnerRequest) bool {
	for _, obj := range c.Objects {
		if obj.Name != input.Table || obj.Kind != "table" || obj.Partial {
			continue
		}
		var keys []string
		column := false
		for _, field := range obj.Fields {
			name := recordString(field, "name")
			if recordString(field, "column_key") == "PRI" || (field["primary_key_position"] != nil && fmt.Sprint(field["primary_key_position"]) != "0") {
				keys = append(keys, name)
			}
			column = column || name == input.Column
		}
		return len(keys) == 1 && keys[0] == input.Key && column && input.Column != input.Key
	}
	return false
}

func openRunnerDB(request inspection) (*sql.DB, error) {
	if request.Engine != "sqlite" {
		return openRelationalWithMode(request, true)
	}
	absolute, err := filepath.Abs(request.Config.Path)
	if err != nil {
		return nil, err
	}
	path := filepath.ToSlash(absolute)
	if filepath.VolumeName(absolute) != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_pragma=foreign_keys(ON)&_pragma=trusted_schema(OFF)&_pragma=busy_timeout(3000)"}).String()
	return sql.Open("sqlite", dsn)
}

func runnerRecord(ctx context.Context, tx *sql.Tx, target inspection, input runnerRequest) (any, func() error, error) {
	quote := func(name string) string { return quoteReportIdentifier(target.Engine, name) }
	table := quote(input.Table)
	keyParam, valueParam, lock := "?", "?", ""
	switch target.Engine {
	case "postgresql":
		namespace := target.Config.Namespace
		if namespace == "" {
			namespace = "public"
		}
		table = quote(namespace) + "." + table
		keyParam, valueParam, lock = "$1", "$2", " FOR UPDATE"
	case "mysql":
		var storage string
		err := tx.QueryRowContext(ctx, "SELECT ENGINE FROM information_schema.TABLES WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME=?", input.Table).Scan(&storage)
		if err != nil || storage != "InnoDB" {
			return nil, nil, errors.New("MySQL updates require InnoDB")
		}
		lock = " FOR UPDATE"
	}
	var current any
	key := quote(input.Key)
	where := key + "=" + keyParam
	keyArgs := []any{input.KeyValue}
	if target.Engine == "mysql" {
		where += " AND CAST(" + key + " AS BINARY)=CAST(? AS BINARY)"
		keyArgs = append(keyArgs, input.KeyValue)
	}
	query := "SELECT " + quote(input.Column) + " FROM " + table + " WHERE " + where + lock
	if err := tx.QueryRowContext(ctx, query, keyArgs...).Scan(&current); err != nil {
		return nil, nil, err
	}
	update := func() error {
		statement := "UPDATE " + table + " SET " + quote(input.Column) + "=" + valueParam + " WHERE " + where
		args := append([]any{input.NewValue}, keyArgs...)
		if target.Engine == "postgresql" {
			args = []any{input.KeyValue, input.NewValue}
		}
		result, err := tx.ExecContext(ctx, statement, args...)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count != 1 && !(count == 0 && target.Engine == "mysql") {
			return errors.New("update did not affect exactly one row")
		}
		if target.Engine == "mysql" {
			var warnings int
			if err := tx.QueryRowContext(ctx, "SHOW COUNT(*) WARNINGS").Scan(&warnings); err != nil || warnings != 0 {
				return errors.New("MySQL rejected the value or reported a warning")
			}
		}
		return nil
	}
	if bytes, ok := current.([]byte); ok {
		current = string(bytes)
	}
	return current, update, nil
}
