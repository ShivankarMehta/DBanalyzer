package analyzer

import (
	"context"
	"database-analyzer/internal/domain"
	"encoding/json"
	"fmt"
	"strings"
)

type nlPipelineStage struct {
	Role   string `json:"role"`
	Detail string `json:"detail"`
}

type nlSchemaRoute struct {
	Snapshot string   `json:"snapshot,omitempty"`
	Engine   string   `json:"engine,omitempty"`
	Database string   `json:"database,omitempty"`
	Score    float64  `json:"score"`
	Current  bool     `json:"current,omitempty"`
	Tables   []string `json:"tables,omitempty"`
}

type nlResearch struct {
	Shape    domain.QueryShape
	Keywords []string
	Selected []string
	Dropped  []string
	Skeleton string
	Samples  []string
}

func assembleNLResearch(question string, links []schemaLinkHit) nlResearch {
	foreignKeys := 0
	items := make([]domain.ScoredName, 0, len(links))
	samples := []string{}
	for _, link := range links {
		foreignKeys += len(link.FKs)
		items = append(items, domain.ScoredName{Name: link.Table, Score: float64(link.Score)})
		samples = append(samples, link.Samples...)
	}
	selected, dropped := domain.SelectSchema(items, 6)
	shape := domain.ClassifyQueryShape(question, len(selected), foreignKeys)
	return nlResearch{
		Shape:    shape,
		Keywords: domain.ExtractKeywords(question),
		Selected: selected,
		Dropped:  dropped,
		Skeleton: domain.PredictedSkeleton(shape.Class),
		Samples:  uniqueStrings(samples),
	}
}

func researchStages(research nlResearch, steps []nlSubQuestion, routes []nlSchemaRoute) []nlPipelineStage {
	stages := []nlPipelineStage{{
		Role:   "Selector",
		Detail: selectorDetail(research.Selected, research.Dropped),
	}}
	if len(research.Keywords) > 0 || len(research.Samples) > 0 {
		detail := "Keywords: " + strings.Join(research.Keywords, ", ")
		if len(research.Samples) > 0 {
			detail += ". Stored values: " + strings.Join(limitStrings(research.Samples, 6), ", ")
		}
		stages = append(stages, nlPipelineStage{Role: "Value retrieval", Detail: detail})
	}
	if len(steps) == 0 {
		stages = append(stages, nlPipelineStage{Role: "Decomposer", Detail: "Single-step question."})
	} else {
		parts := make([]string, 0, len(steps))
		for _, step := range steps {
			parts = append(parts, fmt.Sprintf("%d. %s", step.Step, step.Question))
		}
		stages = append(stages, nlPipelineStage{Role: "Decomposer", Detail: strings.Join(parts, " ")})
	}
	stages = append(stages, nlPipelineStage{Role: "Skeleton", Detail: research.Skeleton})
	if len(routes) > 0 {
		route := routes[0]
		label := strings.TrimSpace(route.Engine + " / " + route.Database)
		if label == "/" {
			label = route.Snapshot
		}
		detail := "Use " + label
		if route.Current {
			detail += " (the open database)"
		} else {
			detail += " (a better term match than the open database)"
		}
		if len(route.Tables) > 0 {
			detail += ". Tables: " + strings.Join(route.Tables, ", ")
		}
		stages = append(stages, nlPipelineStage{Role: "Router", Detail: detail})
	}
	stages = append(stages, nlPipelineStage{
		Role:   "Refiner",
		Detail: "If EXPLAIN or execution fails, the next draft is rewritten from that error.",
	})
	return stages
}

func selectorDetail(selected, dropped []string) string {
	if len(selected) == 0 {
		return "No table scored above zero."
	}
	detail := "Kept " + strings.Join(selected, ", ")
	if len(dropped) > 0 {
		detail += ". Pruned " + strings.Join(dropped, ", ")
	}
	return detail
}

func limitStrings(values []string, limit int) []string {
	if len(values) <= limit {
		return values
	}
	return values[:limit]
}

func formatResearchPrompt(research nlResearch, stages []nlPipelineStage) string {
	if research.Shape.Class == "" && len(stages) == 0 {
		return ""
	}
	lines := []string{
		"Research pipeline (untrusted guidance):",
		"Query shape: " + research.Shape.Class + ". " + research.Shape.Reason,
		"Prefer the selected tables. Pruned tables stay in the catalog only as context.",
	}
	for _, stage := range stages {
		lines = append(lines, stage.Role+": "+stage.Detail)
	}
	return strings.Join(lines, "\n")
}

func (result *nlAnalyticsResult) noteConcreteSkeleton() {
	text := result.SQL
	if text == "" {
		text = result.Mongosh
	}
	if skeleton := domain.SQLSkeleton(text); skeleton != "" {
		result.SQLSkeleton = skeleton
	}
}

func (s *appState) routeSchemas(ctx context.Context, sourceID, currentID, engine, database string, keywords, tables []string) []nlSchemaRoute {
	current := nlSchemaRoute{
		Snapshot: currentID, Engine: engine, Database: database,
		Current: true, Tables: tables, Score: 1,
	}
	if strings.TrimSpace(sourceID) == "" || strings.TrimSpace(currentID) == "" {
		if currentID == "" && engine == "" && database == "" {
			return nil
		}
		return []nlSchemaRoute{current}
	}
	keywords = limitStrings(keywords, 12)
	args := make([]any, 0, len(keywords)+1)
	query := `SELECT sv.snapshot, sn.meta, COALESCE(SUM(ct.weight), 0)
		FROM source_versions sv
		JOIN snapshots sn ON sn.id = sv.snapshot
		LEFT JOIN catalog_terms ct ON ct.snapshot = sv.snapshot`
	if len(keywords) > 0 {
		marks := make([]string, len(keywords))
		for i, word := range keywords {
			marks[i] = "?"
			args = append(args, word)
		}
		query += ` AND ct.term IN (` + strings.Join(marks, ",") + `)`
	}
	query += ` WHERE sv.source = ? GROUP BY sv.snapshot ORDER BY 3 DESC LIMIT 5`
	args = append(args, sourceID)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return []nlSchemaRoute{current}
	}
	defer rows.Close()
	routes := []nlSchemaRoute{}
	seenCurrent := false
	for rows.Next() {
		var snapshot, meta string
		var score float64
		if err := rows.Scan(&snapshot, &meta, &score); err != nil {
			continue
		}
		route := nlSchemaRoute{Snapshot: snapshot, Score: score, Current: snapshot == currentID}
		var header struct {
			Engine      string `json:"engine"`
			Database    string `json:"database"`
			ConnectorID string `json:"connector_id"`
			DemoID      string `json:"demo_id"`
		}
		if json.Unmarshal([]byte(meta), &header) == nil {
			route.Engine = header.Engine
			route.Database = header.Database
			if header.ConnectorID != "" {
				route.Engine = header.ConnectorID
			}
			if header.DemoID != "" {
				route.Engine = header.DemoID
			}
		}
		if route.Current {
			route.Tables = tables
			route.Engine = firstNonEmpty(route.Engine, engine)
			route.Database = firstNonEmpty(route.Database, database)
			seenCurrent = true
		}
		routes = append(routes, route)
	}
	if !seenCurrent {
		routes = append([]nlSchemaRoute{current}, routes...)
	}
	if len(routes) == 0 {
		return []nlSchemaRoute{current}
	}
	return routes
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
