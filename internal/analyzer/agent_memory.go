package analyzer

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const agentMemoryLimit = 50

type agentMemoryItem struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Text    string `json:"text"`
	Expires int64  `json:"expires"`
}

type agentMemoryRequest struct {
	Action string `json:"action"`
	agentMemoryItem
}

func agentDataScope(ctx context.Context) string {
	scope := currentWorkspace(ctx)
	return contentID("assistant-private", scope.user, scope.id)
}

func (s *appState) purgeAgentMemory(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM assistant_memory WHERE expires<=?", time.Now().Unix())
	return err
}

func (s *appState) agentMemory(ctx context.Context, input agentMemoryRequest) ([]agentMemoryItem, error) {
	scope := agentDataScope(ctx)
	now := time.Now().Unix()
	if err := s.purgeAgentMemory(ctx); err != nil {
		return nil, err
	}
	switch input.Action {
	case "list":
	case "delete":
		if _, err := s.db.ExecContext(ctx, "DELETE FROM assistant_memory WHERE scope=? AND id=?", scope, input.ID); err != nil {
			return nil, err
		}
	case "save":
		title, body := strings.TrimSpace(input.Title), strings.TrimSpace(input.Text)
		if title == "" || utf8.RuneCountInString(title) > 80 || body == "" || utf8.RuneCountInString(body) > 600 {
			return nil, errors.New("enter a title up to 80 characters and a note up to 600 characters")
		}
		var ttl int64
		switch input.Kind {
		case "short":
			ttl = 86400
		case "long":
			ttl = 30 * 86400
		default:
			return nil, errors.New("choose short-term or long-term memory")
		}
		if input.ID == "" {
			id := rand.Text()
			result, err := s.db.ExecContext(ctx, `INSERT INTO assistant_memory(scope,id,kind,title,body,updated,expires)
				SELECT ?,?,?,?,?,?,? WHERE (SELECT COUNT(*) FROM assistant_memory WHERE scope=? AND expires>?) < ?`,
				scope, id, input.Kind, title, body, now, now+ttl, scope, now, agentMemoryLimit)
			if err != nil {
				return nil, err
			}
			if affected, _ := result.RowsAffected(); affected != 1 {
				return nil, errors.New("delete a memory item before adding another")
			}
		} else {
			result, err := s.db.ExecContext(ctx, `UPDATE assistant_memory SET kind=?,title=?,body=?,updated=?,expires=?
				WHERE scope=? AND id=? AND expires>?`, input.Kind, title, body, now, now+ttl, scope, input.ID, now)
			if err != nil {
				return nil, err
			}
			if affected, _ := result.RowsAffected(); affected != 1 {
				return nil, errors.New("memory item was not found or has expired")
			}
		}
	default:
		return nil, errors.New("choose a memory operation")
	}
	return s.listAgentMemory(ctx, agentMemoryLimit)
}

func (s *appState) listAgentMemory(ctx context.Context, limit int) ([]agentMemoryItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,title,body,expires FROM assistant_memory
		WHERE scope=? AND expires>? ORDER BY updated DESC,id LIMIT ?`, agentDataScope(ctx), time.Now().Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []agentMemoryItem{}
	for rows.Next() {
		var item agentMemoryItem
		if err := rows.Scan(&item.ID, &item.Kind, &item.Title, &item.Text, &item.Expires); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

var demoReportResults aiResultCache[reportData]

func cachedDemoReport(ctx context.Context, input reportInput) (reportData, error) {
	if input.Engine != "demo" || input.Snapshot == "" {
		return buildReport(ctx, input)
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return reportData{}, err
	}
	key := contentID(agentDataScope(ctx), "store-report-v1", string(payload))
	hit := true
	result, err := demoReportResults.get(ctx, key, func() (reportData, error) {
		hit = false
		return buildReport(ctx, input)
	})
	result.CacheHit = hit && err == nil
	return result, err
}
