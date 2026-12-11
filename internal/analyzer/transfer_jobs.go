package analyzer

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
	entry.RetrySource, entry.RetryDestination = retryEndpoint(request.Source), retryEndpoint(request.Destination)
	for _, plan := range plans {
		entry.Tables = append(entry.Tables, transferTableStatus{Source: plan.Mapping.Source, Destination: plan.Mapping.Destination,
			Timestamp: plan.Mapping.Timestamp, Status: "queued"})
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
	engine := "mysql"
	if len(plans) > 0 && plans[0].Engine != "" {
		engine = plans[0].Engine
	}
	runErr = transferPrepareDestination(ctx, engine, target)
	for i, plan := range plans {
		if runErr != nil {
			break
		}
		table := &entry.Tables[i]
		table.Status = "running"
		if s.persistTransfer(entry) != nil {
			runErr = errors.New("could not save transfer progress")
		} else {
			runErr = copyTransferTable(ctx, source, target, plan, cutoff, table, func() error {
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
	return transferCursorValueFor("mysql", column, value)
}

func copyTransferTable(ctx context.Context, source, target *sql.Conn, plan transferPlan, cutoff string, table *transferTableStatus, progress func() error) error {
	engine := plan.Engine
	if engine == "" {
		engine = "mysql"
	}
	columns, err := transferColumns(plan)
	if err != nil {
		return err
	}
	targetColumns := transferQuotedFor(engine, columns)
	insert := "INSERT INTO " + transferQualifiedTable(engine, plan.DestinationConfig, plan.Mapping.Destination) +
		" (" + strings.Join(targetColumns, ",") + ") VALUES (" + transferParams(engine, len(columns)) + ")"
	positions := map[string]int{}
	for i, name := range columns {
		positions[name] = i
	}
	columnMetadata := map[string]transferColumn{}
	for _, column := range plan.Source.Columns {
		columnMetadata[column.Name] = column
	}
	readOpts := &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	if engine == "sqlserver" {
		readOpts.Isolation = sql.LevelReadCommitted
	}
	read, err := source.BeginTx(ctx, readOpts)
	if err != nil {
		return transferSQLFailure("Could not open a consistent source snapshot", err)
	}
	defer read.Rollback()
	var cursor []any
	var mismatches int64
	for {
		query, args := transferSelect(plan, targetColumns, cutoff, cursor, transferBatchSize)
		batch, err := readTransferBatch(ctx, read, query, args, len(columns))
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			sourceRows := table.Copied + table.Skipped
			table.SourceRows = &sourceRows
			var destinationRows int64
			if err := target.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+transferQualifiedTable(engine, plan.DestinationConfig, plan.Mapping.Destination)).Scan(&destinationRows); err != nil {
				table.VerificationError = "Destination count could not be read."
			} else {
				table.TargetRows = &destinationRows
			}
			table.Mismatches = &mismatches
			return nil
		}
		last := batch[len(batch)-1]
		cursor = make([]any, len(plan.Source.Key))
		for i, name := range plan.Source.Key {
			cursor[i], err = transferCursorValueFor(engine, columnMetadata[name], last[positions[name]].([]byte))
			if err != nil {
				return errors.New("could not read the source primary key")
			}
		}
		copied, skipped, err := writeTransferBatchFor(ctx, engine, target, insert, batch)
		if err != nil {
			return err
		}
		table.Copied += copied
		table.Skipped += skipped
		differences, err := verifyTransferBatch(ctx, target, plan, targetColumns, positions, columnMetadata, batch)
		if err != nil {
			// A verification error never undoes an already committed batch.
			return errors.New("copy committed, but destination verification could not finish; review the destination before retrying")
		}
		mismatches += differences
		if err := progress(); err != nil {
			return err
		}
	}
}

func transferVerificationKey(row []any, positions []int) string {
	values := make([]any, len(positions))
	for i, position := range positions {
		values[i] = row[position]
	}
	encoded, _ := json.Marshal(values)
	return string(encoded)
}

func verifyTransferBatch(ctx context.Context, target *sql.Conn, plan transferPlan, fields []string, positions map[string]int, metadata map[string]transferColumn, batch [][]any) (int64, error) {
	engine := plan.Engine
	if engine == "" {
		engine = "mysql"
	}
	keyPositions := make([]int, len(plan.Source.Key))
	for i, name := range plan.Source.Key {
		keyPositions[i] = positions[name]
	}
	keys := transferQuotedFor(engine, plan.Source.Key)
	predicate := keys[0]
	paramIndex := 1
	if len(keys) > 1 {
		predicate = "(" + strings.Join(keys, ",") + ")"
	}
	expected := make(map[string]string, len(batch))
	args := make([]any, 0, len(batch)*len(keys))
	inParts := make([]string, 0, len(batch))
	for _, row := range batch {
		value, _ := json.Marshal(row)
		expected[transferVerificationKey(row, keyPositions)] = string(value)
		tupleParts := make([]string, len(keys))
		for i, name := range plan.Source.Key {
			arg, err := transferCursorValueFor(engine, metadata[name], row[keyPositions[i]].([]byte))
			if err != nil {
				return 0, err
			}
			args = append(args, arg)
			tupleParts[i] = transferParam(engine, paramIndex)
			paramIndex++
		}
		if len(keys) == 1 {
			inParts = append(inParts, tupleParts[0])
		} else {
			inParts = append(inParts, "("+strings.Join(tupleParts, ",")+")")
		}
	}
	query := "SELECT " + strings.Join(fields, ",") + " FROM " + transferQualifiedTable(engine, plan.DestinationConfig, plan.Mapping.Destination) +
		" WHERE " + predicate + " IN (" + strings.Join(inParts, ",") + ")"
	rows, err := target.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		values := make([][]byte, len(fields))
		pointers := make([]any, len(fields))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return 0, err
		}
		row := make([]any, len(fields))
		for i, value := range values {
			if value != nil {
				row[i] = value
			}
		}
		key := transferVerificationKey(row, keyPositions)
		actual, _ := json.Marshal(row)
		if expected[key] == string(actual) {
			delete(expected, key)
		}
	}
	return int64(len(expected)), rows.Err()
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
	return writeTransferBatchFor(ctx, "mysql", dest, statement, batch)
}

func writeTransferBatchFor(ctx context.Context, engine string, dest *sql.Conn, statement string, batch [][]any) (int64, int64, error) {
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
		switch {
		case err == nil:
			copied++
		case transferIsDuplicate(engine, err):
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
