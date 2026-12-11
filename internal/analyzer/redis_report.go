package analyzer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"
)

type keyspaceReportRequest struct {
	inspection
	Snapshot      string `json:"snapshot_id"`
	Pattern       string `json:"pattern"`
	Type          string `json:"type,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	Preview       bool   `json:"preview,omitempty"`
	IncludeValues bool   `json:"include_values,omitempty"`
	Analyze       bool   `json:"analyze,omitempty"`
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
	kindFilter := strings.ToLower(strings.TrimSpace(input.Type))
	switch kindFilter {
	case "", "string", "hash", "list", "set", "zset", "stream":
	default:
		return result, errors.New("choose a supported key type")
	}
	result.Title = "Keyspace · " + pattern
	result.Native = &nativeQueryEvidence{Language: "Redis commands", Command: fmt.Sprintf("SCAN <cursor> MATCH %q COUNT 40\nTYPE <key>\nTTL <key>", pattern), Status: "ready",
		Note: "Scans at most 10 batches and examines up to 200 distinct keys. The type filter is applied before the row limit."}
	if input.IncludeValues {
		result.Native.Command += "\nGETRANGE <string-key> 0 79"
	}
	if input.Preview {
		return result, nil
	}
	client, err := openKeyspace(input.Config)
	if err != nil {
		return result, err
	}
	defer client.Close()
	queryCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var cursor uint64
	seen := make(map[string]bool)
	limited := false
	for i := 0; i < 10 && len(result.Rows) < limit && len(seen) < 200; i++ {
		keys, next, err := client.Scan(queryCtx, cursor, pattern, 40).Result()
		if err != nil {
			return result, errors.New("could not scan keys for the report")
		}
		cursor = next
		var names []string
		for _, key := range keys {
			if seen[key] {
				continue
			}
			if len(seen) >= 200 {
				limited = true
				break
			}
			seen[key] = true
			if len(key) > 512 || !utf8.ValidString(key) {
				limited = true
				continue
			}
			names = append(names, key)
		}
		type keyMetadata struct {
			kind *redis.StatusCmd
			ttl  *redis.DurationCmd
		}
		metadata := make([]keyMetadata, 0, len(names))
		pipe := client.Pipeline()
		for _, key := range names {
			metadata = append(metadata, keyMetadata{pipe.Type(queryCtx, key), pipe.TTL(queryCtx, key)})
		}
		if _, err := pipe.Exec(queryCtx); err != nil && len(names) > 0 {
			return result, errors.New("could not inspect key types and expiry")
		}
		for i, item := range metadata {
			kind, ttl := item.kind.Val(), item.ttl.Val()
			if kind == "none" || ttl == -2 || (kindFilter != "" && kind != kindFilter) {
				continue
			}
			if len(result.Rows) == limit {
				limited = true
				break
			}
			var ttlValue any = "No expiry"
			if ttl >= 0 {
				ttlValue = int64(ttl / time.Second)
			}
			sample := ""
			if input.IncludeValues && kind == "string" {
				sample = keyspaceStringPreview(queryCtx, client, names[i])
			}
			result.Rows = append(result.Rows, []any{names[i], kind, ttlValue, sample})
		}
		if cursor == 0 {
			break
		}
	}
	result.ChartRows = len(result.Rows)
	result.Limited = limited || cursor != 0
	result.Native.Status = "complete"
	if result.Limited {
		result.Native.Status = "partial"
		result.Native.Note += " Results are a bounded sample."
	} else if len(result.Rows) == 0 {
		result.Native.Status = "empty"
	}
	if input.Analyze {
		if err := nativeAnalysis(ctx, &result); err != nil {
			result.Native.AnalysisNote = err.Error()
		}
	}
	return result, nil
}

func keyspaceStringPreview(ctx context.Context, client *redis.Client, key string) string {
	value, err := client.GetRange(ctx, key, 0, 79).Result()
	if err != nil {
		return ""
	}
	if !utf8.ValidString(value) {
		return "Binary or incomplete UTF-8 preview"
	}
	return value
}
