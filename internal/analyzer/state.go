package analyzer

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type appState struct {
	db            *sql.DB
	dir           string
	mu            sync.Mutex
	exports       map[string]reportInput
	active        map[string]context.CancelFunc
	monitors      map[string]context.CancelFunc
	workerContext context.Context
}

func openAppState(dir string) (*appState, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(dir, "state.sqlite"))
	if err != nil {
		return nil, err
	}
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(developerSchema + operationsSchema + agentMigrationSchema + checkpointSchema + scheduleSchema + localDocumentSchema + nlAnalyticsSessionSchema + retrievalAISchema + autonomousOpsSchema + dataDBASchema + localPasswordSchema + `
		CREATE TABLE IF NOT EXISTS snapshots(id TEXT PRIMARY KEY,meta BLOB NOT NULL);
		CREATE TABLE IF NOT EXISTS bounded_samples(snapshot TEXT PRIMARY KEY, payload BLOB NOT NULL);
		CREATE TABLE IF NOT EXISTS nl_questions(
		  workspace TEXT NOT NULL, source TEXT NOT NULL, question TEXT NOT NULL,
		  objects TEXT NOT NULL, updated INTEGER NOT NULL,
		  PRIMARY KEY(workspace, source, question));
		CREATE TABLE IF NOT EXISTS workspace_databases(
		  workspace TEXT NOT NULL, source TEXT NOT NULL, label TEXT NOT NULL,
		  engine TEXT NOT NULL, connector_id TEXT NOT NULL, database_name TEXT NOT NULL,
		  snapshot TEXT NOT NULL, config BLOB NOT NULL, updated INTEGER NOT NULL,
		  PRIMARY KEY(workspace, source));
		CREATE TABLE IF NOT EXISTS local_profiles(id TEXT PRIMARY KEY,name TEXT NOT NULL COLLATE NOCASE UNIQUE);
		CREATE TABLE IF NOT EXISTS hosted_profile_settings(username TEXT PRIMARY KEY,display_name TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS hosted_email_accounts(email TEXT PRIMARY KEY,username TEXT NOT NULL UNIQUE,
		  workspace TEXT NOT NULL REFERENCES local_workspaces(id),kind TEXT NOT NULL,organization TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS hosted_email_links(email TEXT PRIMARY KEY,digest TEXT NOT NULL UNIQUE,issued INTEGER NOT NULL,
		  purpose TEXT NOT NULL,name TEXT NOT NULL,kind TEXT NOT NULL,organization TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS hosted_email_quota(hour INTEGER PRIMARY KEY,requests INTEGER NOT NULL);
		CREATE TABLE IF NOT EXISTS local_workspaces(
		  id TEXT PRIMARY KEY,name TEXT NOT NULL COLLATE NOCASE UNIQUE,owner TEXT NOT NULL REFERENCES local_profiles(id),
		  provider TEXT NOT NULL DEFAULT 'ollama',model TEXT NOT NULL DEFAULT '');
		CREATE TABLE IF NOT EXISTS workspace_ai_models(
		  workspace TEXT PRIMARY KEY,
		  query_model TEXT NOT NULL,analysis_model TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS connector_workspaces(
		  principal TEXT NOT NULL, parent TEXT NOT NULL, connector TEXT NOT NULL,
		  workspace TEXT NOT NULL UNIQUE REFERENCES local_workspaces(id),
		  PRIMARY KEY(principal,parent,connector));
		CREATE TABLE IF NOT EXISTS context_documents(
		  source TEXT NOT NULL,id TEXT NOT NULL,name TEXT NOT NULL,body TEXT NOT NULL,
		  created INTEGER NOT NULL DEFAULT (unixepoch()),PRIMARY KEY(source,id));
		CREATE TABLE IF NOT EXISTS assistant_memory(
		  scope TEXT NOT NULL,id TEXT NOT NULL,kind TEXT NOT NULL,title TEXT NOT NULL,body TEXT NOT NULL,
		  updated INTEGER NOT NULL,expires INTEGER NOT NULL,PRIMARY KEY(scope,id));
		CREATE INDEX IF NOT EXISTS assistant_memory_expiry ON assistant_memory(expires);
		CREATE TABLE IF NOT EXISTS ai_audit(
		  id INTEGER PRIMARY KEY,scope TEXT NOT NULL,event TEXT NOT NULL,detail TEXT NOT NULL,
		  outcome TEXT NOT NULL,created INTEGER NOT NULL);
		CREATE INDEX IF NOT EXISTS ai_audit_scope ON ai_audit(scope,id);
		CREATE TABLE IF NOT EXISTS catalog_objects(
			snapshot TEXT NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
			pos INTEGER NOT NULL,name TEXT NOT NULL,payload BLOB NOT NULL,PRIMARY KEY(snapshot,pos));
		CREATE INDEX IF NOT EXISTS catalog_object_names ON catalog_objects(snapshot,name);
		CREATE TABLE IF NOT EXISTS semantic_suggestions(snapshot TEXT NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
		  name TEXT NOT NULL,payload TEXT NOT NULL,PRIMARY KEY(snapshot,name));
		CREATE TABLE IF NOT EXISTS catalog_terms(
			snapshot TEXT NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
			term TEXT NOT NULL,pos INTEGER NOT NULL,weight INTEGER NOT NULL,PRIMARY KEY(snapshot,term,pos));
		CREATE TABLE IF NOT EXISTS catalog_edges(
			snapshot TEXT NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
			source INTEGER NOT NULL,target INTEGER NOT NULL,PRIMARY KEY(snapshot,source,target));
		CREATE TABLE IF NOT EXISTS jobs(
			id TEXT PRIMARY KEY,kind TEXT NOT NULL,status TEXT NOT NULL,
			updated INTEGER NOT NULL,payload BLOB NOT NULL);
		CREATE INDEX IF NOT EXISTS job_queue ON jobs(kind,status,updated);
		CREATE TABLE IF NOT EXISTS job_checkpoints(
			job TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
			prompt TEXT NOT NULL,answer TEXT NOT NULL,PRIMARY KEY(job,prompt));
		CREATE TABLE IF NOT EXISTS ai_budget(id INTEGER PRIMARY KEY CHECK(id=1),daily_limit INTEGER NOT NULL);
		INSERT OR IGNORE INTO ai_budget(id,daily_limit) VALUES(1,0);
		CREATE TABLE IF NOT EXISTS ai_cloud_usage(day TEXT PRIMARY KEY,calls INTEGER NOT NULL);
		CREATE TABLE IF NOT EXISTS source_versions(source TEXT NOT NULL,snapshot TEXT NOT NULL REFERENCES snapshots(id),
			created INTEGER NOT NULL,PRIMARY KEY(source,snapshot));
		CREATE INDEX IF NOT EXISTS source_versions_sort ON source_versions(source,created);
		CREATE TABLE IF NOT EXISTS workspace_items(source TEXT NOT NULL,id TEXT NOT NULL,kind TEXT NOT NULL,
			label TEXT NOT NULL,payload BLOB NOT NULL,PRIMARY KEY(source,id));
		CREATE TABLE IF NOT EXISTS health_history(id INTEGER PRIMARY KEY,source TEXT NOT NULL,checked INTEGER NOT NULL,payload BLOB NOT NULL);
		CREATE INDEX IF NOT EXISTS health_source_recent ON health_history(source,id DESC);
		CREATE TABLE IF NOT EXISTS health_policy(source TEXT PRIMARY KEY,latency_ms INTEGER NOT NULL,failures INTEGER NOT NULL);
		CREATE TABLE IF NOT EXISTS health_success(source TEXT PRIMARY KEY, checked TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS health_events(id INTEGER PRIMARY KEY, source TEXT NOT NULL, checked TEXT NOT NULL, message TEXT NOT NULL);
		CREATE INDEX IF NOT EXISTS health_event_source ON health_events(source,id DESC);
		CREATE TABLE IF NOT EXISTS transfer_runs(
			id TEXT PRIMARY KEY,workspace TEXT NOT NULL,started INTEGER NOT NULL,status TEXT NOT NULL,payload BLOB NOT NULL);
		CREATE INDEX IF NOT EXISTS transfer_history ON transfer_runs(workspace,started DESC);
		CREATE UNIQUE INDEX IF NOT EXISTS transfer_one_active ON transfer_runs(workspace) WHERE status='running';
	`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &appState{db: db, dir: dir, exports: map[string]reportInput{}, active: map[string]context.CancelFunc{}, monitors: map[string]context.CancelFunc{}, workerContext: context.Background()}, nil
}

func (s *appState) startWorkers(ctx context.Context) error {
	if err := s.recoverTransfers(); err != nil {
		return err
	}
	if err := s.recoverAgentMigrations(ctx); err != nil {
		return err
	}
	if err := s.recoverJobs(); err != nil {
		return err
	}
	go s.runDeveloperWorker(ctx)
	go s.runOpsAlertWorker(ctx)
	go s.runScheduleWorker(ctx)
	if err := s.purgeAgentMemory(ctx); err != nil {
		return err
	}
	if err := s.purgeAgentCheckpoints(ctx); err != nil {
		return err
	}
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = s.purgeAgentMemory(ctx)
				_ = s.purgeAgentCheckpoints(ctx)
			}
		}
	}()
	s.mu.Lock()
	s.workerContext = ctx
	s.mu.Unlock()
	for _, kind := range []string{"analysis", "export"} {
		go func() {
			ticker := time.NewTicker(750 * time.Millisecond)
			defer ticker.Stop()
			for {
				s.runNextJob(ctx, kind)
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sampleMemory()
			}
		}
	}()
	return nil
}
