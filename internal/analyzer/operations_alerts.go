package analyzer

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func (s *appState) routeOpsAlert(ctx context.Context, event, key string) {
	scope := agentDataScope(ctx)
	_, _ = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO ops_alert(id,scope,team,event,created)
		SELECT ?,scope,team,?,unixepoch() FROM ops_policy WHERE scope=?`, contentID(scope, event, key), event, scope)
}

func (s *appState) runOpsAlertWorker(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.dispatchOpsAlert(ctx)
		}
	}
}

func (s *appState) dispatchOpsAlert(ctx context.Context) {
	var routes map[string]string
	secret := os.Getenv("ANALYZER_OPS_ALERT_SECRET")
	if len(secret) < 24 || json.Unmarshal([]byte(os.Getenv("ANALYZER_OPS_ALERT_ROUTES")), &routes) != nil {
		return
	}
	if len(routes) == 0 || len(routes) > 100 {
		return
	}
	eligible := make([]any, 0, len(routes))
	for team, destination := range routes {
		target, err := url.Parse(destination)
		if err == nil && target.Scheme == "https" && target.Hostname() != "" && target.User == nil && target.Fragment == "" {
			eligible = append(eligible, team)
		}
	}
	if len(eligible) == 0 {
		return
	}
	var id, team, event string
	var attempts int
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(eligible)), ",")
	if err := s.db.QueryRowContext(ctx, `SELECT id,team,event,attempts FROM ops_alert WHERE delivered=0 AND attempts<8
		AND next_try<=unixepoch() AND created>unixepoch()-604800 AND team IN (`+placeholders+`)
		ORDER BY created,id LIMIT 1`, eligible...).Scan(&id, &team, &event, &attempts); err != nil {
		return
	}
	data, _ := json.Marshal(record{"id": id, "team": team, "event": event})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, routes[team], bytes.NewReader(data))
	if err != nil {
		return
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(data)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Analyzer-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	response, err := devWebhookClient.Do(req)
	delivered := false
	if err == nil {
		response.Body.Close()
		delivered = response.StatusCode >= 200 && response.StatusCode < 300
	}
	_, _ = s.db.ExecContext(ctx, "UPDATE ops_alert SET attempts=attempts+1,delivered=?,next_try=unixepoch()+? WHERE id=?",
		delivered, 5<<attempts, id)
}
