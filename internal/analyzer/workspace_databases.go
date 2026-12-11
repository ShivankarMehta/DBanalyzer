package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

// savedDatabase is one database configured in a workspace.
type savedDatabase struct {
	Source      string `json:"source"`
	Label       string `json:"label"`
	Engine      string `json:"engine"`
	ConnectorID string `json:"connector_id,omitempty"`
	Database    string `json:"database,omitempty"`
	Snapshot    string `json:"snapshot_id"`
	Updated     int64  `json:"updated"`
}

// openedDatabase restores one saved database without removing the others.
type openedDatabase struct {
	savedDatabase
	Config connection `json:"config"`
}

func (s *appState) rememberWorkspaceDatabase(ctx context.Context, input inspection, c catalog) error {
	if s == nil || c.SourceID == "" || c.SnapshotID == "" {
		return nil
	}
	payload, err := json.Marshal(input.Config)
	if err != nil {
		return err
	}
	label := workspaceDatabaseLabel(input, c)
	databaseName := firstText(c.Database, input.Config.Database)
	_, err = s.db.ExecContext(ctx, `INSERT INTO workspace_databases(
		workspace, source, label, engine, connector_id, database_name, snapshot, config, updated)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(workspace, source) DO UPDATE SET
		label=excluded.label, engine=excluded.engine, connector_id=excluded.connector_id,
		database_name=excluded.database_name, snapshot=excluded.snapshot, config=excluded.config,
		updated=excluded.updated`,
		currentWorkspace(ctx).id, c.SourceID, label, input.Engine, input.ConnectorID, databaseName,
		c.SnapshotID, payload, time.Now().UnixMilli())
	return err
}

func (s *appState) listWorkspaceDatabases(ctx context.Context) ([]savedDatabase, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source, label, engine, connector_id, database_name, snapshot, updated
		FROM workspace_databases WHERE workspace=? ORDER BY updated DESC, label`, currentWorkspace(ctx).id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []savedDatabase{}
	for rows.Next() {
		var item savedDatabase
		if err := rows.Scan(&item.Source, &item.Label, &item.Engine, &item.ConnectorID, &item.Database, &item.Snapshot, &item.Updated); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

func (s *appState) openWorkspaceDatabase(ctx context.Context, source string) (openedDatabase, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return openedDatabase{}, errors.New("choose a saved database")
	}
	var item openedDatabase
	var payload []byte
	err := s.db.QueryRowContext(ctx, `SELECT source, label, engine, connector_id, database_name, snapshot, updated, config
		FROM workspace_databases WHERE workspace=? AND source=?`, currentWorkspace(ctx).id, source).Scan(
		&item.Source, &item.Label, &item.Engine, &item.ConnectorID, &item.Database, &item.Snapshot, &item.Updated, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return openedDatabase{}, errors.New("that database is not in this workspace")
	}
	if err != nil {
		return openedDatabase{}, err
	}
	if json.Unmarshal(payload, &item.Config) != nil {
		return openedDatabase{}, errors.New("the saved connection could not be read")
	}
	return item, nil
}

func workspaceDatabaseLabel(input inspection, c catalog) string {
	demo := ""
	if c.Demo != nil {
		demo = c.Demo.Label
	}
	path := ""
	if input.Config.Path != "" {
		path = filepath.Base(input.Config.Path)
	}
	return clipText(firstText(demo, c.Database, input.Config.Database, path, input.Config.Host, input.Engine), 120)
}

func firstText(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}
	return ""
}
