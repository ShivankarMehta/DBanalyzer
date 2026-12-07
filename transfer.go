package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

const transferBatchSize = 100

var transferPreviewSecret = rand.Text()

type transferMapping struct {
	Source      string
	Destination string
	Timestamp   string
}

type transferRequest struct {
	Source      connection
	Destination connection
	Since       string
	Tables      []transferMapping
	Preview     string
}

type transferColumn struct {
	Name, Type, DataType, Collation, Extra string
	Nullable                               bool
}

type transferSchema struct {
	Engine  string
	Columns []transferColumn
	Key     []string
}

type transferPlan struct {
	Mapping             transferMapping
	Source, Destination transferSchema
}

type transferSample struct {
	Source      string      `json:"source"`
	Destination string      `json:"destination"`
	Columns     []string    `json:"columns"`
	Key         []string    `json:"key"`
	Rows        [][]*string `json:"rows"`
	Error       string      `json:"error,omitempty"`
}

type transferTableStatus struct {
	Source            string `json:"source"`
	Destination       string `json:"destination"`
	Status            string `json:"status"`
	Copied            int64  `json:"copied"`
	Skipped           int64  `json:"skipped"`
	Error             string `json:"error,omitempty"`
	Timestamp         string `json:"timestamp,omitempty"`
	SourceRows        *int64 `json:"source_rows,omitempty"`
	TargetRows        *int64 `json:"destination_rows,omitempty"`
	Mismatches        *int64 `json:"mismatches,omitempty"`
	VerificationError string `json:"verification_error,omitempty"`
}

type transferRetryEndpoint struct {
	Host     string `json:"host"`
	Port     string `json:"port"`
	Database string `json:"database"`
	User     string `json:"user"`
	TLS      bool   `json:"tls"`
}

func retryEndpoint(c connection) *transferRetryEndpoint {
	return &transferRetryEndpoint{Host: c.Host, Port: c.Port, Database: c.Database, User: c.User, TLS: c.tls()}
}

type transferRun struct {
	ID               string                 `json:"id"`
	Source           string                 `json:"source"`
	Destination      string                 `json:"destination"`
	Since            string                 `json:"since,omitempty"`
	Started          time.Time              `json:"started"`
	Status           string                 `json:"status"`
	Error            string                 `json:"error,omitempty"`
	Tables           []transferTableStatus  `json:"tables"`
	RetrySource      *transferRetryEndpoint `json:"retry_source,omitempty"`
	RetryDestination *transferRetryEndpoint `json:"retry_destination,omitempty"`
}

func transferSQLFailure(action string, err error) error {
	var dbError *mysql.MySQLError
	if errors.As(err, &dbError) {
		return fmt.Errorf("%s (MySQL error %d)", action, dbError.Number)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: operation timed out or was interrupted", action)
	}
	return errors.New(action)
}

func transferConnection(ctx context.Context, config connection) (*sql.Conn, func(), error) {
	db, err := openRelational(inspection{Engine: "mysql", Config: config})
	if err != nil {
		return nil, nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	closeConn := func() { conn.Close(); db.Close() }
	if _, err := conn.ExecContext(ctx, "SET SESSION time_zone = '+00:00'"); err != nil {
		closeConn()
		return nil, nil, err
	}
	return conn, closeConn, nil
}

func transferTableNames(ctx context.Context, conn *sql.Conn) ([]string, error) {
	result, err := conn.QueryContext(ctx, "SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND ENGINE = 'InnoDB' ORDER BY TABLE_NAME LIMIT 2001")
	if err != nil {
		return nil, transferSQLFailure("Could not list InnoDB tables", err)
	}
	defer result.Close()
	names := []string{}
	for result.Next() {
		var name string
		if err := result.Scan(&name); err != nil {
			return nil, transferSQLFailure("Could not read table name", err)
		}
		names = append(names, name)
	}
	if len(names) > 2000 {
		return nil, errors.New("this database has more than 2,000 InnoDB tables")
	}
	return names, transferOptionalError("Could not finish listing tables", result.Err())
}

func transferTimestamps(ctx context.Context, conn *sql.Conn) (map[string][]string, error) {
	rows, err := conn.QueryContext(ctx, "SELECT TABLE_NAME, COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND DATA_TYPE IN ('datetime','timestamp') AND IS_NULLABLE = 'NO' ORDER BY TABLE_NAME, ORDINAL_POSITION LIMIT 10000")
	if err != nil {
		return nil, transferSQLFailure("Could not list timestamp columns", err)
	}
	defer rows.Close()
	fields := map[string][]string{}
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			return nil, transferSQLFailure("Could not read timestamp columns", err)
		}
		fields[table] = append(fields[table], column)
	}
	return fields, transferOptionalError("Could not finish listing timestamp columns", rows.Err())
}

func transferOptionalError(action string, err error) error {
	if err == nil {
		return nil
	}
	return transferSQLFailure(action, err)
}

func readTransferSchema(ctx context.Context, conn *sql.Conn, table string) (transferSchema, error) {
	var schema transferSchema
	err := conn.QueryRowContext(ctx, "SELECT ENGINE FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND BINARY TABLE_NAME = ? AND ENGINE = 'InnoDB'", table).Scan(&schema.Engine)
	if errors.Is(err, sql.ErrNoRows) {
		return schema, errors.New("table is missing or is not an InnoDB table")
	}
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the table", err)
	}
	result, err := conn.QueryContext(ctx, `SELECT COLUMN_NAME,COLUMN_TYPE,DATA_TYPE,COALESCE(COLLATION_NAME,''),EXTRA,IS_NULLABLE = 'YES'
 FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND BINARY TABLE_NAME = ? ORDER BY ORDINAL_POSITION`, table)
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the columns", err)
	}
	defer result.Close()
	for result.Next() {
		var col transferColumn
		if err := result.Scan(&col.Name, &col.Type, &col.DataType, &col.Collation, &col.Extra, &col.Nullable); err != nil {
			return schema, transferSQLFailure("Could not read column metadata", err)
		}
		schema.Columns = append(schema.Columns, col)
	}
	if err := result.Err(); err != nil {
		return schema, transferSQLFailure("Could not finish inspecting columns", err)
	}
	result.Close()
	result, err = conn.QueryContext(ctx, `SELECT COLUMN_NAME FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE()
 AND BINARY TABLE_NAME = ? AND INDEX_NAME = 'PRIMARY' ORDER BY SEQ_IN_INDEX`, table)
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the primary key", err)
	}
	defer result.Close()
	for result.Next() {
		var name string
		if err := result.Scan(&name); err != nil {
			return schema, transferSQLFailure("Could not read the primary key", err)
		}
		schema.Key = append(schema.Key, name)
	}
	return schema, transferOptionalError("Could not finish inspecting the primary key", result.Err())
}

func transferColumns(plan transferPlan) ([]string, error) {
	if len(plan.Source.Key) == 0 || len(plan.Source.Key) != len(plan.Destination.Key) || len(plan.Source.Columns) != len(plan.Destination.Columns) {
		return nil, errors.New("tables need matching columns and a matching primary key")
	}
	for i, name := range plan.Source.Key {
		if name != plan.Destination.Key[i] {
			return nil, errors.New("primary key columns and their order must match")
		}
	}
	target := make(map[string]transferColumn, len(plan.Destination.Columns))
	for _, col := range plan.Destination.Columns {
		target[col.Name] = col
	}
	columns := make([]string, 0, len(plan.Source.Columns))
	timestampOK := plan.Mapping.Timestamp == ""
	for _, col := range plan.Source.Columns {
		if target[col.Name] != col {
			return nil, fmt.Errorf("column %q differs in type, collation, nullability or attributes", col.Name)
		}
		if col.Name == plan.Mapping.Timestamp {
			timestampOK = !col.Nullable && (col.DataType == "timestamp" || col.DataType == "datetime")
		}
		if strings.Contains(col.Extra, "VIRTUAL GENERATED") || strings.Contains(col.Extra, "STORED GENERATED") {
			continue
		}
		switch col.DataType {
		case "geometry", "point", "linestring", "polygon", "multipoint", "multilinestring", "multipolygon", "geometrycollection", "vector":
			return nil, fmt.Errorf("column %q has a type this transfer cannot copy", col.Name)
		}
		columns = append(columns, col.Name)
	}
	if !timestampOK {
		return nil, errors.New("choose a non-null DATETIME or TIMESTAMP column for the incremental copy")
	}
	for _, key := range plan.Source.Key {
		found := false
		for _, col := range columns {
			found = found || col == key
		}
		if !found {
			return nil, errors.New("generated primary key columns cannot be copied")
		}
	}
	return columns, nil
}

func transferQuote(name string) string { return quoteReportIdentifier("mysql", name) }

func transferQuoted(names []string) []string {
	result := make([]string, len(names))
	for i, name := range names {
		result[i] = transferQuote(name)
	}
	return result
}

func transferSelect(plan transferPlan, fields []string, since string, cursor []any, limit int) (string, []any) {
	keys := transferQuoted(plan.Source.Key)
	clause := []string{}
	args := []any{}
	if since != "" {
		clause = append(clause, transferQuote(plan.Mapping.Timestamp)+" >= ?")
		args = append(args, since)
	}
	if len(cursor) > 0 {
		if len(keys) == 1 {
			clause = append(clause, keys[0]+" > ?")
		} else {
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(keys)), ",")
			clause = append(clause, "("+strings.Join(keys, ",")+") > ("+placeholders+")")
		}
		args = append(args, cursor...)
	}
	query := "SELECT " + strings.Join(fields, ",") + " FROM " + transferQuote(plan.Mapping.Source)
	if len(clause) > 0 {
		query += " WHERE " + strings.Join(clause, " AND ")
	}
	return query + " ORDER BY " + strings.Join(keys, ",") + " LIMIT " + strconv.Itoa(limit), args
}

func transferCutoff(request transferRequest) (string, error) {
	if len(request.Tables) == 0 || len(request.Tables) > 30 {
		return "", errors.New("select between 1 and 30 table mappings")
	}
	sources, targets := map[string]bool{}, map[string]bool{}
	for _, mapping := range request.Tables {
		if mapping.Source == "" || mapping.Destination == "" || sources[mapping.Source] || targets[mapping.Destination] {
			return "", errors.New("choose unique source and destination tables for each mapping")
		}
		if (request.Since == "") != (mapping.Timestamp == "") {
			return "", errors.New("choose a timestamp column for every incremental mapping")
		}
		sources[mapping.Source], targets[mapping.Destination] = true, true
	}
	if request.Since == "" {
		return "", nil
	}
	value, err := time.Parse(time.RFC3339, request.Since)
	if err != nil || value.Year() < 1000 {
		return "", errors.New("enter a valid changed-since date and time")
	}
	return value.UTC().Format("2006-01-02 15:04:05.999999"), nil
}

func transferEndpoints(ctx context.Context, request transferRequest) (source, target *sql.Conn, release func(), err error) {
	source, closeSource, err := transferConnection(ctx, request.Source)
	if err != nil {
		return nil, nil, nil, transferSQLFailure("Could not connect to the source", err)
	}
	target, closeTarget, err := transferConnection(ctx, request.Destination)
	if err != nil {
		closeSource()
		return nil, nil, nil, transferSQLFailure("Could not connect to the destination", err)
	}
	release = func() { closeSource(); closeTarget() }
	var a, b, sourceDB, targetDB string
	err = source.QueryRowContext(ctx, "SELECT @@server_uuid, DATABASE()").Scan(&a, &sourceDB)
	if err == nil {
		err = target.QueryRowContext(ctx, "SELECT @@server_uuid, DATABASE()").Scan(&b, &targetDB)
	}
	if err != nil {
		release()
		return nil, nil, nil, transferSQLFailure("Could not verify the MySQL endpoints", err)
	}
	if a == b && sourceDB == targetDB {
		release()
		return nil, nil, nil, errors.New("choose a different destination database")
	}
	return source, target, release, nil
}

func reviewTransfer(ctx context.Context, source, target *sql.Conn, request transferRequest, cutoff string, preview bool) ([]transferPlan, []transferSample, error) {
	plans := make([]transferPlan, 0, len(request.Tables))
	samples := make([]transferSample, 0, len(request.Tables))
	for _, mapping := range request.Tables {
		plan := transferPlan{Mapping: mapping}
		sample := transferSample{Source: mapping.Source, Destination: mapping.Destination, Rows: [][]*string{}}
		var err error
		plan.Source, err = readTransferSchema(ctx, source, mapping.Source)
		if err == nil {
			plan.Destination, err = readTransferSchema(ctx, target, mapping.Destination)
		}
		if err == nil {
			sample.Columns, err = transferColumns(plan)
		}
		if err == nil && preview {
			sample.Rows, err = sampleTransferRows(ctx, source, plan, sample.Columns, cutoff)
		}
		if err != nil {
			if !preview {
				return nil, nil, fmt.Errorf("%s → %s: %w", mapping.Source, mapping.Destination, err)
			}
			sample.Error = err.Error()
		} else {
			sample.Key = plan.Source.Key
			plans = append(plans, plan)
		}
		samples = append(samples, sample)
	}
	return plans, samples, nil
}

func sampleTransferRows(ctx context.Context, source *sql.Conn, plan transferPlan, columns []string, cutoff string) ([][]*string, error) {
	fields := transferQuoted(columns)
	for i, field := range fields {
		fields[i] = "LEFT(CAST(" + field + " AS BINARY),120)"
	}
	query, args := transferSelect(plan, fields, cutoff, nil, 5)
	rows, err := source.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, transferSQLFailure("Could not preview source rows", err)
	}
	defer rows.Close()
	result := [][]*string{}
	for rows.Next() {
		values := make([]*string, len(columns))
		addresses := make([]any, len(columns))
		for i := range values {
			addresses[i] = &values[i]
		}
		if err := rows.Scan(addresses...); err != nil {
			return nil, transferSQLFailure("Could not read the source sample", err)
		}
		for _, value := range values {
			if value != nil {
				*value = strings.ToValidUTF8(*value, "�")
			}
		}
		result = append(result, values)
	}
	return result, transferOptionalError("Could not finish reading the source sample", rows.Err())
}

func signTransferPreview(workspace string, request transferRequest, plans []transferPlan, deadline string) string {
	request.Preview = ""
	data, _ := json.Marshal(struct {
		Request transferRequest
		Plans   []transferPlan
	}{request, plans})
	mac := hmac.New(sha256.New, []byte(transferPreviewSecret))
	mac.Write([]byte(workspace + "\n" + deadline + "\n"))
	mac.Write(data)
	return deadline + "." + hex.EncodeToString(mac.Sum(nil))
}
