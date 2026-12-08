package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type searchReportRequest struct {
	inspection
	Snapshot string `json:"snapshot_id"`
	Index    string `json:"index"`
	Query    string `json:"query"`
	Size     int    `json:"size,omitempty"`
}

func (s *appState) runSearchReport(ctx context.Context, input searchReportRequest) (reportData, error) {
	result := reportData{Title: "Search hits", Chart: "table", Headers: []string{"Index", "ID", "Score", "Source"}, Rows: [][]any{}, Operation: "detail"}
	if input.Engine != "elasticsearch" && input.Engine != "opensearch" {
		return result, errors.New("choose Elasticsearch or OpenSearch")
	}
	meta, err := s.catalogMeta(ctx, input.Snapshot)
	if err != nil {
		return result, err
	}
	if meta.Engine != input.Engine {
		return result, errors.New("inspect the search cluster before running a report")
	}
	index := strings.TrimSpace(input.Index)
	query := strings.TrimSpace(input.Query)
	if index == "" || len(index) > 200 || strings.ContainsAny(index, "/?#") {
		return result, errors.New("enter a valid index name")
	}
	if query == "" || len(query) > 500 {
		return result, errors.New("enter a search query up to 500 characters")
	}
	size := input.Size
	if size <= 0 || size > 25 {
		size = 10
	}
	base, err := httpMetadataBase(input.inspection)
	if err != nil {
		return result, err
	}
	body, _ := json.Marshal(record{
		"size": size,
		"query": record{"query_string": record{"query": query}},
		"_source": true,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/"+url.PathEscape(index)+"/_search", strings.NewReader(string(body)))
	if err != nil {
		return result, err
	}
	req.Header.Set("Content-Type", "application/json")
	if input.Config.User != "" {
		req.SetBasicAuth(input.Config.User, input.Config.Password)
	}
	client := &http.Client{Timeout: 8 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return result, errors.New("could not query the search cluster")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
	if err != nil || res.StatusCode >= 300 {
		return result, errors.New("search query failed; check index name and credentials")
	}
	var payload struct {
		Hits struct {
			Hits []struct {
				Index  string          `json:"_index"`
				ID     string          `json:"_id"`
				Score  float64         `json:"_score"`
				Source json.RawMessage `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return result, errors.New("could not parse search results")
	}
	for _, hit := range payload.Hits.Hits {
		source := string(hit.Source)
		runes := []rune(source)
		if len(runes) > 160 {
			source = string(runes[:160]) + "…"
		}
		result.Rows = append(result.Rows, []any{hit.Index, hit.ID, hit.Score, source})
	}
	result.ChartRows = len(result.Rows)
	result.Title = index + " · " + query
	result.Limited = len(result.Rows) >= size
	return result, nil
}

func httpMetadataBase(input inspection) (string, error) {
	host := strings.TrimSpace(input.Config.Host)
	port := strings.TrimSpace(input.Config.Port)
	if port == "" {
		port = "9200"
	}
	if host == "" {
		return "", errors.New("enter the search cluster host")
	}
	scheme := "http"
	if input.Config.tls() {
		scheme = "https"
	}
	return scheme + "://" + host + ":" + port, nil
}
