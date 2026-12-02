package main

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

func (s *appState) previewTransfer(ctx context.Context, request transferRequest) (record, error) {
	cutoff, err := transferCutoff(request)
	if err != nil {
		return nil, err
	}
	source, target, release, err := transferEndpoints(ctx, request)
	if err != nil {
		return nil, err
	}
	defer release()
	plans, samples, err := reviewTransfer(ctx, source, target, request, cutoff, true)
	if err != nil {
		return nil, err
	}
	response := record{"tables": samples}
	if len(plans) == len(request.Tables) {
		deadline := strconv.FormatInt(time.Now().Add(15*time.Minute).Unix(), 10)
		response["preview"] = signTransferPreview(currentWorkspace(ctx).id, request, plans, deadline)
	}
	return response, nil
}

func (s *appState) listTransfers(ctx context.Context) ([]transferRun, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT payload FROM transfer_runs WHERE workspace = ? ORDER BY started DESC, rowid DESC LIMIT 50", currentWorkspace(ctx).id)
	if err != nil {
		return nil, errors.New("could not load transfer history")
	}
	defer rows.Close()
	result := []transferRun{}
	for rows.Next() {
		var data []byte
		var entry transferRun
		if rows.Scan(&data) != nil || json.Unmarshal(data, &entry) != nil {
			return nil, errors.New("could not read transfer history")
		}
		if entry.Status == "interrupted" {
			for i := range entry.Tables {
				switch entry.Tables[i].Status {
				case "running":
					entry.Tables[i].Status = "interrupted"
				case "queued":
					entry.Tables[i].Status = "not started"
				}
			}
		}
		result = append(result, entry)
	}
	if rows.Err() != nil {
		return nil, errors.New("could not finish reading transfer history")
	}
	return result, nil
}

func (s *appState) startTransfer(ctx context.Context, request transferRequest) (transferRun, error) {
	var entry transferRun
	cutoff, err := transferCutoff(request)
	if err != nil {
		return entry, err
	}
	deadline, _, ok := strings.Cut(request.Preview, ".")
	expires, parseErr := strconv.ParseInt(deadline, 10, 64)
	if !ok || parseErr != nil || len(request.Preview) > 90 || time.Now().Unix() >= expires {
		return entry, errors.New("review a fresh transfer preview before starting")
	}
	source, target, release, err := transferEndpoints(ctx, request)
	if err != nil {
		return entry, err
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	plans, _, err := reviewTransfer(ctx, source, target, request, cutoff, false)
	if err != nil {
		return entry, err
	}
	workspace := currentWorkspace(ctx).id
	if !hmac.Equal([]byte(request.Preview), []byte(signTransferPreview(workspace, request, plans, deadline))) {
		return entry, errors.New("the connection, mappings or schemas changed. Generate a new preview")
	}
	entry = transferRun{ID: contentID("transfer", workspace, request.Preview), Source: request.Source.Database, Destination: request.Destination.Database, Since: request.Since, Started: time.Now().UTC(), Status: "running"}
	for _, plan := range plans {
		entry.Tables = append(entry.Tables, transferTableStatus{Source: plan.Mapping.Source, Destination: plan.Mapping.Destination, Status: "queued"})
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return entry, err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO transfer_runs(id,workspace,started,status,payload) VALUES(?,?,?,?,?)", entry.ID, workspace, entry.Started.Unix(), entry.Status, data)
	if err != nil {
		return entry, errors.New("could not start transfer. Check for an active run or generate a new preview")
	}
	s.mu.Lock()
	parent := s.workerContext
	s.mu.Unlock()
	runRelease := release
	release = nil
	// The response and background worker must not share the mutable status slice.
	response := entry
	response.Tables = append([]transferTableStatus(nil), entry.Tables...)
	go s.runTransfer(parent, entry, source, target, runRelease, plans, cutoff)
	return response, nil
}

func (s *appState) persistTransfer(entry transferRun) error {
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err = s.db.ExecContext(ctx, "UPDATE transfer_runs SET status=?,payload=? WHERE id=?", entry.Status, data, entry.ID)
	return err
}

func (s *appState) runTransfer(parent context.Context, entry transferRun, source, target *sql.Conn, release func(), plans []transferPlan, cutoff string) {
	defer release()
	ctx, cancel := context.WithTimeout(parent, 4*time.Hour)
	defer cancel()
	var runErr error
	if _, err := target.ExecContext(ctx, `SET SESSION sql_mode = CONCAT_WS(',', NULLIF(@@SESSION.sql_mode,''), 'STRICT_ALL_TABLES', 'NO_AUTO_VALUE_ON_ZERO'),
		SESSION foreign_key_checks = 1, SESSION unique_checks = 1`); err != nil {
		runErr = transferSQLFailure("Could not set the destination SQL write mode", err)
	}
	for i, plan := range plans {
		if runErr != nil {
			break
		}
		table := &entry.Tables[i]
		table.Status = "running"
		if s.persistTransfer(entry) != nil {
			runErr = errors.New("could not save transfer progress")
		} else {
			runErr = copyTransferTable(ctx, source, target, plan, cutoff, func(copied, skipped int64) error {
				table.Copied += copied
				table.Skipped += skipped
				if s.persistTransfer(entry) != nil {
					return errors.New("could not save transfer progress after committing a batch")
				}
				return nil
			})
		}
		if runErr != nil {
			table.Status, table.Error = "failed", runErr.Error()
		} else {
			table.Status = "completed"
		}
		if s.persistTransfer(entry) != nil && runErr == nil {
			runErr = errors.New("could not save transfer progress")
		}
	}
	entry.Status = "completed"
	if runErr != nil {
		entry.Status, entry.Error = "failed", runErr.Error()
		for i := range entry.Tables {
			if entry.Tables[i].Status == "queued" {
				entry.Tables[i].Status = "not started"
			}
		}
	}
	if err := s.persistTransfer(entry); err != nil {
		log.Printf("Could not finalize transfer %s: %v", entry.ID, err)
	}
}

func transferCursorValue(column transferColumn, value []byte) (any, error) {
	switch column.DataType {
	case "tinyint", "smallint", "mediumint", "int", "bigint", "year":
		if strings.Contains(column.Type, "unsigned") || column.DataType == "year" {
			return strconv.ParseUint(string(value), 10, 64)
		}
		return strconv.ParseInt(string(value), 10, 64)
	default:
		return value, nil
	}
}

func copyTransferTable(ctx context.Context, source, target *sql.Conn, plan transferPlan, cutoff string, progress func(int64, int64) error) error {
	columns, err := transferColumns(plan)
	if err != nil {
		return err
	}
	targetColumns := transferQuoted(columns)
	params := strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",")
	insert := "INSERT INTO " + transferQuote(plan.Mapping.Destination) + " (" + strings.Join(targetColumns, ",") + ") VALUES (" + params + ")"
	positions := map[string]int{}
	for i, name := range columns {
		positions[name] = i
	}
	columnMetadata := map[string]transferColumn{}
	for _, column := range plan.Source.Columns {
		columnMetadata[column.Name] = column
	}
	read, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return transferSQLFailure("Could not open a consistent source snapshot", err)
	}
	defer read.Rollback()
	var cursor []any
	for {
		query, args := transferSelect(plan, targetColumns, cutoff, cursor, transferBatchSize)
		batch, err := readTransferBatch(ctx, read, query, args, len(columns))
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		last := batch[len(batch)-1]
		cursor = make([]any, len(plan.Source.Key))
		for i, name := range plan.Source.Key {
			cursor[i], err = transferCursorValue(columnMetadata[name], last[positions[name]].([]byte))
			if err != nil {
				return errors.New("could not read the source primary key")
			}
		}
		copied, skipped, err := writeTransferBatch(ctx, target, insert, batch)
		if err != nil {
			return err
		}
		if err := progress(copied, skipped); err != nil {
			return err
		}
	}
}

func readTransferBatch(ctx context.Context, tx *sql.Tx, query string, args []any, columns int) ([][]any, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, transferSQLFailure("Could not read the source batch", err)
	}
	defer rows.Close()
	result := make([][]any, 0, transferBatchSize)
	bytes := 0
	for rows.Next() {
		values := make([][]byte, columns)
		pointers := make([]any, columns)
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, transferSQLFailure("Could not decode a source row", err)
		}
		row := make([]any, columns)
		for i, value := range values {
			bytes += len(value)
			if value != nil {
				row[i] = value
			}
		}
		if bytes > 8<<20 {
			if len(result) == 0 {
				return nil, errors.New("a source row exceeds the 8 MiB transfer limit")
			}
			// Resume at the last retained key on the next read.
			break
		}
		result = append(result, row)
	}
	return result, transferOptionalError("Could not finish reading the source batch", rows.Err())
}

func writeTransferBatch(ctx context.Context, dest *sql.Conn, statement string, batch [][]any) (int64, int64, error) {
	tx, err := dest.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, transferSQLFailure("Could not begin the destination batch", err)
	}
	defer tx.Rollback()
	insert, err := tx.PrepareContext(ctx, statement)
	if err != nil {
		return 0, 0, transferSQLFailure("Could not prepare the destination insert", err)
	}
	defer insert.Close()
	var copied, skipped int64
	for _, row := range batch {
		_, err := insert.ExecContext(ctx, row...)
		var duplicate *mysql.MySQLError
		switch {
		case err == nil:
			copied++
		case errors.As(err, &duplicate) && duplicate.Number == 1062:
			skipped++
		default:
			return 0, 0, transferSQLFailure("Destination batch was rolled back", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, transferSQLFailure("Could not confirm the destination commit. Check the destination before retrying", err)
	}
	return copied, skipped, nil
}

func (s *appState) recoverTransfers() error {
	_, err := s.db.Exec(`UPDATE transfer_runs SET status='interrupted',
 payload=json_set(CAST(payload AS TEXT),'$.status','interrupted','$.error','The service stopped. Check the destination before retrying. Only recorded batches are reflected in these counts.')
 WHERE status='running'`)
	return err
}
