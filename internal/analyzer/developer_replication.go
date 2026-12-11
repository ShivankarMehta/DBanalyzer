package analyzer

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type devEvent struct {
	ID          int64           `json:"id"`
	Environment string          `json:"environment"`
	Action      string          `json:"action"`
	Task        json.RawMessage `json:"task"`
	Created     int64           `json:"created"`
}

func (s *appState) replicateDevEvents(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT e.id,e.env,e.action,e.payload FROM dev_event e JOIN dev_env d ON d.id=e.env
		WHERE e.id>d.checkpoint AND d.expires>unixepoch() ORDER BY e.id LIMIT 100`)
	if err != nil {
		return err
	}
	events := []devEvent{}
	for rows.Next() {
		var event devEvent
		var data string
		if err = rows.Scan(&event.ID, &event.Environment, &event.Action, &data); err != nil {
			rows.Close()
			return err
		}
		event.Task = json.RawMessage(data)
		events = append(events, event)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, event := range events {
		var t devTask
		if err = json.Unmarshal(event.Task, &t); err != nil {
			return err
		}
		if event.Action == "delete" {
			_, err = tx.ExecContext(ctx, "DELETE FROM dev_replica WHERE env=? AND id=?", event.Environment, t.ID)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO dev_replica VALUES(?,?,?,?,?,?) ON CONFLICT(env,id)
				DO UPDATE SET project=excluded.project,title=excluded.title,status=excluded.status,due=excluded.due`, event.Environment, t.ID, t.Project, t.Title, t.Status, t.Due)
		}
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE dev_env SET checkpoint=? WHERE id=?", event.ID, event.Environment); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *appState) devStatus(ctx context.Context, id string, spec devSpec, version int) (record, error) {
	items, err := s.devTasks(ctx, id)
	if err != nil {
		return nil, err
	}
	var checkpoint, pending, lag, drift int64
	err = s.db.QueryRowContext(ctx, `SELECT checkpoint,
		(SELECT COUNT(*) FROM dev_event WHERE env=d.id AND id>d.checkpoint),
		COALESCE((SELECT MAX(unixepoch()-created) FROM dev_event WHERE env=d.id AND id>d.checkpoint),0),
		(SELECT COUNT(*) FROM (SELECT * FROM dev_task WHERE env=d.id EXCEPT SELECT * FROM dev_replica WHERE env=d.id))+
		(SELECT COUNT(*) FROM (SELECT * FROM dev_replica WHERE env=d.id EXCEPT SELECT * FROM dev_task WHERE env=d.id))
		FROM dev_env d WHERE d.id=? AND d.scope=? AND d.expires>unixepoch()`, id, agentDataScope(ctx)).Scan(&checkpoint, &pending, &lag, &drift)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,action,created,attempts,delivered FROM dev_event WHERE env=? ORDER BY id DESC LIMIT 20`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []record{}
	for rows.Next() {
		var eventID, created, attempts, delivered int64
		var action string
		if err := rows.Scan(&eventID, &action, &created, &attempts, &delivered); err != nil {
			return nil, err
		}
		events = append(events, record{"id": eventID, "action": action, "created": created, "attempts": attempts, "delivered": delivered != 0})
	}
	return record{"id": id, "spec": spec, "version": version, "tasks": items, "checkpoint": checkpoint, "pending": pending,
		"lag_seconds": lag, "mismatched_records": drift, "events": events}, rows.Err()
}

var devWebhookClient = &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (s *appState) dispatchDevWebhook(ctx context.Context) {
	endpoint, err := url.Parse(strings.TrimSpace(os.Getenv("ANALYZER_DEV_WEBHOOK_URL")))
	secret := os.Getenv("ANALYZER_DEV_WEBHOOK_SECRET")
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" || len(secret) < 24 {
		return
	}
	var event devEvent
	var data string
	var attempts int
	err = s.db.QueryRowContext(ctx, `SELECT e.id,e.env,e.action,e.payload,e.created,e.attempts FROM dev_event e JOIN dev_env d ON d.id=e.env
		  WHERE e.delivered=0 AND e.attempts<8 AND e.next_try<=unixepoch() AND d.expires>unixepoch()
		   AND NOT EXISTS (SELECT 1 FROM dev_event older WHERE older.env=e.env AND older.id<e.id AND older.delivered=0 AND older.attempts<8)
		  ORDER BY e.id LIMIT 1`).Scan(&event.ID, &event.Environment, &event.Action, &data, &event.Created, &attempts)
	if err != nil {
		return
	}
	var task devTask
	if json.Unmarshal([]byte(data), &task) != nil {
		return
	}
	// Webhooks carry only the event metadata and test row ID. Recipients can fetch authorized data separately.
	body, _ := json.Marshal(record{"id": event.ID, "environment": event.Environment, "action": event.Action, "row_id": task.ID, "created": event.Created})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return
	}
	signature := hmac.New(sha256.New, []byte(secret))
	_, _ = signature.Write(body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Analyzer-Signature", "sha256="+hex.EncodeToString(signature.Sum(nil)))
	response, err := devWebhookClient.Do(req)
	delivered := false
	if err == nil {
		response.Body.Close()
		delivered = response.StatusCode >= 200 && response.StatusCode < 300
	}
	_, _ = s.db.ExecContext(ctx, "UPDATE dev_event SET attempts=attempts+1,delivered=?,next_try=unixepoch()+? WHERE id=?", delivered, 5<<attempts, event.ID)
}

func (s *appState) runDeveloperWorker(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	expiry := time.NewTicker(time.Hour)
	defer expiry.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.replicateDevEvents(ctx); err == nil {
				s.dispatchDevWebhook(ctx)
			}
		case <-expiry.C:
			_, _ = s.db.ExecContext(ctx, "DELETE FROM dev_env WHERE expires<=unixepoch(); DELETE FROM dev_backup WHERE expires<=unixepoch()")
		}
	}
}
