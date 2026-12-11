package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type HealthPolicy struct {
	LatencyMS int `json:"latency_ms"`
	Failures  int `json:"failures"`
}

func (s *appState) setHealthPolicy(ctx context.Context, snapshot string, policy HealthPolicy) (HealthPolicy, error) {
	source, err := s.workspaceSource(ctx, snapshot)
	if err != nil {
		return policy, err
	}
	if policy.LatencyMS < 0 || policy.LatencyMS > 60000 || policy.Failures < 0 || policy.Failures > 20 {
		return policy, errors.New("enter latency between 0 and 60,000 ms and 0 to 20 consecutive failures")
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO health_policy(source,latency_ms,failures) VALUES(?,?,?)
		ON CONFLICT(source) DO UPDATE SET latency_ms=excluded.latency_ms,failures=excluded.failures`, source, policy.LatencyMS, policy.Failures)
	return policy, err
}

func (s *appState) loadHealthHistory(ctx context.Context, snapshot string) (record, error) {
	source, err := s.workspaceSource(ctx, snapshot)
	if err != nil {
		return nil, err
	}
	policy := HealthPolicy{}
	err = s.db.QueryRowContext(ctx, "SELECT latency_ms,failures FROM health_policy WHERE source=?", source).Scan(&policy.LatencyMS, &policy.Failures)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT payload FROM health_history WHERE source=? ORDER BY id DESC LIMIT 60", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	history := []healthSample{}
	for rows.Next() {
		var raw []byte
		var sample healthSample
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &sample); err != nil {
			return nil, err
		}
		history = append(history, sample)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var lastSuccess sql.NullString
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT checked FROM health_success WHERE source=?),
		(SELECT json_extract(payload,'$.checked_at') FROM health_history
		WHERE source=? AND json_extract(payload,'$.status')='reachable' ORDER BY id DESC LIMIT 1))`, source, source).Scan(&lastSuccess)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	s.mu.Lock()
	_, monitoring := s.monitors[source]
	s.mu.Unlock()
	events, err := s.healthEvents(ctx, source)
	return record{"samples": history, "policy": policy, "monitoring": monitoring, "last_success": lastSuccess.String, "events": events}, err
}

func (s *appState) recordHealth(ctx context.Context, source string, sample healthSample) (healthSample, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return sample, err
	}
	defer tx.Rollback()
	var policy HealthPolicy
	err = tx.QueryRowContext(ctx, "SELECT latency_ms,failures FROM health_policy WHERE source=?", source).Scan(&policy.LatencyMS, &policy.Failures)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return sample, err
	}
	var previous healthSample
	var raw []byte
	err = tx.QueryRowContext(ctx, "SELECT payload FROM health_history WHERE source=? ORDER BY id DESC LIMIT 1", source).Scan(&raw)
	if err == nil {
		err = json.Unmarshal(raw, &previous)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return sample, err
	}
	if sample.CheckedAt.Before(previous.CheckedAt) {
		return previous, nil
	}
	sample.ActiveAlerts = map[string]bool{}
	if policy.LatencyMS > 0 {
		if sample.Status == "reachable" {
			sample.ActiveAlerts["latency"] = sample.LatencyMS >= float64(policy.LatencyMS)
		} else {
			sample.ActiveAlerts["latency"] = previous.ActiveAlerts["latency"]
		}
	}
	if sample.Status == "reachable" && sample.ActiveAlerts["latency"] {
		sample.Alerts = append(sample.Alerts, fmt.Sprintf("Probe time reached the %d ms threshold.", policy.LatencyMS))
	}
	if sample.Status == "unavailable" && policy.Failures > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT json_extract(payload,'$.status') FROM health_history
			WHERE source=? ORDER BY id DESC LIMIT ?`, source, policy.Failures-1)
		if err != nil {
			return sample, err
		}
		failures := 1
		for rows.Next() {
			var status string
			if err := rows.Scan(&status); err != nil {
				rows.Close()
				return sample, err
			}
			if status != "unavailable" {
				break
			}
			failures++
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return sample, err
		}
		if failures == policy.Failures {
			sample.ActiveAlerts["outage"] = true
			sample.Alerts = append(sample.Alerts, fmt.Sprintf("%d or more consecutive database checks failed.", failures))
		}
	}
	for _, alert := range []struct{ key, active, recovered string }{
		{"latency", "Probe latency reached its alert threshold.", "Probe latency returned below its alert threshold."},
		{"outage", "The database reached its failed-check threshold.", "The database connection recovered."},
	} {
		switch {
		case sample.ActiveAlerts[alert.key] && !previous.ActiveAlerts[alert.key]:
			sample.Events = append(sample.Events, alert.active)
		case !sample.ActiveAlerts[alert.key] && previous.ActiveAlerts[alert.key] && sample.Status == "reachable" &&
			((alert.key == "latency" && policy.LatencyMS > 0) || (alert.key == "outage" && policy.Failures > 0)):
			sample.Events = append(sample.Events, alert.recovered)
		}
	}
	checked := sample.CheckedAt.Format(time.RFC3339Nano)
	if sample.Status == "reachable" {
		_, err := tx.ExecContext(ctx, `INSERT INTO health_success(source,checked) VALUES(?,?)
			ON CONFLICT(source) DO UPDATE SET checked=excluded.checked`, source, checked)
		if err != nil {
			return sample, err
		}
	}
	for _, message := range sample.Events {
		if _, err := tx.ExecContext(ctx, "INSERT INTO health_events(source,checked,message) VALUES(?,?,?)", source, checked, message); err != nil {
			return sample, err
		}
	}
	if len(sample.Events) > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM health_events WHERE id < (SELECT id FROM health_events ORDER BY id DESC LIMIT 1 OFFSET 999)`); err != nil {
			return sample, err
		}
	}
	data, err := json.Marshal(sample)
	if err != nil {
		return sample, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO health_history(source,checked,payload) VALUES(?,?,?)", source, sample.CheckedAt.UnixMilli(), data); err != nil {
		return sample, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM health_history WHERE source=? AND id < (
		SELECT id FROM health_history WHERE source=? ORDER BY id DESC LIMIT 1 OFFSET 2879)`, source, source); err != nil {
		return sample, err
	}
	return sample, tx.Commit()
}
