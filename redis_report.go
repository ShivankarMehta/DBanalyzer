package main

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"
)

type keyspaceReportRequest struct {
	inspection
	Snapshot string `json:"snapshot_id"`
	Pattern  string `json:"pattern"`
	Type     string `json:"type,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

func (s *appState) runKeyspaceReport(ctx context.Context, input keyspaceReportRequest) (reportData, error) {
	result := reportData{Title: "Keyspace sample", Chart: "table", Headers: []string{"Key", "Type", "TTL (seconds)", "Sample"}, Rows: [][]any{}, Operation: "detail"}
	if !isKeyspaceEngine(input.Engine) {
		return result, errors.New("choose Redis or Valkey")
	}
	meta, err := s.catalogMeta(ctx, input.Snapshot)
	if err != nil {
		return result, err
	}
	if meta.Engine != input.Engine || meta.SourceID != scopedSourceIdentity(ctx, input.inspection) {
		return result, errors.New("inspect the selected key-value database before running a report")
	}
	limit := input.Limit
	if limit <= 0 || limit > 50 {
		limit = 25
	}
	if len(input.Pattern) > 128 {
		return result, errors.New("use a pattern up to 128 bytes")
	}
	pattern := input.Pattern
	if pattern == "" {
		pattern = "*"
	}
	client, err := openKeyspace(input.Config)
	if err != nil {
		return result, err
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var cursor uint64
	names := []string{}
	for i := 0; i < 10 && len(names) < limit; i++ {
		keys, next, err := client.Scan(ctx, cursor, pattern, 40).Result()
		if err != nil {
			return result, errors.New("could not scan keys for the report")
		}
		cursor = next
		for _, key := range keys {
			if len(key) > 512 || !utf8.ValidString(key) {
				continue
			}
			names = append(names, key)
			if len(names) == limit {
				break
			}
		}
		if cursor == 0 {
			break
		}
	}
	for _, key := range names {
		kind, err := client.Type(ctx, key).Result()
		if err != nil || kind == "none" {
			continue
		}
		if input.Type != "" && !strings.EqualFold(input.Type, kind) {
			continue
		}
		ttl := client.TTL(ctx, key).Val()
		var ttlValue any = "No expiry"
		if ttl >= 0 {
			ttlValue = int64(ttl / time.Second)
		}
		result.Rows = append(result.Rows, []any{key, kind, ttlValue, keyspaceValueSample(ctx, client, key, kind)})
	}
	result.ChartRows = len(result.Rows)
	result.Limited = cursor != 0
	result.Title = "Keyspace · " + pattern
	return result, nil
}

func keyspaceValueSample(ctx context.Context, client *redis.Client, key, kind string) string {
	switch kind {
	case "string":
		value, err := client.Get(ctx, key).Result()
		if err != nil {
			return ""
		}
		runes := []rune(value)
		if len(runes) > 80 {
			return string(runes[:80]) + "…"
		}
		return value
	case "hash":
		fields, err := client.HKeys(ctx, key).Result()
		if err != nil || len(fields) == 0 {
			return ""
		}
		if len(fields) > 5 {
			fields = fields[:5]
		}
		return "fields: " + strings.Join(fields, ", ")
	case "list":
		values, err := client.LRange(ctx, key, 0, 2).Result()
		if err != nil {
			return ""
		}
		return strings.Join(values, " | ")
	case "set":
		values, err := client.SRandMemberN(ctx, key, 3).Result()
		if err != nil {
			return ""
		}
		return strings.Join(values, ", ")
	case "zset":
		values, err := client.ZRange(ctx, key, 0, 2).Result()
		if err != nil {
			return ""
		}
		return strings.Join(values, ", ")
	default:
		return ""
	}
}
