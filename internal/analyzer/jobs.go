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
	"log"
	"os"
	"path/filepath"
	"time"
)

const analysisPromptVersion = "schema-analysis-v1"

type job struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"`
	Status    string        `json:"status"`
	Snapshot  string        `json:"snapshot_id,omitempty"`
	Workspace string        `json:"workspace_id,omitempty"`
	Config    aiConfig      `json:"model_config,omitempty"`
	Progress  analysisEvent `json:"progress"`
	Error     string        `json:"error,omitempty"`
}

func contentID(parts ...string) string {
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *appState) getJob(ctx context.Context, id string) (job, error) {
	var entry job
	var data []byte
	var status string
	err := s.db.QueryRowContext(ctx, "SELECT payload,status FROM jobs WHERE id=?", id).Scan(&data, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return entry, errors.New("job not found")
	}
	if err != nil {
		return entry, err
	}
	err = json.Unmarshal(data, &entry)
	if scope, ok := ctx.Value(workspaceScopeKey{}).(workspaceScope); ok && entry.Workspace != scope.id {
		return job{}, errors.New("job not found")
	}
	entry.Status = status
	return entry, err
}

func (s *appState) saveJob(ctx context.Context, entry job, expected string) error {
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, "UPDATE jobs SET status=?,updated=?,payload=? WHERE id=? AND status=?",
		entry.Status, time.Now().Unix(), data, entry.ID, expected)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("job status changed")
	}
	return nil
}

func (s *appState) enqueue(ctx context.Context, entry job) error {
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO jobs(id,kind,status,updated,payload)
		SELECT ?,?,?,?,? WHERE (SELECT COUNT(*) FROM jobs WHERE status IN ('queued','running')) < 16`,
		entry.ID, entry.Kind, entry.Status, time.Now().Unix(), data)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return errors.New("the background job queue is full")
	}
	return nil
}

func (s *appState) startAnalysis(ctx context.Context, snapshot string) (job, error) {
	if _, err := s.catalogMeta(ctx, snapshot); err != nil {
		return job{}, err
	}
	config, _, err := selectedCredentialsFor(ctx)
	if err != nil {
		return job{}, err
	}
	config = analysisAIConfig(config)
	id := contentID(snapshot, config.Provider, config.Model, analysisPromptVersion)
	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.getJob(ctx, id)
	if err == nil {
		switch old.Status {
		case "done":
			metrics.aiCheckpointHits.Add(1)
			return old, nil
		case "queued", "running":
			return old, nil
		case "failed", "canceled":
			previous := old.Status
			old.Status, old.Error = "queued", ""
			if err := s.saveJob(ctx, old, previous); err != nil {
				return job{}, err
			}
			metrics.jobRetries.Add(1)
			return old, nil
		}
	}
	entry := job{ID: id, Kind: "analysis", Status: "queued", Snapshot: snapshot, Config: config, Workspace: currentWorkspace(ctx).id}
	return entry, s.enqueue(ctx, entry)
}

func (s *appState) startExport(ctx context.Context, input reportInput) (job, error) {
	if _, err := previewReportCommand(input); err != nil {
		return job{}, err
	}
	var random [24]byte
	if _, err := rand.Read(random[:]); err != nil {
		return job{}, err
	}
	entry := job{ID: hex.EncodeToString(random[:]), Kind: "export", Status: "queued", Workspace: currentWorkspace(ctx).id}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.pruneExports(ctx); err != nil {
		return job{}, err
	}
	if err := s.enqueue(ctx, entry); err != nil {
		return job{}, err
	}
	// Connection settings are ephemeral. Only the job status is stored on disk.
	s.exports[entry.ID] = input
	return entry, nil
}

func (s *appState) recoverJobs() error {
	ctx := context.Background()
	rows, err := s.db.Query("SELECT id FROM jobs WHERE kind='export' AND status IN ('queued','running')")
	if err != nil {
		return err
	}
	var interrupted []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		interrupted = append(interrupted, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range interrupted {
		entry, err := s.getJob(ctx, id)
		if err != nil {
			return err
		}
		prior := entry.Status
		entry.Status, entry.Error = "failed", "the app restarted; reconnect and request the export again"
		if err := s.saveJob(ctx, entry, prior); err != nil {
			return err
		}
		_ = os.Remove(s.workbookPath(id) + ".partial")
		_ = os.Remove(s.workbookPath(id))
	}
	result, err := s.db.Exec("UPDATE jobs SET status='queued' WHERE kind='analysis' AND status='running'")
	if err == nil {
		if n, countErr := result.RowsAffected(); countErr == nil {
			metrics.jobRetries.Add(n)
		}
	}
	if err != nil {
		return err
	}
	return s.pruneExports(ctx)
}

func (s *appState) pruneExports(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM jobs
		WHERE kind='export' AND status IN ('done','failed','canceled')
		ORDER BY updated DESC,id DESC`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for i, id := range ids {
		var updated int64
		if err := s.db.QueryRowContext(ctx, "SELECT updated FROM jobs WHERE id=?", id).Scan(&updated); err != nil {
			return err
		}
		if i < 20 && updated >= time.Now().Add(-24*time.Hour).Unix() {
			continue
		}
		if err := os.Remove(s.workbookPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if _, err := s.db.ExecContext(ctx, "DELETE FROM jobs WHERE id=?", id); err != nil {
			return err
		}
	}
	return nil
}

func (s *appState) cancelJob(ctx context.Context, id string) (job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, err := s.getJob(ctx, id)
	if err != nil || (entry.Status != "queued" && entry.Status != "running") {
		return entry, err
	}
	previous := entry.Status
	entry.Status = "canceled"
	if err := s.saveJob(ctx, entry, previous); err != nil {
		return entry, err
	}
	if cancel := s.active[id]; cancel != nil {
		cancel()
	}
	delete(s.exports, id)
	return entry, nil
}

func (s *appState) runNextJob(parent context.Context, kind string) {
	s.mu.Lock()
	var id string
	err := s.db.QueryRowContext(parent, "SELECT id FROM jobs WHERE kind=? AND status='queued' ORDER BY updated,id LIMIT 1", kind).Scan(&id)
	if err != nil {
		s.mu.Unlock()
		return
	}
	entry, err := s.getJob(parent, id)
	if err != nil {
		s.mu.Unlock()
		return
	}
	entry.Status = "running"
	if err := s.saveJob(parent, entry, "queued"); err != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.active[id] = cancel
	input := s.exports[id]
	delete(s.exports, id)
	s.mu.Unlock()

	if kind == "analysis" {
		err = s.runAnalysisJob(ctx, &entry, generateWith)
	} else {
		err = s.runExportJob(ctx, &entry, input)
	}
	cancel()
	sampleMemory()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, id)
	current, readErr := s.getJob(context.Background(), id)
	if readErr != nil || current.Status != "running" {
		if kind == "export" {
			_ = os.Remove(s.workbookPath(id))
		}
		return
	}
	if parent.Err() != nil && kind == "analysis" {
		return
	}
	entry.Status = "done"
	if err != nil {
		entry.Status, entry.Error = "failed", err.Error()
	}
	if err := s.saveJob(context.Background(), entry, "running"); err != nil {
		log.Print("could not persist background job status")
	}
}

func (s *appState) runAnalysisJob(ctx context.Context, entry *job, generate func(context.Context, aiConfig, string, []message) (string, error)) error {
	c, err := s.loadCatalog(ctx, entry.Snapshot)
	if err != nil {
		return err
	}
	batches, err := analysisBatches(c)
	if err != nil {
		return err
	}
	key := ""
	if entry.Config.Provider != "ollama" {
		key, err = readCredential(workspaceCredential(entry.Workspace, entry.Config.Provider))
		if err != nil || key == "" {
			return errors.New("the saved AI provider credential is unavailable")
		}
	}
	emit := func(progress analysisEvent) error {
		if progress.Phase == "review" && (entry.Progress.Phase == "synthesis" || entry.Progress.Completed > progress.Completed) {
			return nil
		}
		entry.Progress = progress
		return s.saveJob(ctx, *entry, "running")
	}
	if err := emit(analysisEvent{Phase: "review", Total: len(batches)}); err != nil {
		return err
	}
	ask := func(ctx context.Context, messages []message) (string, error) {
		raw, _ := json.Marshal(messages)
		id := contentID(string(raw))
		var answer string
		err := s.db.QueryRowContext(ctx, "SELECT answer FROM job_checkpoints WHERE job=? AND prompt=?", entry.ID, id).Scan(&answer)
		if err == nil {
			metrics.aiCheckpointHits.Add(1)
			return answer, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		for attempt := 0; attempt < 2; attempt++ {
			answer, err = generate(ctx, entry.Config, key, messages)
			if err == nil {
				break
			}
			var providerErr *providerFailure
			if !errors.As(err, &providerErr) || !providerErr.retry || attempt == 1 {
				return "", err
			}
			metrics.jobRetries.Add(1)
			timer := time.NewTimer(time.Duration(attempt+1) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "", ctx.Err()
			case <-timer.C:
			}
		}
		_, err = s.db.ExecContext(ctx, "INSERT OR REPLACE INTO job_checkpoints(job,prompt,answer) VALUES(?,?,?)", entry.ID, id, answer)
		return answer, err
	}
	report, err := analyze(ctx, c, batches, ask, emit)
	if err != nil {
		return err
	}
	entry.Progress = analysisEvent{Phase: "done", Total: len(batches), Objects: len(c.Objects), Report: report}
	return nil
}

func (s *appState) workbookPath(id string) string {
	return filepath.Join(s.dir, fmt.Sprintf("report-%s.xlsx", id))
}
