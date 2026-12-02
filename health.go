package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

type healthSample struct {
	Engine         string           `json:"engine"`
	Status         string           `json:"status"`
	CheckedAt      time.Time        `json:"checked_at"`
	LatencyMS      float64          `json:"latency_ms"`
	StatsAvailable bool             `json:"stats_available"`
	Stats          map[string]int64 `json:"stats,omitempty"`
	Alerts         []string         `json:"alerts,omitempty"`
	Events         []string         `json:"events,omitempty"`
	ActiveAlerts   map[string]bool  `json:"active_alerts,omitempty"`
}

var healthKeys = map[string][]string{
	"redis":      {"keys", "connected_clients", "used_memory"},
	"valkey":     {"keys", "connected_clients", "used_memory"},
	"sqlite":     {"page_count", "page_size", "freelist_count"},
	"mysql":      {"Threads_connected", "Threads_running", "Slow_queries", "Uptime", "Aborted_connects"},
	"postgresql": {"numbackends", "xact_commit", "xact_rollback", "deadlocks", "temp_bytes"},
	"mongodb":    {"collections", "objects", "storageSize", "indexSize"},
}

func checkHealth(ctx context.Context, input inspection) (healthSample, error) {
	if fixture, ok := scaleFixtures[input.Engine]; ok {
		input = fixture.source()
	}
	result := healthSample{Engine: input.Engine, Status: "unavailable", CheckedAt: time.Now(), Stats: map[string]int64{}}
	if _, ok := demos[input.Engine]; ok {
		result.Status = "fixture"
		return result, nil
	}
	if _, ok := healthKeys[input.Engine]; !ok {
		return result, errors.New("select a supported live database or scale fixture")
	}
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	start := time.Now()
	if isKeyspaceEngine(input.Engine) {
		return checkKeyspaceHealth(probe, input, result, start), nil
	}
	if input.Engine == "mongodb" {
		client, release, err := leaseMongo(probe, input.Config)
		if err != nil {
			return result, nil
		}
		defer release()
		err = client.Ping(probe, nil)
		result.LatencyMS = elapsedMS(time.Since(start))
		if err != nil {
			return result, nil
		}
		result.Status = "reachable"
		statsCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		var stats bson.M
		err = client.Database(input.Config.Database).RunCommand(statsCtx, bson.D{{Key: "dbStats", Value: 1}}).Decode(&stats)
		if err != nil {
			return result, nil
		}
		for _, key := range healthKeys[input.Engine] {
			switch n := stats[key].(type) {
			case int32:
				result.Stats[key] = int64(n)
			case int64:
				result.Stats[key] = n
			case float64:
				result.Stats[key] = int64(n)
			}
		}
		result.StatsAvailable = len(result.Stats) > 0
		return result, nil
	}
	var db *sql.DB
	var release func()
	var err error
	if input.Engine == "sqlite" {
		_, db, release, err = leaseSQLite(probe, input)
	} else {
		db, release, err = leaseSQL(probe, input)
	}
	if err != nil {
		return result, nil
	}
	defer release()
	var ready int
	err = db.QueryRowContext(probe, "SELECT 1").Scan(&ready)
	result.LatencyMS = elapsedMS(time.Since(start))
	if err != nil {
		return result, nil
	}
	result.Status = "reachable"
	statsCtx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	tx, err := db.BeginTx(statsCtx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, nil
	}
	defer tx.Rollback()
	switch input.Engine {
	case "sqlite":
		// These fixed PRAGMAs read page metadata without scanning table contents.
		for _, key := range healthKeys["sqlite"] {
			var value int64
			if err := tx.QueryRowContext(statsCtx, "PRAGMA "+key).Scan(&value); err != nil {
				break
			}
			result.Stats[key] = value
		}
	case "mysql":
		stats, err := tx.QueryContext(statsCtx, `SHOW GLOBAL STATUS WHERE Variable_name IN
			('Threads_connected','Threads_running','Slow_queries','Uptime','Aborted_connects')`)
		if err != nil {
			break
		}
		defer stats.Close()
		for stats.Next() {
			var key, value string
			if stats.Scan(&key, &value) != nil {
				break
			}
			if number, err := strconv.ParseInt(value, 10, 64); err == nil {
				result.Stats[key] = number
			}
		}
	case "postgresql":
		var connected, committed, rolledBack, deadlocks, tempBytes int64
		err := tx.QueryRowContext(statsCtx, `SELECT numbackends,xact_commit,xact_rollback,deadlocks,temp_bytes
			FROM pg_stat_database WHERE datname=current_database()`).Scan(&connected, &committed, &rolledBack, &deadlocks, &tempBytes)
		if err == nil {
			result.Stats = map[string]int64{"numbackends": connected, "xact_commit": committed,
				"xact_rollback": rolledBack, "deadlocks": deadlocks, "temp_bytes": tempBytes}
		}
	}
	result.StatsAvailable = len(result.Stats) > 0
	return result, nil
}

func explainHealth(ctx context.Context, samples []healthSample, ask func(context.Context, []message) (string, error)) (record, error) {
	if len(samples) == 0 || len(samples) > 6 {
		return nil, errors.New("provide one to six health readings")
	}
	engine := samples[0].Engine
	keys, ok := healthKeys[engine]
	if !ok {
		return nil, errors.New("check a live database before requesting an AI explanation")
	}
	allowed := map[string]bool{}
	for _, key := range keys {
		allowed[key] = true
	}
	for i, sample := range samples {
		samples[i].Alerts = nil
		if sample.Engine != engine || (sample.Status != "reachable" && sample.Status != "unavailable") ||
			sample.LatencyMS < 0 || sample.LatencyMS > 6000 || math.IsNaN(sample.LatencyMS) || math.IsInf(sample.LatencyMS, 0) {
			return nil, errors.New("invalid health readings")
		}
		for key, value := range sample.Stats {
			if !allowed[key] || value < 0 {
				return nil, errors.New("invalid database health metric")
			}
		}
	}
	data, err := json.Marshal(samples)
	if err != nil {
		return nil, err
	}
	answer, err := ask(withOutputBudget(ctx, 900), []message{
		{Role: "system", Content: "Explain the supplied read-only database health readings briefly. Cite the observed numbers. " +
			"Separate facts from possible causes. Missing metrics may reflect permissions or a timeout. " +
			"Reachable only means the configured probe succeeded. Never claim disk capacity, replication health, or overall database health from these readings. " +
			"MySQL status counters are server-wide. PostgreSQL counters are cumulative for the selected database. " +
			"Use counter deltas only across comparable samples, and treat decreasing counters as possible resets. Suggest safe diagnostic checks where relevant."},
		{Role: "user", Content: "Health readings in collection order:\n" + string(data)},
	})
	if err != nil {
		return nil, err
	}
	return record{"answer": answer}, nil
}
