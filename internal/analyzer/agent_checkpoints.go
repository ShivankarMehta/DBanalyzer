package analyzer

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"
)

const checkpointSchema = `
CREATE TABLE IF NOT EXISTS agent_run(
  id TEXT PRIMARY KEY,owner TEXT NOT NULL,workspace TEXT NOT NULL,title TEXT NOT NULL,
  latest INTEGER NOT NULL DEFAULT 0,updated INTEGER NOT NULL,expires INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS agent_run_owner ON agent_run(owner,expires);
CREATE TABLE IF NOT EXISTS agent_checkpoint(
  run TEXT NOT NULL REFERENCES agent_run(id) ON DELETE CASCADE,step INTEGER NOT NULL,
  payload TEXT NOT NULL,PRIMARY KEY(run,step));
CREATE TABLE IF NOT EXISTS agent_handoff(
  id TEXT PRIMARY KEY,workspace TEXT NOT NULL,run TEXT NOT NULL,step INTEGER NOT NULL,title TEXT NOT NULL,
  payload TEXT NOT NULL,status TEXT NOT NULL,created INTEGER NOT NULL,expires INTEGER NOT NULL,
  UNIQUE(workspace,run,step));
CREATE INDEX IF NOT EXISTS agent_handoff_workspace ON agent_handoff(workspace,expires);`

type agentFigure struct {
	Label    string   `json:"label"`
	Value    *float64 `json:"value"`
	Unit     string   `json:"unit,omitempty"`
	Evidence string   `json:"evidence"`
}

type agentCheckpoint struct {
	Summary string        `json:"summary"`
	Next    string        `json:"next,omitempty"`
	Figures []agentFigure `json:"figures,omitempty"`
}

type checkpointRequest struct {
	Action     string          `json:"action"`
	ID         string          `json:"id"`
	Run        string          `json:"run_id"`
	Title      string          `json:"title"`
	Step       int             `json:"step"`
	Checkpoint agentCheckpoint `json:"checkpoint"`
}

func handoffScope(ctx context.Context) string {
	return contentID("assistant-handoff", currentWorkspace(ctx).id)
}

func safeCheckpoint(data agentCheckpoint) (agentCheckpoint, error) {
	data.Summary, data.Next = strings.TrimSpace(data.Summary), strings.TrimSpace(data.Next)
	if data.Summary == "" || len(data.Summary) > 1200 || len(data.Next) > 400 || len(data.Figures) > 12 {
		return data, errors.New("enter a summary up to 1,200 bytes, a next step up to 400 bytes, and up to 12 figures")
	}
	data.Summary, data.Next = maskPII(data.Summary), maskPII(data.Next)
	data.Figures = append([]agentFigure(nil), data.Figures...)
	for i, figure := range data.Figures {
		figure.Label = strings.TrimSpace(figure.Label)
		figure.Evidence = strings.TrimSpace(figure.Evidence)
		if figure.Label == "" || len(figure.Label) > 80 || len(figure.Unit) > 24 || figure.Evidence == "" ||
			len(figure.Evidence) > 240 || figure.Value == nil || math.IsInf(*figure.Value, 0) || math.IsNaN(*figure.Value) {
			return data, errors.New("each figure needs a short label, finite number and evidence reference")
		}
		figure.Label, figure.Unit, figure.Evidence = maskPII(figure.Label), maskPII(figure.Unit), maskPII(figure.Evidence)
		data.Figures[i] = figure
	}
	return data, nil
}

func (s *appState) agentCheckpointAction(ctx context.Context, input checkpointRequest, human bool) (any, error) {
	owner, workspace := agentDataScope(ctx), handoffScope(ctx)
	switch input.Action {
	case "start":
		title := strings.TrimSpace(input.Title)
		if title == "" || len(title) > 100 {
			return nil, errors.New("enter a short run title")
		}
		id := rand.Text()
		res, err := s.db.ExecContext(ctx, `INSERT INTO agent_run(id,owner,workspace,title,updated,expires)
			SELECT ?,?,?,?,unixepoch(),unixepoch()+604800 WHERE
			(SELECT COUNT(*) FROM agent_run WHERE owner=? AND expires>unixepoch())<40`, id, owner, workspace, maskPII(title), owner)
		if err != nil {
			return nil, err
		}
		if rows, _ := res.RowsAffected(); rows != 1 {
			return nil, errors.New("active checkpoint run limit reached")
		}
		return record{"run_id": id, "step": 0, "ttl_hours": 168}, nil
	case "checkpoint":
		return s.writeCheckpoint(ctx, input)
	case "resume":
		return s.resumeCheckpoint(ctx, input.Run)
	case "submit":
		id := rand.Text()
		res, err := s.db.ExecContext(ctx, `INSERT INTO agent_handoff
			SELECT ?,r.workspace,r.id,c.step,r.title,c.payload,'pending',unixepoch(),unixepoch()+2592000
			FROM agent_run r JOIN agent_checkpoint c ON c.run=r.id
			WHERE r.id=? AND r.owner=? AND r.expires>unixepoch() AND c.step=r.latest AND c.step=?
			AND (SELECT COUNT(*) FROM agent_handoff WHERE workspace=? AND expires>unixepoch())<100
			ON CONFLICT(workspace,run,step) DO NOTHING`, id, input.Run, owner, input.Step, workspace)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			var existing string
			if err := s.db.QueryRowContext(ctx, `SELECT h.id FROM agent_handoff h JOIN agent_run r ON r.id=h.run
				WHERE h.workspace=? AND h.run=? AND h.step=? AND r.owner=? AND h.expires>unixepoch()`, workspace, input.Run, input.Step, owner).Scan(&existing); err == nil {
				return record{"id": existing, "status": "already submitted"}, nil
			}
			return nil, errors.New("submit the latest checkpoint from your active run, within the workspace limit")
		}
		return record{"id": id, "status": "pending"}, nil
	case "handoffs", "read_handoff":
		return s.listHandoffs(ctx, input.ID, human)
	case "runs":
		if !human {
			return nil, errors.New("use the run ID to resume a checkpoint")
		}
		return s.listCheckpointRuns(ctx)
	case "verify", "revoke", "reject":
		if !human {
			return nil, errors.New("handoff review requires a workspace reviewer")
		}
		previous, next := "pending", "verified"
		if input.Action == "revoke" {
			previous, next = "verified", "revoked"
		}
		if input.Action == "reject" {
			next = "rejected"
		}
		res, err := s.db.ExecContext(ctx, "UPDATE agent_handoff SET status=? WHERE id=? AND workspace=? AND status=? AND expires>unixepoch()",
			next, input.ID, workspace, previous)
		if err != nil {
			return nil, err
		}
		if count, _ := res.RowsAffected(); count != 1 {
			return nil, errors.New("handoff has expired or changed")
		}
		logAIEvent(ctx, "agent.handoff", input.ID, next)
		return record{"id": input.ID, "status": next}, nil
	}
	return nil, errors.New("unknown checkpoint operation")
}

func (s *appState) writeCheckpoint(ctx context.Context, input checkpointRequest) (record, error) {
	if input.Step < 1 || input.Step > 1000 {
		return nil, errors.New("use sequential steps from 1 to 1,000")
	}
	data, err := safeCheckpoint(input.Checkpoint)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var latest int
	err = tx.QueryRowContext(ctx, "SELECT latest FROM agent_run WHERE id=? AND owner=? AND expires>unixepoch()", input.Run, agentDataScope(ctx)).Scan(&latest)
	if err != nil {
		return nil, errors.New("checkpoint run is unavailable or expired")
	}
	if input.Step == latest {
		var prior string
		if err := tx.QueryRowContext(ctx, "SELECT payload FROM agent_checkpoint WHERE run=? AND step=?", input.Run, latest).Scan(&prior); err == nil && prior == string(raw) {
			return record{"run_id": input.Run, "step": latest, "reused": true}, nil
		}
	}
	if input.Step != latest+1 {
		return nil, errors.New("checkpoint is stale; resume the run before saving the next step")
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO agent_checkpoint VALUES(?,?,?)", input.Run, input.Step, string(raw)); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE agent_run SET latest=?,updated=unixepoch(),expires=unixepoch()+604800 WHERE id=?", input.Step, input.Run); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM agent_checkpoint WHERE run=? AND step<=?", input.Run, input.Step-20); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return record{"run_id": input.Run, "step": input.Step, "ttl_hours": 168}, nil
}

func (s *appState) resumeCheckpoint(ctx context.Context, id string) (record, error) {
	var title, raw string
	var step, expires int64
	err := s.db.QueryRowContext(ctx, `SELECT r.title,r.latest,r.expires,COALESCE(c.payload,'null')
		FROM agent_run r LEFT JOIN agent_checkpoint c ON c.run=r.id AND c.step=r.latest
		WHERE r.id=? AND r.owner=? AND r.expires>unixepoch()`, id, agentDataScope(ctx)).Scan(&title, &step, &expires, &raw)
	if err != nil {
		return nil, errors.New("checkpoint run is unavailable or expired")
	}
	return record{"run_id": id, "title": title, "step": step, "expires": expires, "checkpoint": json.RawMessage(raw)}, nil
}

func (s *appState) listCheckpointRuns(ctx context.Context) ([]record, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,title,latest,expires FROM agent_run WHERE owner=? AND expires>unixepoch() ORDER BY updated DESC LIMIT 40", agentDataScope(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []record{}
	for rows.Next() {
		var id, title string
		var step, expires int64
		if err := rows.Scan(&id, &title, &step, &expires); err != nil {
			return nil, err
		}
		items = append(items, record{"run_id": id, "title": title, "step": step, "expires": expires})
	}
	return items, rows.Err()
}

func (s *appState) listHandoffs(ctx context.Context, id string, human bool) ([]record, error) {
	query := `SELECT id,title,step,status,expires,payload FROM agent_handoff WHERE workspace=? AND expires>unixepoch()
		AND (status='verified' OR ?) AND (?='' OR id=?) ORDER BY created DESC LIMIT 30`
	rows, err := s.db.QueryContext(ctx, query, handoffScope(ctx), human, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []record{}
	for rows.Next() {
		var item, title, status, raw string
		var step, expires int64
		if err := rows.Scan(&item, &title, &step, &status, &expires, &raw); err != nil {
			return nil, err
		}
		entry := record{"id": item, "title": title, "step": step, "status": status, "expires": expires}
		if id != "" || human {
			entry["checkpoint"] = json.RawMessage(raw)
		}
		items = append(items, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if id != "" && len(items) == 0 {
		return nil, errors.New("verified handoff is unavailable")
	}
	return items, nil
}

func (s *appState) purgeAgentCheckpoints(ctx context.Context) error {
	now := time.Now().Unix()
	if _, err := s.db.ExecContext(ctx, "DELETE FROM agent_run WHERE expires<=?", now); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM agent_handoff WHERE expires<=?", now)
	return err
}
