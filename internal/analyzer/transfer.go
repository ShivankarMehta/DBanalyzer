package analyzer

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
	"strings"
	"time"
)

const transferBatchSize = 100

var transferPreviewSecret = rand.Text()

type transferMapping struct {
	Source      string
	Destination string
	Timestamp   string
}

type transferRequest struct {
	Engine      string `json:"engine,omitempty"`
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
	Engine              string
	Mapping             transferMapping
	Source, Destination transferSchema
	SourceConfig        connection
	DestinationConfig   connection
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
	return &transferRetryEndpoint{Host: c.Host, Port: c.Port, Database: c.Database, User: c.User, TLS: c.UseTLS()}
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
	return transferSQLFailureMsg(action, err)
}

func transferConnection(ctx context.Context, config connection) (*sql.Conn, func(), error) {
	return transferConnectionFor(ctx, "mysql", config)
}

func transferTableNames(ctx context.Context, conn *sql.Conn) ([]string, error) {
	return transferTableNamesFor(ctx, "mysql", conn, connection{})
}

func transferTimestamps(ctx context.Context, conn *sql.Conn) (map[string][]string, error) {
	return transferTimestampsFor(ctx, "mysql", conn, connection{})
}

func transferOptionalError(action string, err error) error {
	if err == nil {
		return nil
	}
	return transferSQLFailure(action, err)
}

func readTransferSchema(ctx context.Context, conn *sql.Conn, table string) (transferSchema, error) {
	return readTransferSchemaFor(ctx, "mysql", conn, connection{}, table)
}

func transferColumns(plan transferPlan) ([]string, error) {
	engine := plan.Engine
	if engine == "" {
		engine = "mysql"
	}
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
			timestampOK = transferTimestampOK(engine, col)
		}
		if strings.Contains(col.Extra, "VIRTUAL GENERATED") || strings.Contains(col.Extra, "STORED GENERATED") {
			continue
		}
		if transferUnsupportedType(engine, col.DataType) {
			return nil, fmt.Errorf("column %q has a type this transfer cannot copy", col.Name)
		}
		columns = append(columns, col.Name)
	}
	if !timestampOK {
		return nil, errors.New("choose a non-null date/time column for the incremental copy")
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

func transferQuote(name string) string { return transferQuoteIdent("mysql", name) }

func transferQuoted(names []string) []string {
	return transferQuotedFor("mysql", names)
}

func transferQuotedFor(engine string, names []string) []string {
	result := make([]string, len(names))
	for i, name := range names {
		result[i] = transferQuoteIdent(engine, name)
	}
	return result
}

func transferSelect(plan transferPlan, fields []string, since string, cursor []any, limit int) (string, []any) {
	engine := plan.Engine
	if engine == "" {
		engine = "mysql"
	}
	return transferSelectFor(engine, plan, plan.SourceConfig, fields, since, cursor, limit)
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
	engine, err := request.transferEngine()
	if err != nil {
		return nil, nil, nil, err
	}
	source, closeSource, err := transferConnectionFor(ctx, engine, request.Source)
	if err != nil {
		return nil, nil, nil, transferSQLFailure("Could not connect to the source", err)
	}
	target, closeTarget, err := transferConnectionFor(ctx, engine, request.Destination)
	if err != nil {
		closeSource()
		return nil, nil, nil, transferSQLFailure("Could not connect to the destination", err)
	}
	release = func() { closeSource(); closeTarget() }
	if err := transferVerifyEndpoints(ctx, engine, source, target, request.Source, request.Destination); err != nil {
		release()
		return nil, nil, nil, err
	}
	return source, target, release, nil
}

func reviewTransfer(ctx context.Context, source, target *sql.Conn, request transferRequest, cutoff string, preview bool) ([]transferPlan, []transferSample, error) {
	engine, err := request.transferEngine()
	if err != nil {
		return nil, nil, err
	}
	plans := make([]transferPlan, 0, len(request.Tables))
	samples := make([]transferSample, 0, len(request.Tables))
	for _, mapping := range request.Tables {
		plan := transferPlan{Engine: engine, Mapping: mapping, SourceConfig: request.Source, DestinationConfig: request.Destination}
		sample := transferSample{Source: mapping.Source, Destination: mapping.Destination, Rows: [][]*string{}}
		plan.Source, err = readTransferSchemaFor(ctx, engine, source, request.Source, mapping.Source)
		if err == nil {
			plan.Destination, err = readTransferSchemaFor(ctx, engine, target, request.Destination, mapping.Destination)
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
	engine := plan.Engine
	if engine == "" {
		engine = "mysql"
	}
	fields := transferQuotedFor(engine, columns)
	for i, field := range fields {
		fields[i] = transferSampleCast(engine, field)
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
