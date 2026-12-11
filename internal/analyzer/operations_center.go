package analyzer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

type opsTimelineEntry struct {
	When   string `json:"when"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
	Team   string `json:"team"`
}

func (s *appState) operationsCenter(ctx context.Context, input operationsRequest) (record, error) {
	switch input.Action {
	case "review":
		return s.recordMigrationReview(ctx, input)
	case "approve":
		return s.approveMigrationReview(ctx, input)
	case "issue", "rotate", "revoke":
		return s.manageOpsService(ctx, input)
	case "policy":
		input.Team = strings.TrimSpace(input.Team)
		if input.Team == "" || len(input.Team) > 80 || input.MaxBytes < 0 || input.BudgetCents < 0 || input.CallCents < 0 ||
			input.CallCents > 1000000 || input.BudgetCents > 1000000000 {
			return nil, errors.New("enter a team and valid nonnegative limits")
		}
		_, err := s.db.ExecContext(ctx, `INSERT INTO ops_policy VALUES(?,?,?,?,?) ON CONFLICT(scope)
			DO UPDATE SET team=excluded.team,max_bytes=excluded.max_bytes,budget_cents=excluded.budget_cents,call_cents=excluded.call_cents`,
			agentDataScope(ctx), input.Team, input.MaxBytes, input.BudgetCents, input.CallCents)
		if err != nil {
			return nil, err
		}
		logAIEvent(ctx, "operations.policy", "Updated owner and capacity thresholds", "success")
	case "overview":
	default:
		return nil, errors.New("unknown operations action")
	}
	return s.operationsOverview(ctx, input.Snapshot)
}

func (s *appState) operationsOverview(ctx context.Context, snapshot string) (record, error) {
	scope := agentDataScope(ctx)
	team := "Workspace operators"
	var ceiling, budget, callCost, storage, backups, calls, idle int64
	err := s.db.QueryRowContext(ctx, "SELECT team,max_bytes,budget_cents,call_cents FROM ops_policy WHERE scope=?", scope).
		Scan(&team, &ceiling, &budget, &callCost)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT SUM(length(CAST(t.title AS BLOB))+length(t.status)+length(t.due)+24) FROM dev_task t
			JOIN dev_env d ON d.id=t.env WHERE d.scope=? AND d.expires>unixepoch()),0),
		COALESCE((SELECT SUM(length(CAST(spec AS BLOB))+length(CAST(tasks AS BLOB))) FROM dev_backup WHERE scope=? AND expires>unixepoch()),0),
		(SELECT COUNT(*) FROM ai_audit WHERE scope=? AND event='model.call' AND detail NOT LIKE 'ollama / %'
			AND created>=unixepoch('now','start of month','utc')),
		(SELECT COUNT(*) FROM dev_env d WHERE d.scope=? AND d.expires>unixepoch() AND d.expires<=unixepoch()+518400
			AND NOT EXISTS(SELECT 1 FROM dev_event WHERE env=d.id AND created>unixepoch()-86400))`, scope, scope, scope, scope).
		Scan(&storage, &backups, &calls, &idle)
	if err != nil {
		return nil, err
	}
	est := calls * callCost
	if _, err = s.db.ExecContext(ctx, `INSERT INTO ops_capacity VALUES(?,date('now'),?,?)
		ON CONFLICT(scope,day) DO UPDATE SET storage=excluded.storage,backups=excluded.backups`, scope, storage, backups); err != nil {
		return nil, err
	}
	growth, err := s.opsCapacityHistory(ctx, scope)
	if err != nil {
		return nil, err
	}
	history, timeline, err := s.operationsHistory(ctx, scope, team)
	if err != nil {
		return nil, err
	}
	alerts := []string{}
	if ceiling > 0 && storage+backups >= ceiling {
		alerts = append(alerts, "Estimated environment and backup storage is at or above the limit.")
		s.routeOpsAlert(ctx, "storage threshold", time.Now().UTC().Format(time.DateOnly))
	}
	if budget > 0 && callCost > 0 && est >= budget {
		alerts = append(alerts, "Estimated monthly model spend is at or above the budget.")
		s.routeOpsAlert(ctx, "estimated budget threshold", time.Now().UTC().Format("2006-01"))
	}
	if idle > 0 {
		alerts = append(alerts, fmt.Sprintf("%d environment(s) had no row changes in the last day.", idle))
	}
	var sessions, sourceBytes *int64
	if snapshot != "" {
		source, err := s.workspaceSource(ctx, snapshot)
		if err != nil {
			return nil, err
		}
		events, err := s.healthEvents(ctx, source)
		if err != nil {
			return nil, err
		}
		for _, event := range events {
			timeline = append(timeline, opsTimelineEntry{When: event.CheckedAt, Kind: "Database health", Detail: event.Label + ": " + event.Message, Team: team})
		}
		versions, err := s.schemaVersions(ctx, snapshot)
		if err != nil {
			return nil, err
		}
		for _, v := range versions {
			timeline = append(timeline, opsTimelineEntry{When: v.At.UTC().Format(time.RFC3339), Kind: "Schema snapshot", Detail: v.ID, Team: team})
		}
		var payload []byte
		err = s.db.QueryRowContext(ctx, "SELECT payload FROM health_history WHERE source=? ORDER BY id DESC LIMIT 1", source).Scan(&payload)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		var check healthSample
		if len(payload) > 0 && json.Unmarshal(payload, &check) == nil {
			for _, key := range []string{"active_sessions", "Threads_connected", "connected_clients"} {
				if n, ok := check.Stats[key]; ok {
					sessions = &n
					break
				}
			}
			for _, key := range []string{"database_bytes", "storageSize"} {
				if n, ok := check.Stats[key]; ok {
					sourceBytes = &n
					break
				}
			}
		}
	}
	slices.SortStableFunc(timeline, func(a, b opsTimelineEntry) int { return strings.Compare(b.When, a.When) })
	services, err := s.listOpsServices(ctx)
	if err != nil {
		return nil, err
	}
	return record{"team": team, "storage_bytes": storage, "backup_bytes": backups, "connection_samples": sessions, "source_bytes": sourceBytes,
		"provider_attempts": calls, "estimated_cents": est, "max_bytes": ceiling, "budget_cents": budget, "call_cents": callCost,
		"idle_environments": idle, "alerts": alerts, "history": history, "timeline": timeline[:min(len(timeline), 100)],
		"services": services, "growth": growth}, nil
}

func (s *appState) opsCapacityHistory(ctx context.Context, scope string) ([]record, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT day,storage,backups FROM ops_capacity WHERE scope=? ORDER BY day DESC LIMIT 30", scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []record{}
	for rows.Next() {
		var day string
		var storage, backups int64
		if err := rows.Scan(&day, &storage, &backups); err != nil {
			return nil, err
		}
		out = append(out, record{"day": day, "storage": storage, "backups": backups})
	}
	return out, rows.Err()
}

func (s *appState) operationsHistory(ctx context.Context, scope, team string) ([]record, []opsTimelineEntry, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,commit_ref,summary,status,created FROM ops_review WHERE scope=? ORDER BY created DESC,rowid DESC LIMIT 50", scope)
	if err != nil {
		return nil, nil, err
	}
	history, timeline := []record{}, []opsTimelineEntry{}
	for rows.Next() {
		var id, ref, data, status, when string
		if err := rows.Scan(&id, &ref, &data, &status, &when); err != nil {
			rows.Close()
			return nil, nil, err
		}
		when = strings.Replace(when, " ", "T", 1) + "Z"
		history = append(history, record{"id": id, "commit": ref, "review": json.RawMessage(data), "status": status, "when": when})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, nil, err
	}
	events, err := s.db.QueryContext(ctx, `SELECT event,detail,outcome,created FROM ai_audit WHERE scope=? AND
		(event LIKE 'migration.%' OR event LIKE 'credential.%' OR event='developer.action' OR event='operations.policy')
		ORDER BY id DESC LIMIT 50`, scope)
	if err != nil {
		return nil, nil, err
	}
	defer events.Close()
	for events.Next() {
		var event, detail, outcome string
		var created int64
		if err := events.Scan(&event, &detail, &outcome, &created); err != nil {
			return nil, nil, err
		}
		timeline = append(timeline, opsTimelineEntry{When: time.Unix(created, 0).UTC().Format(time.RFC3339), Kind: event, Detail: detail + " · " + outcome, Team: team})
	}
	return history, timeline, events.Err()
}

func serviceDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *appState) manageOpsService(ctx context.Context, input operationsRequest) (record, error) {
	scope := agentDataScope(ctx)
	if input.Confirm != strings.ToUpper(input.Action) {
		return nil, errors.New("confirm the credential operation")
	}
	now := time.Now().Unix()
	expires := now + 3600
	token := "dbalab_" + rand.Text() + rand.Text()
	digest := serviceDigest(token)
	id := input.ID
	switch input.Action {
	case "issue":
		if _, _, err := s.devEnvironment(ctx, input.Environment); err != nil {
			return nil, err
		}
		name, app := strings.TrimSpace(input.Name), strings.TrimSpace(input.DependentApp)
		if name == "" || app == "" || len(name) > 80 || len(app) > 100 {
			return nil, errors.New("enter a service account name and dependent application")
		}
		id = rand.Text()
		result, err := s.db.ExecContext(ctx, `INSERT INTO ops_service
			SELECT ?,?,?,?,?,?,?,? WHERE (SELECT COUNT(*) FROM ops_service WHERE scope=?)<50`,
			id, scope, input.Environment, name, app, digest, expires, now, scope)
		if err != nil {
			return nil, err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return nil, errors.New("service account limit reached")
		}
	case "rotate", "revoke":
		var env, previous string
		if err := s.db.QueryRowContext(ctx, "SELECT env,token_hash FROM ops_service WHERE scope=? AND id=?", scope, id).Scan(&env, &previous); err != nil {
			return nil, errors.New("service account is unavailable")
		}
		if input.Action == "rotate" {
			if _, _, err := s.devEnvironment(ctx, env); err != nil {
				return nil, err
			}
		} else {
			token = ""
			expires = 0
			digest = serviceDigest(rand.Text())
		}
		result, err := s.db.ExecContext(ctx, `UPDATE ops_service SET token_hash=?,expires=?,rotated=?
			WHERE scope=? AND id=? AND token_hash=?`, digest, expires, now, scope, id, previous)
		if err != nil {
			return nil, err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return nil, errors.New("credential changed; refresh before retrying")
		}
	}
	logAIEvent(ctx, "credential."+input.Action, id, "success")
	return record{"id": id, "token": token, "expires": expires}, nil
}

func (s *appState) listOpsServices(ctx context.Context) ([]record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.id,a.env,a.name,a.dependent_app,a.expires,a.rotated,
		EXISTS(SELECT 1 FROM dev_env d WHERE d.id=a.env AND d.scope=a.scope AND d.expires>unixepoch())
		FROM ops_service a WHERE a.scope=? ORDER BY a.rotated DESC,a.name`, agentDataScope(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []record{}
	for rows.Next() {
		var id, env, name, app string
		var expires, rotated int64
		var available bool
		if err := rows.Scan(&id, &env, &name, &app, &expires, &rotated, &available); err != nil {
			return nil, err
		}
		items = append(items, record{"id": id, "environment": env, "name": name, "application": app, "expires": expires, "rotated": rotated, "available": available})
	}
	return items, rows.Err()
}

func (s *appState) serviceRows(ctx context.Context, token string) ([]devTask, error) {
	if !strings.HasPrefix(token, "dbalab_") || len(token) > 120 {
		return nil, errors.New("invalid service credential")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.project,t.title,t.status,t.due FROM ops_service a
		JOIN dev_env e ON e.id=a.env AND e.scope=a.scope LEFT JOIN dev_task t ON t.env=e.id
		WHERE a.token_hash=? AND a.expires>unixepoch() AND e.expires>unixepoch() ORDER BY t.id`, serviceDigest(token))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []devTask{}
	valid := false
	for rows.Next() {
		valid = true
		var id, project sql.NullInt64
		var title, status, due sql.NullString
		if err := rows.Scan(&id, &project, &title, &status, &due); err != nil {
			return nil, err
		}
		if id.Valid {
			items = append(items, devTask{ID: int(id.Int64), Project: int(project.Int64), Title: title.String, Status: status.String, Due: due.String})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !valid {
		return nil, errors.New("invalid or expired service credential")
	}
	return items, nil
}
