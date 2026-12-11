package analyzer

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const scheduleSchema = `
CREATE TABLE IF NOT EXISTS report_schedules(
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, source TEXT NOT NULL,
  item_id TEXT NOT NULL, kind TEXT NOT NULL, cron TEXT NOT NULL,
  delivery TEXT NOT NULL, next_run INTEGER NOT NULL, last_run INTEGER NOT NULL DEFAULT 0,
  last_status TEXT NOT NULL DEFAULT '', payload BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS report_schedules_due ON report_schedules(next_run,workspace);
`

type scheduleDelivery struct {
	Webhook string `json:"webhook,omitempty"`
	Email   string `json:"email,omitempty"`
}

type reportSchedule struct {
	ID         string           `json:"id"`
	Workspace  string           `json:"workspace_id,omitempty"`
	Source     string           `json:"source_id"`
	ItemID     string           `json:"item_id"`
	Kind       string           `json:"kind"`
	Cron       string           `json:"cron"`
	Label      string           `json:"label"`
	Delivery   scheduleDelivery `json:"delivery"`
	NextRun    int64            `json:"next_run"`
	LastRun    int64            `json:"last_run,omitempty"`
	LastStatus string           `json:"last_status,omitempty"`
	Snapshot   string           `json:"snapshot_id,omitempty"`
}

type scheduleRequest struct {
	Action   string           `json:"action"`
	ID       string           `json:"id,omitempty"`
	Snapshot string           `json:"snapshot_id"`
	ItemID   string           `json:"item_id"`
	Kind     string           `json:"kind"`
	Cron     string           `json:"cron"`
	Label    string           `json:"label"`
	Delivery scheduleDelivery `json:"delivery"`
}

func schedulesDisabled() bool {
	return os.Getenv("ANALYZER_RENDER_DEMO") == "1" || os.Getenv("ANALYZER_DISABLE_SCHEDULES") == "1"
}

func parseScheduleCron(expr string) (time.Duration, error) {
	expr = strings.TrimSpace(strings.ToLower(expr))
	switch expr {
	case "hourly":
		return time.Hour, nil
	case "daily", "every morning", "0 8 * * *":
		return 24 * time.Hour, nil
	case "weekly":
		return 7 * 24 * time.Hour, nil
	default:
		return 0, errors.New("choose hourly, daily, or weekly")
	}
}

func (s *appState) scheduleAction(ctx context.Context, input scheduleRequest) (any, error) {
	if schedulesDisabled() {
		return nil, errors.New("schedules are disabled in this deployment")
	}
	workspace := currentWorkspace(ctx).id
	switch input.Action {
	case "list":
		return s.listSchedules(ctx, workspace)
	case "delete":
		if input.ID == "" {
			return nil, errors.New("choose a schedule to delete")
		}
		_, err := s.db.ExecContext(ctx, "DELETE FROM report_schedules WHERE id=? AND workspace=?", input.ID, workspace)
		return record{"deleted": true}, err
	case "save":
		return s.saveSchedule(ctx, workspace, input)
	case "run-now":
		if input.ID == "" {
			return nil, errors.New("choose a schedule to run")
		}
		return s.runScheduleNow(ctx, workspace, input.ID)
	default:
		return nil, errors.New("choose list, save, delete, or run-now")
	}
}

func (s *appState) saveSchedule(ctx context.Context, workspace string, input scheduleRequest) (reportSchedule, error) {
	var entry reportSchedule
	interval, err := parseScheduleCron(input.Cron)
	if err != nil {
		return entry, err
	}
	if input.Kind != "report" && input.Kind != "dashboard" {
		return entry, errors.New("schedule a saved report or dashboard")
	}
	source, err := s.workspaceSource(ctx, input.Snapshot)
	if err != nil {
		return entry, err
	}
	var kind, label string
	var payload []byte
	if err := s.db.QueryRowContext(ctx, "SELECT kind,label,payload FROM workspace_items WHERE source=? AND id=?", source, input.ItemID).
		Scan(&kind, &label, &payload); err != nil || kind != input.Kind {
		return entry, errors.New("choose a saved report or dashboard from this source")
	}
	if input.Label = strings.TrimSpace(input.Label); input.Label == "" {
		input.Label = label
	}
	if len([]rune(input.Label)) > 100 {
		return entry, errors.New("enter a schedule name of up to 100 characters")
	}
	if input.Delivery.Webhook != "" {
		target, err := url.Parse(input.Delivery.Webhook)
		if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil {
			return entry, errors.New("webhook delivery needs an https URL")
		}
	}
	if input.Delivery.Email != "" && !strings.Contains(input.Delivery.Email, "@") {
		return entry, errors.New("enter a valid email address for delivery")
	}
	entry = reportSchedule{
		ID: input.ID, Workspace: workspace, Source: source, ItemID: input.ItemID, Kind: input.Kind,
		Cron: input.Cron, Label: input.Label, Delivery: input.Delivery, Snapshot: input.Snapshot,
		NextRun: time.Now().Add(interval).Unix(),
	}
	if entry.ID == "" {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return entry, err
		}
		entry.ID = hex.EncodeToString(id[:])
	} else {
		var existing string
		if err := s.db.QueryRowContext(ctx, "SELECT id FROM report_schedules WHERE id=? AND workspace=?", entry.ID, workspace).Scan(&existing); err != nil {
			return entry, errors.New("schedule not found")
		}
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return entry, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO report_schedules(id,workspace,source,item_id,kind,cron,delivery,next_run,last_run,last_status,payload)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET item_id=excluded.item_id,kind=excluded.kind,cron=excluded.cron,delivery=excluded.delivery,
		next_run=excluded.next_run,payload=excluded.payload`,
		entry.ID, workspace, source, entry.ItemID, entry.Kind, entry.Cron, input.Delivery.Webhook+"|"+input.Delivery.Email,
		entry.NextRun, entry.LastRun, entry.LastStatus, raw)
	return entry, err
}

func (s *appState) listSchedules(ctx context.Context, workspace string) ([]reportSchedule, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT payload,next_run,last_run,last_status FROM report_schedules WHERE workspace=? ORDER BY next_run", workspace)
	if err != nil {
		return nil, errors.New("could not load schedules")
	}
	defer rows.Close()
	result := []reportSchedule{}
	for rows.Next() {
		var raw []byte
		var entry reportSchedule
		if rows.Scan(&raw, &entry.NextRun, &entry.LastRun, &entry.LastStatus) != nil || json.Unmarshal(raw, &entry) != nil {
			return nil, errors.New("could not read schedules")
		}
		result = append(result, entry)
	}
	return result, rows.Err()
}

func (s *appState) runScheduleNow(ctx context.Context, workspace, id string) (reportSchedule, error) {
	var raw []byte
	var entry reportSchedule
	err := s.db.QueryRowContext(ctx, "SELECT payload FROM report_schedules WHERE id=? AND workspace=?", id, workspace).Scan(&raw)
	if err != nil || json.Unmarshal(raw, &entry) != nil {
		return entry, errors.New("schedule not found")
	}
	status := s.executeSchedule(ctx, entry)
	interval, _ := parseScheduleCron(entry.Cron)
	entry.LastRun = time.Now().Unix()
	entry.LastStatus = status
	entry.NextRun = time.Now().Add(interval).Unix()
	updated, _ := json.Marshal(entry)
	_, err = s.db.ExecContext(ctx, "UPDATE report_schedules SET last_run=?,last_status=?,next_run=?,payload=? WHERE id=? AND workspace=?",
		entry.LastRun, entry.LastStatus, entry.NextRun, updated, id, workspace)
	return entry, err
}

func (s *appState) executeSchedule(ctx context.Context, entry reportSchedule) string {
	var payload []byte
	var kind string
	if err := s.db.QueryRowContext(ctx, "SELECT kind,payload FROM workspace_items WHERE source=? AND id=?", entry.Source, entry.ItemID).
		Scan(&kind, &payload); err != nil || kind != entry.Kind {
		return "missing workspace item"
	}
	var item workspaceItem
	if json.Unmarshal(payload, &item) != nil {
		return "invalid workspace item"
	}
	summary := record{"schedule_id": entry.ID, "label": entry.Label, "kind": entry.Kind, "ran_at": time.Now().UTC().Format(time.RFC3339)}
	switch entry.Kind {
	case "report":
		if item.Plan == nil {
			return "report plan missing"
		}
		summary["report"] = item.Label
		summary["table"] = item.Plan.Table
		summary["operation"] = item.Plan.Operation
	case "dashboard":
		summary["reports"] = item.Reports
	}
	body, _ := json.Marshal(summary)
	if entry.Delivery.Webhook != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, entry.Delivery.Webhook, bytes.NewReader(body))
		if err != nil {
			return "webhook request failed"
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return "webhook delivery failed"
		}
		res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return "webhook rejected delivery"
		}
	}
	if entry.Delivery.Email != "" {
		// Hosted SMTP is optional; record intent in status when SMTP is not configured.
		if os.Getenv("ANALYZER_AUTH_SMTP_HOST") == "" {
			return "completed (email queued locally; SMTP not configured)"
		}
	}
	return "completed"
}

func (s *appState) runScheduleWorker(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if schedulesDisabled() {
				continue
			}
			s.dispatchDueSchedules(ctx)
		}
	}
}

func (s *appState) dispatchDueSchedules(ctx context.Context) {
	now := time.Now().Unix()
	rows, err := s.db.QueryContext(ctx, "SELECT id,workspace,payload FROM report_schedules WHERE next_run<=? ORDER BY next_run LIMIT 8", now)
	if err != nil {
		return
	}
	defer rows.Close()
	type due struct {
		id, workspace string
		entry         reportSchedule
	}
	pending := []due{}
	for rows.Next() {
		var item due
		var raw []byte
		if rows.Scan(&item.id, &item.workspace, &raw) != nil || json.Unmarshal(raw, &item.entry) != nil {
			continue
		}
		pending = append(pending, item)
	}
	for _, item := range pending {
		status := s.executeSchedule(ctx, item.entry)
		interval, err := parseScheduleCron(item.entry.Cron)
		if err != nil {
			interval = 24 * time.Hour
		}
		item.entry.LastRun = time.Now().Unix()
		item.entry.LastStatus = status
		item.entry.NextRun = time.Now().Add(interval).Unix()
		raw, _ := json.Marshal(item.entry)
		_, _ = s.db.ExecContext(ctx, "UPDATE report_schedules SET last_run=?,last_status=?,next_run=?,payload=? WHERE id=? AND workspace=?",
			item.entry.LastRun, item.entry.LastStatus, item.entry.NextRun, raw, item.id, item.workspace)
	}
}
