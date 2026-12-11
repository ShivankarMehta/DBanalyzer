package analyzer

import (
	"context"
	"errors"
	"net/url"
)

func liveConnector(id string) (connector, bool) {
	for _, item := range connectors {
		if item.ID == id && !item.Demo {
			return item, true
		}
	}
	return connector{}, false
}

func connectorSetupURL(id string) string {
	return "/app?connector=" + url.QueryEscape(id) + "#tab-connection"
}

func (s *appState) connectorWorkspaceIDs(ctx context.Context, principal, parent string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT workspace FROM connector_workspaces WHERE principal=? AND parent=?", principal, parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *appState) openConnectorWorkspace(ctx context.Context, principal, parent, connectorID string) (record, error) {
	item, ok := liveConnector(connectorID)
	if !ok {
		return nil, errors.New("choose a supported live database connector")
	}
	id := contentID("connector-workspace", principal, parent, connectorID)[:32]
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var owner string
	if parent != "" {
		if err := tx.QueryRowContext(ctx, "SELECT owner FROM local_workspaces WHERE id=?", parent).Scan(&owner); err != nil {
			return nil, errors.New("the parent workspace is unavailable")
		}
	} else {
		owner = contentID("local-connector-workspaces-owner")[:32]
		if _, err := tx.ExecContext(ctx, "INSERT INTO local_profiles(id,name) VALUES(?,?) ON CONFLICT(id) DO NOTHING", owner, "Local connector operator "+owner[:8]); err != nil {
			return nil, err
		}
	}
	name := item.Label + " workspace · " + id[:8]
	if _, err := tx.ExecContext(ctx, "INSERT INTO local_workspaces(id,name,owner) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING", id, name, owner); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO connector_workspaces(principal,parent,connector,workspace) VALUES(?,?,?,?) ON CONFLICT(principal,parent,connector) DO NOTHING", principal, parent, item.ID, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return record{"id": id, "redirect_url": "/app?connection-engine=" + url.QueryEscape(item.ID) + "#tab-connection"}, nil
}
