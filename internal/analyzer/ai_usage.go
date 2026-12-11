package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	chatOutputTokens     = 1400
	draftOutputTokens    = 1024
	analysisNotesTokens  = 1200
	analysisReportTokens = 2400
	maxDailyCloudCalls   = 100000
)

type outputBudgetKey struct{}

func withOutputBudget(ctx context.Context, tokens int) context.Context {
	return context.WithValue(ctx, outputBudgetKey{}, tokens)
}

func outputBudget(ctx context.Context) int {
	if tokens, ok := ctx.Value(outputBudgetKey{}).(int); ok {
		return tokens
	}
	return chatOutputTokens
}

type aiUsage struct {
	Day            string `json:"day"`
	Limit          int    `json:"daily_limit"`
	Calls          int    `json:"calls"`
	CacheHits      int64  `json:"cache_hits"`
	LocalAnswers   int64  `json:"local_answers"`
	AnalysisReuses int64  `json:"analysis_reuses"`
}

var reserveCloudCall func(context.Context) error

func (s *appState) usage(ctx context.Context) (aiUsage, error) {
	usage := aiUsage{
		Day:       time.Now().Format("2006-01-02"),
		CacheHits: metrics.aiCacheHits.Load(), LocalAnswers: metrics.aiLocalAnswers.Load(),
		AnalysisReuses: metrics.aiCheckpointHits.Load(),
	}
	err := s.db.QueryRowContext(ctx, `SELECT b.daily_limit,COALESCE(u.calls,0) FROM ai_budget b
		LEFT JOIN ai_cloud_usage u ON u.day=? WHERE b.id=1`, usage.Day).Scan(&usage.Limit, &usage.Calls)
	return usage, err
}

func (s *appState) saveUsageLimit(ctx context.Context, limit int) (aiUsage, error) {
	if limit < 0 || limit > maxDailyCloudCalls {
		return aiUsage{}, errors.New("enter a daily cloud request limit between 0 and 100,000")
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE ai_budget SET daily_limit=? WHERE id=1", limit); err != nil {
		return aiUsage{}, err
	}
	return s.usage(ctx)
}

func (s *appState) reserveRequest(ctx context.Context) error {
	return s.reserveRequestOn(ctx, time.Now())
}

func (s *appState) reserveRequestOn(ctx context.Context, now time.Time) error {
	day := now.Local().Format("2006-01-02")
	result, err := s.db.ExecContext(ctx, `INSERT INTO ai_cloud_usage(day,calls) VALUES(?,1)
		ON CONFLICT(day) DO UPDATE SET calls=calls+1
		WHERE (SELECT daily_limit FROM ai_budget WHERE id=1)=0
		OR calls < (SELECT daily_limit FROM ai_budget WHERE id=1)`, day)
	if err != nil {
		return errors.New("could not check the cloud request budget")
	}
	n, err := result.RowsAffected()
	if err != nil {
		return errors.New("could not check the cloud request budget")
	}
	if n == 0 {
		metrics.aiBudgetBlocks.Add(1)
		return errors.New("daily cloud AI request limit reached; use local Ollama or resume after the budget resets")
	}
	return nil
}

type cachedAIEntry[T any] struct {
	value T
	err   error
	until time.Time
	ready chan struct{}
}

type aiResultCache[T any] struct {
	mu      sync.Mutex
	entries map[string]*cachedAIEntry[T]
}

func (c *aiResultCache[T]) get(ctx context.Context, key string, fetch func() (T, error)) (T, error) {
	var zero T
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]*cachedAIEntry[T])
	}
	now := time.Now()
	var oldest string
	var oldestExpiry time.Time
	for id, entry := range c.entries {
		if entry.ready == nil && !entry.until.After(now) {
			delete(c.entries, id)
			continue
		}
		if entry.ready == nil && (oldest == "" || entry.until.Before(oldestExpiry)) {
			oldest, oldestExpiry = id, entry.until
		}
	}
	if hit := c.entries[key]; hit != nil {
		ready := hit.ready
		c.mu.Unlock()
		if ready != nil {
			select {
			case <-ctx.Done():
				return zero, ctx.Err()
			case <-ready:
			}
		}
		if hit.err == nil {
			metrics.aiCacheHits.Add(1)
		}
		return hit.value, hit.err
	}
	if len(c.entries) >= 64 {
		if oldest == "" {
			c.mu.Unlock()
			return zero, errors.New("AI is busy; try again after pending requests finish")
		}
		delete(c.entries, oldest)
	}
	entry := &cachedAIEntry[T]{ready: make(chan struct{})}
	c.entries[key] = entry
	c.mu.Unlock()

	value, err := fetch()
	c.mu.Lock()
	entry.value, entry.err, entry.until = value, err, time.Now().Add(20*time.Minute)
	if err != nil {
		delete(c.entries, key)
	}
	close(entry.ready)
	entry.ready = nil
	c.mu.Unlock()
	return value, err
}

var chatAnswers aiResultCache[string]
var reportDrafts aiResultCache[reportDraft]

func aiCacheKey(ctx context.Context, config aiConfig, key string, budget int, prompt any) string {
	data, _ := json.Marshal(prompt)
	return contentID(currentWorkspace(ctx).id, config.Provider, config.Model, key, strconv.Itoa(budget), string(data))
}

func draftConfigured(ctx context.Context, input reportDraftInput) (reportDraft, error) {
	config, key, err := selectedCredentialsFor(ctx)
	if err != nil {
		return reportDraft{}, err
	}
	config = queryAIConfig(ctx, config)
	ctx = withOutputBudget(ctx, draftOutputTokens)
	cacheKey := aiCacheKey(ctx, config, key, outputBudget(ctx), struct {
		Input           reportDraftInput
		Context         []contextDocument
		PreviousRequest string
	}{Input: input, Context: input.Context, PreviousRequest: input.PreviousRequest})
	return reportDrafts.get(ctx, cacheKey, func() (reportDraft, error) {
		return draftReport(ctx, input, func(ctx context.Context, messages []message) (string, error) {
			return generateWith(ctx, config, key, messages)
		})
	})
}

var catalogCountQuestion = regexp.MustCompile(`^(?:how many|count|number of) (tables|views|collections|schema objects)(?: are there| are in (?:the|this) (?:database|schema|catalog)| in (?:the|this) (?:database|schema|catalog))?$`)

func (s *appState) answerCatalogCount(ctx context.Context, id, question string) (string, error) {
	text := strings.TrimRight(strings.TrimSpace(strings.ToLower(question)), "?.!")
	match := catalogCountQuestion.FindStringSubmatch(strings.Join(strings.Fields(text), " "))
	if match == nil {
		return "", nil
	}
	var count int
	kind := strings.TrimSuffix(match[1], "s")
	query := "SELECT COUNT(*) FROM catalog_objects WHERE snapshot=?"
	args := []any{id}
	if kind != "schema object" {
		query += " AND json_extract(payload,'$.kind')=?"
		args = append(args, kind)
	}
	if _, err := s.catalogMeta(ctx, id); err != nil {
		return "", err
	}
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return "", err
	}
	metrics.aiLocalAnswers.Add(1)
	label := match[1]
	if kind == "view" {
		label = "regular views"
	}
	if count == 1 {
		label = strings.TrimSuffix(label, "s")
	}
	return "The inspected catalog contains " + strconv.Itoa(count) + " " + label + ".", nil
}
