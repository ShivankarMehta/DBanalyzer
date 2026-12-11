package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
)

type searchReportRequest struct {
	inspection
	Snapshot string `json:"snapshot_id"`
	Index    string `json:"index"`
	Query    string `json:"query"`
	Size     int    `json:"size,omitempty"`
	Preview  bool   `json:"preview,omitempty"`
	Analyze  bool   `json:"analyze,omitempty"`
}

var concreteSearchIndex = regexp.MustCompile(`^[a-z0-9.][a-z0-9._-]{0,199}$`)

func (s *appState) runSearchReport(ctx context.Context, input searchReportRequest) (reportData, error) {
	result := reportData{Title: "Search hits", Chart: "table", Headers: []string{"Index", "ID", "Score", "Source"}, Rows: [][]any{}, Operation: "detail"}
	if input.Engine != "elasticsearch" && input.Engine != "opensearch" {
		return result, errors.New("choose Elasticsearch or OpenSearch")
	}
	index := strings.TrimSpace(input.Index)
	query := strings.TrimSpace(input.Query)
	if !concreteSearchIndex.MatchString(index) || index == "." || index == ".." {
		return result, errors.New("choose one concrete index from the inspected source")
	}
	meta, err := s.reportCatalog(ctx, input.Snapshot, index, false)
	if err != nil {
		return result, err
	}
	if meta.Engine != input.Engine || meta.SourceID == "" || meta.SourceID != scopedSourceIdentity(ctx, input.inspection) {
		return result, errors.New("inspect the search cluster before running a report")
	}
	if len(meta.Objects) != 1 || meta.Objects[0].Kind != "search index" {
		return result, errors.New("the index is outside the inspected catalog")
	}
	if query == "" || len(query) > 500 {
		return result, errors.New("enter search text up to 500 bytes")
	}
	size := input.Size
	if size <= 0 || size > 25 {
		size = 10
	}
	target, err := metadataEndpoint(input.inspection)
	if err != nil {
		return result, err
	}
	target.Path = "/" + index + "/_search"
	body, _ := json.MarshalIndent(record{
		"size":             size,
		"timeout":          "3s",
		"track_total_hits": 1000,
		"query":            record{"simple_query_string": record{"query": query, "flags": "PHRASE|WHITESPACE"}},
		"_source":          true,
	}, "", "  ")
	result.Title = index + " · " + query
	result.Native = &nativeQueryEvidence{Language: "Search Query DSL", Command: "POST " + target.Path + "\n" + string(body), Status: "ready"}
	if input.Preview {
		return result, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), strings.NewReader(string(body)))
	if err != nil {
		return result, err
	}
	req.Header.Set("Content-Type", "application/json")
	setMetadataAuth(req, input.inspection)
	res, err := metadataHTTPClient.Do(req)
	if err != nil {
		return result, errors.New("could not query the search cluster")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return result, errors.New("search query failed; check index name and credentials")
	}
	const maxResponse = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return result, errors.New("search response exceeded the preview limit; narrow the query or request fewer rows")
	}
	result, err = decodeSearchReport(result, raw, size)
	if err == nil && input.Analyze {
		if analysisErr := nativeAnalysis(ctx, &result); analysisErr != nil {
			result.Native.AnalysisNote = analysisErr.Error()
		}
	}
	return result, err
}

func decodeSearchReport(result reportData, raw []byte, size int) (reportData, error) {
	var payload struct {
		TimedOut bool `json:"timed_out"`
		Shards   struct {
			Failed int `json:"failed"`
		} `json:"_shards"`
		Hits *struct {
			Total json.RawMessage `json:"total"`
			Hits  []struct {
				Index  string          `json:"_index"`
				ID     string          `json:"_id"`
				Score  float64         `json:"_score"`
				Source json.RawMessage `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if json.Unmarshal(raw, &payload) != nil || payload.Hits == nil {
		return result, errors.New("could not parse search results")
	}
	for _, hit := range payload.Hits.Hits[:min(size, len(payload.Hits.Hits))] {
		source := string(hit.Source)
		runes := []rune(source)
		if len(runes) > 160 {
			source = string(runes[:160]) + "…"
		}
		result.Rows = append(result.Rows, []any{hit.Index, hit.ID, hit.Score, source})
	}
	result.ChartRows = len(result.Rows)
	var total struct {
		Value    *int64 `json:"value"`
		Relation string `json:"relation"`
	}
	if json.Unmarshal(payload.Hits.Total, &total) != nil {
		var value int64
		if json.Unmarshal(payload.Hits.Total, &value) == nil {
			total.Value = &value
			total.Relation = "eq"
		}
	}
	result.Native.Status = "complete"
	if payload.TimedOut || payload.Shards.Failed > 0 {
		result.Native.Status, result.Native.Note = "partial", "The search timed out or some shards failed. These hits are partial."
	} else if total.Value != nil && *total.Value >= int64(len(result.Rows)) && (total.Relation == "eq" || total.Relation == "gte") {
		result.Native.Total, result.Native.TotalRelation = total.Value, total.Relation
	}
	result.Limited = result.Native.Status == "partial" || len(payload.Hits.Hits) > size ||
		result.Native.TotalRelation == "gte" || (result.Native.Total != nil && *result.Native.Total > int64(len(result.Rows))) ||
		(result.Native.Total == nil && len(result.Rows) == size)
	if len(result.Rows) == 0 && !result.Limited {
		result.Native.Status = "empty"
	}
	return result, nil
}
