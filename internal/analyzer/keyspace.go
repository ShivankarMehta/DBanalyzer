package analyzer

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"
)

func isKeyspaceEngine(engine string) bool { return engine == "redis" || engine == "valkey" }

func keyspaceFields() []connectionField {
	return []connectionField{
		{Name: "host", Label: "Host", Required: true},
		{Name: "port", Label: "Port", Type: "number", Default: "6379", Required: true},
		{Name: "database", Label: "Logical database index", Default: "0"},
		{Name: "user", Label: "ACL user (optional)"},
		{Name: "password", Label: "Password (optional)", Type: "password"},
		{Name: "tls", Label: "Require verified TLS", Type: "checkbox", Default: "on"},
	}
}

func openKeyspace(config connection) (*redis.Client, error) {
	port := config.Port
	if port == "" {
		port = "6379"
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 || strings.TrimSpace(config.Host) == "" {
		return nil, errors.New("invalid key-value database host or port")
	}
	db, err := strconv.Atoi(keyspaceDB(config))
	if err != nil || db < 0 || db > 255 {
		return nil, errors.New("database index must be between 0 and 255")
	}
	options := &redis.Options{
		Addr: net.JoinHostPort(config.Host, port), DB: db, Username: config.User, Password: config.Password,
		Protocol: 2, DisableIdentity: true, MaxRetries: -1, PoolSize: 1,
		DialTimeout: 3 * time.Second, ReadTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second,
		ContextTimeoutEnabled: true,
	}
	if config.UseTLS() {
		options.TLSConfig = &tls.Config{ServerName: config.Host, MinVersion: tls.VersionTLS12}
	}
	return redis.NewClient(options), nil
}

func keyspaceDB(config connection) string {
	db := strings.TrimSpace(config.Database)
	if db == "" {
		return "0"
	}
	if index, err := strconv.Atoi(db); err == nil {
		return strconv.Itoa(index)
	}
	return db
}

func inspectKeyspace(ctx context.Context, request inspection) (string, []object, error) {
	probe, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	client, err := openKeyspace(request.Config)
	if err != nil {
		return "", nil, err
	}
	defer client.Close()
	if err := client.Ping(probe).Err(); err != nil {
		return "", nil, err
	}
	obj := newObject("Keyspace", "keyspace")
	obj.Description = "Browse key names, types, and expiration metadata."
	obj.Fields = []record{{"name": "key", "type": "text"}, {"name": "type", "type": "text"}, {"name": "ttl_seconds", "type": "integer"}}
	name := client.Options().Addr + " / " + keyspaceDB(request.Config)
	return name, []object{obj}, nil
}

type keyScanRequest struct {
	inspection
	Snapshot        string `json:"snapshot_id"`
	Pattern, Cursor string
}
type keyScanPage struct {
	Headers []string `json:"headers"`
	Rows    [][]any  `json:"rows"`
	Cursor  string   `json:"cursor"`
	Omitted bool     `json:"omitted"`
}

func (s *appState) scanKeyspace(ctx context.Context, input keyScanRequest) (keyScanPage, error) {
	page := keyScanPage{Headers: []string{"Key", "Type", "TTL (seconds)"}, Rows: [][]any{}}
	if !isKeyspaceEngine(input.Engine) || len(input.Pattern) > 128 {
		return page, errors.New("select Redis or Valkey and use a pattern up to 128 bytes")
	}
	meta, err := s.catalogMeta(ctx, input.Snapshot)
	if err != nil {
		return page, err
	}
	if meta.Engine != input.Engine || meta.SourceID != scopedSourceIdentity(ctx, input.inspection) {
		return page, errors.New("inspect the selected key-value database before browsing keys")
	}
	cursor, err := strconv.ParseUint(input.Cursor, 10, 64)
	if err != nil {
		return page, errors.New("invalid key cursor")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	client, err := openKeyspace(input.Config)
	if err != nil {
		return page, err
	}
	defer client.Close()
	pattern := input.Pattern
	if pattern == "" {
		pattern = "*"
	}
	names := make([]string, 0, 100)
	seen := make(map[string]bool)
	for i := 0; i < 8 && len(names) < 50; i++ {
		keys, next, err := client.Scan(ctx, cursor, pattern, 50).Result()
		if err != nil {
			return page, errors.New("could not scan keys; check connectivity and SCAN permission")
		}
		cursor = next
		for _, key := range keys {
			if len(key) > 512 || !utf8.ValidString(key) || len(names) == 100 {
				page.Omitted = true
				continue
			}
			if !seen[key] {
				names = append(names, key)
				seen[key] = true
			}
		}
		if cursor == 0 {
			break
		}
	}
	page.Cursor = strconv.FormatUint(cursor, 10)
	pipeline := client.Pipeline()
	types := make([]*redis.StatusCmd, len(names))
	ttls := make([]*redis.DurationCmd, len(names))
	for i, name := range names {
		types[i] = pipeline.Type(ctx, name)
		ttls[i] = pipeline.TTL(ctx, name)
	}
	if _, err := pipeline.Exec(ctx); err != nil {
		return page, errors.New("could not read key types and expirations; check TYPE and TTL permissions")
	}
	for i, key := range names {
		if types[i].Val() == "none" || ttls[i].Val() == -2 {
			continue
		}
		var ttl any = "No expiry"
		if duration := ttls[i].Val(); duration >= 0 {
			ttl = int64(duration / time.Second)
		}
		page.Rows = append(page.Rows, []any{key, types[i].Val(), ttl})
	}
	return page, nil
}

func checkKeyspaceHealth(ctx context.Context, request inspection, sample healthSample, start time.Time) healthSample {
	client, err := openKeyspace(request.Config)
	if err != nil {
		return sample
	}
	defer client.Close()
	err = client.Ping(ctx).Err()
	sample.LatencyMS = elapsedMS(time.Since(start))
	if err != nil {
		return sample
	}
	sample.Status = "reachable"
	if size, err := client.DBSize(ctx).Result(); err == nil {
		sample.Stats["keys"] = size
	}
	info, _ := client.Info(ctx, "memory", "clients").Result()
	for _, line := range strings.Split(info, "\n") {
		field, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		if field != "used_memory" && field != "connected_clients" {
			continue
		}
		if parsed, err := strconv.ParseInt(value, 10, 64); err == nil && parsed >= 0 {
			sample.Stats[field] = parsed
		}
	}
	sample.StatsAvailable = len(sample.Stats) > 0
	return sample
}
