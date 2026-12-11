package analyzer

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

const agentMigrationSchema = `CREATE TABLE IF NOT EXISTS agent_migration(
	id TEXT PRIMARY KEY,scope TEXT NOT NULL,payload TEXT NOT NULL,status TEXT NOT NULL,run TEXT NOT NULL DEFAULT '',created INTEGER NOT NULL);
	CREATE INDEX IF NOT EXISTS agent_migration_scope ON agent_migration(scope,created);`

type agentMigration struct {
	Source      string            `json:"source"`
	Destination string            `json:"destination"`
	Tables      []transferMapping `json:"tables"`
	Since       string            `json:"since"`
	Checks      []record          `json:"checks"`
	Binding     string            `json:"binding"`
}

type agentApproval struct {
	Action  string `json:"action"`
	ID      string `json:"id"`
	Confirm string `json:"confirm"`
}

func buildAgentTransfer(inventory agentInventory, plan agentMigration) (transferRequest, error) {
	source, ok := inventory.Sources[plan.Source]
	target, okTarget := inventory.Sources[plan.Destination]
	if !ok || !okTarget || source.Engine == "demo" || source.MigrationTarget || !target.MigrationTarget || !target.Sandbox ||
		len(plan.Tables) == 0 || len(plan.Tables) > 12 {
		return transferRequest{}, errors.New("choose an approved MySQL or MariaDB reader and a registered sandbox destination")
	}
	left, err := source.inspection()
	if err != nil {
		return transferRequest{}, err
	}
	right, err := target.inspection()
	if err != nil {
		return transferRequest{}, err
	}
	for _, mapping := range plan.Tables {
		if !source.allows(mapping.Source) || !target.allows(mapping.Destination) {
			return transferRequest{}, errors.New("a mapped table is outside the approved inventory")
		}
	}
	return transferRequest{Source: left.Config, Destination: right.Config, Tables: plan.Tables, Since: plan.Since}, nil
}

func mysqlForeignKeys(ctx context.Context, connection *sql.Conn, table string) ([]string, error) {
	rows, err := connection.QueryContext(ctx, `SELECT COLUMN_NAME,REFERENCED_TABLE_NAME,REFERENCED_COLUMN_NAME,REFERENCED_TABLE_SCHEMA=DATABASE()
		FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME=?
		AND REFERENCED_TABLE_NAME IS NOT NULL ORDER BY COLUMN_NAME,REFERENCED_TABLE_NAME,REFERENCED_COLUMN_NAME`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []string{}
	for rows.Next() {
		var from, to, field string
		var local bool
		if err := rows.Scan(&from, &to, &field, &local); err != nil {
			return nil, err
		}
		if !local {
			return nil, errors.New("cross-schema foreign keys require manual migration review")
		}
		keys = append(keys, from+"\x00"+to+"\x00"+field)
	}
	return keys, rows.Err()
}

func reviewAgentTransfer(ctx context.Context, request transferRequest) (string, []record, error) {
	cutoff, err := transferCutoff(request)
	if err != nil {
		return "", nil, err
	}
	left, right, release, err := transferEndpoints(ctx, request)
	if err != nil {
		return "", nil, errors.New("could not authenticate both approved migration connections")
	}
	defer release()
	if err := left.PingContext(ctx); err != nil {
		return "", nil, errors.New("source login check failed")
	}
	if err := right.PingContext(ctx); err != nil {
		return "", nil, errors.New("destination login check failed")
	}
	plans, _, err := reviewTransfer(ctx, left, right, request, cutoff, false)
	if err != nil {
		return "", nil, err
	}
	if len(plans) != len(request.Tables) {
		return "", nil, errors.New("source and destination schemas did not match")
	}
	names := map[string]string{}
	for _, mapping := range request.Tables {
		names[mapping.Source] = mapping.Destination
	}
	checks := []record{}
	for _, plan := range plans {
		leftKeys, err := mysqlForeignKeys(ctx, left, plan.Mapping.Source)
		if err != nil {
			return "", nil, errors.New("could not verify source foreign keys")
		}
		rightKeys, err := mysqlForeignKeys(ctx, right, plan.Mapping.Destination)
		if err != nil {
			return "", nil, errors.New("could not verify destination foreign keys")
		}
		for i, key := range leftKeys {
			parts := strings.Split(key, "\x00")
			if mapped := names[parts[1]]; mapped != "" {
				parts[1] = mapped
			}
			leftKeys[i] = strings.Join(parts, "\x00")
		}
		slices.Sort(leftKeys)
		slices.Sort(rightKeys)
		if !slices.Equal(leftKeys, rightKeys) {
			return "", nil, errors.New("foreign-key mappings do not match")
		}
		schema, _ := json.Marshal([]any{plan, leftKeys, rightKeys})
		checks = append(checks, record{"source": plan.Mapping.Source, "destination": plan.Mapping.Destination,
			"columns": len(plan.Source.Columns), "foreign_key_columns": len(leftKeys), "logins_verified": true, "schema_digest": contentID(string(schema))})
	}
	deadline := strconv.FormatInt(time.Now().Add(15*time.Minute).Unix(), 10)
	return signTransferPreview(currentWorkspace(ctx).id, request, plans, deadline), checks, nil
}

func (s *appState) loadAgentMigration(ctx context.Context, id string) (agentMigration, string, string, error) {
	var plan agentMigration
	var raw, status, run string
	err := s.db.QueryRowContext(ctx, "SELECT payload,status,run FROM agent_migration WHERE id=? AND scope=?", id, agentMigrationScope(ctx)).Scan(&raw, &status, &run)
	if err != nil {
		return plan, "", "", errors.New("migration plan is unavailable")
	}
	return plan, status, run, json.Unmarshal([]byte(raw), &plan)
}

func agentMigrationScope(ctx context.Context) string {
	return contentID("agent-migration", currentWorkspace(ctx).id)
}

func agentTransferBinding(request transferRequest) string {
	return contentID(sourceIdentity(inspection{Engine: "mysql", Config: request.Source}),
		sourceIdentity(inspection{Engine: "mysql", Config: request.Destination}))
}

func (s *appState) agentMigrationTool(ctx context.Context, inventory agentInventory, input agentToolRequest) (any, error) {
	if input.Tool == "migration_status" {
		return s.agentMigrationStatus(ctx, input.ID)
	}
	plan := agentMigration{Source: input.Source, Destination: input.Destination, Tables: input.Tables, Since: input.Since}
	if input.Tool == "resume_mysql_migration" {
		previous, state, run, err := s.loadAgentMigration(ctx, input.ID)
		if err != nil || state != "started" || run == "" {
			return nil, errors.New("choose a previously started migration")
		}
		transfer, err := s.agentLinkedTransfer(ctx, run)
		if err != nil || !slices.Contains([]string{"failed", "interrupted", "partial", "partial_failed"}, transfer.Status) {
			return nil, errors.New("only a failed or interrupted migration can be restaged")
		}
		plan = previous
	}
	request, err := buildAgentTransfer(inventory, plan)
	if err != nil {
		return nil, err
	}
	_, checks, err := reviewAgentTransfer(ctx, request)
	if err != nil {
		return nil, err
	}
	plan.Checks = checks
	plan.Binding = agentTransferBinding(request)
	payload, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	id := rand.Text()
	scope := agentMigrationScope(ctx)
	result, err := s.db.ExecContext(ctx, `INSERT INTO agent_migration
		SELECT ?,?,?,'staged','',unixepoch() WHERE (SELECT COUNT(*) FROM agent_migration
			WHERE scope=? AND status='staged' AND created>unixepoch()-86400)<25`, id, scope, string(payload), scope)
	if err != nil {
		return nil, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return nil, errors.New("too many staged migrations; review existing plans")
	}
	return record{"id": id, "status": "staged", "tables": checks, "review": "A human must start this migration in Databases → Data Transfer."}, nil
}

func (s *appState) agentLinkedTransfer(ctx context.Context, run string) (transferRun, error) {
	var transfer transferRun
	var payload []byte
	err := s.db.QueryRowContext(ctx, "SELECT payload FROM transfer_runs WHERE workspace=? AND id=?", currentWorkspace(ctx).id, run).Scan(&payload)
	if err != nil {
		return transfer, err
	}
	return transfer, json.Unmarshal(payload, &transfer)
}

func (s *appState) agentMigrationStatus(ctx context.Context, id string) (record, error) {
	plan, status, run, err := s.loadAgentMigration(ctx, id)
	if err != nil {
		return nil, err
	}
	result := record{"id": id, "status": status, "source": plan.Source, "destination": plan.Destination, "tables": plan.Checks}
	if run != "" {
		transfer, err := s.agentLinkedTransfer(ctx, run)
		if err != nil {
			if status == "starting" && errors.Is(err, sql.ErrNoRows) {
				return result, nil
			}
			return nil, err
		}
		result["status"], result["verification"] = transfer.Status, transfer.Tables
	}
	return result, nil
}

func (s *appState) approveAgentMigration(ctx context.Context, input agentApproval) (any, error) {
	switch input.Action {
	case "list":
		rows, err := s.db.QueryContext(ctx, "SELECT id FROM agent_migration WHERE scope=? ORDER BY created DESC,rowid DESC LIMIT 30", agentMigrationScope(ctx))
		if err != nil {
			return nil, err
		}
		ids := []string{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		results := []record{}
		for _, id := range ids {
			data, err := s.agentMigrationStatus(ctx, id)
			if err != nil {
				return nil, err
			}
			results = append(results, data)
		}
		return results, nil
	case "start":
		if input.Confirm != "START SANDBOX MIGRATION" {
			return nil, errors.New("confirm the sandbox migration before copying")
		}
		plan, status, _, err := s.loadAgentMigration(ctx, input.ID)
		if err != nil || status != "staged" {
			return nil, errors.New("choose a staged migration")
		}
		inventory, err := configuredAgentInventory()
		if err != nil {
			return nil, err
		}
		request, err := buildAgentTransfer(inventory, plan)
		if err != nil {
			return nil, err
		}
		token, checks, err := reviewAgentTransfer(ctx, request)
		if err != nil {
			return nil, err
		}
		if plan.Binding != agentTransferBinding(request) || !sameJSON(plan.Checks, checks) {
			return nil, errors.New("the inventory or schema changed; stage a fresh migration")
		}
		request.Preview = token
		runID := contentID("transfer", currentWorkspace(ctx).id, token)
		result, err := s.db.ExecContext(ctx, "UPDATE agent_migration SET status='starting',run=? WHERE id=? AND scope=? AND status='staged' AND created>unixepoch()-86400", runID, input.ID, agentMigrationScope(ctx))
		if err != nil {
			return nil, err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return nil, errors.New("migration expired or another operator started it")
		}
		entry, err := s.startTransfer(ctx, request)
		approvalStatus := "started"
		if err != nil {
			approvalStatus = "staged"
		}
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, saveErr := s.db.ExecContext(saveCtx, "UPDATE agent_migration SET status=?,run=? WHERE id=? AND scope=?", approvalStatus, entry.ID, input.ID, agentMigrationScope(ctx)); saveErr != nil {
			return nil, saveErr
		}
		logAIEvent(ctx, "agent.migration.approval", input.ID, approvalStatus)
		if err != nil {
			return nil, fmt.Errorf("could not start reviewed transfer: %w", err)
		}
		return s.agentMigrationStatus(saveCtx, input.ID)
	}
	return nil, errors.New("unknown migration review action")
}

func (s *appState) recoverAgentMigrations(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE agent_migration
		SET status=CASE WHEN EXISTS(SELECT 1 FROM transfer_runs t WHERE t.id=agent_migration.run) THEN 'started' ELSE 'staged' END,
		    run=CASE WHEN EXISTS(SELECT 1 FROM transfer_runs t WHERE t.id=agent_migration.run) THEN run ELSE '' END
		WHERE status='starting'`)
	return err
}
