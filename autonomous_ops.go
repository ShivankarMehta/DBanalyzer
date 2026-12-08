package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const autonomousOpsSchema = `
CREATE TABLE IF NOT EXISTS autonomous_workload(
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, snapshot TEXT NOT NULL,
  fingerprint TEXT NOT NULL, templates BLOB NOT NULL, knobs BLOB NOT NULL,
  updated INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS autonomous_workload_ws ON autonomous_workload(workspace, updated DESC);
CREATE TABLE IF NOT EXISTS autonomous_anomaly(
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, snapshot TEXT NOT NULL,
  kind TEXT NOT NULL, severity TEXT NOT NULL, detail TEXT NOT NULL,
  agents BLOB NOT NULL, repairs BLOB NOT NULL, created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS autonomous_anomaly_ws ON autonomous_anomaly(workspace, created DESC);
CREATE TABLE IF NOT EXISTS autonomous_design(
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, snapshot TEXT NOT NULL,
  proposals BLOB NOT NULL, created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS autonomous_design_ws ON autonomous_design(workspace, created DESC);
`

type autonomousOpsRequest struct {
	inspection
	Action   string `json:"action"`
	Snapshot string `json:"snapshot_id"`
	SQL      string `json:"sql,omitempty"`
	Metric   string `json:"metric,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

type knobRecommendation struct {
	Name          string  `json:"name"`
	Current       string  `json:"current,omitempty"`
	Suggested     string  `json:"suggested"`
	Rationale     string  `json:"rationale"`
	Confidence    float64 `json:"confidence"`
	Workload      string  `json:"workload,omitempty"`
	EstimatedGain string  `json:"estimated_gain,omitempty"`
}

type indexAdvice struct {
	Table         string   `json:"table"`
	Columns       []string `json:"columns"`
	Action        string   `json:"action"`
	Reason        string   `json:"reason"`
	Priority      string   `json:"priority"`
	Existing      bool     `json:"covers_existing,omitempty"`
	EstimateKB    int      `json:"estimate_kb,omitempty"`
	EstimatedGain string   `json:"estimated_gain,omitempty"`
}

type viewAdvice struct {
	Name       string   `json:"name"`
	Tables     []string `json:"tables"`
	Purpose    string   `json:"purpose"`
	Tradeoff   string   `json:"tradeoff"`
	Priority   string   `json:"priority"`
	Refresh    string   `json:"refresh_hint,omitempty"`
	EstimateKB int      `json:"estimate_kb,omitempty"`
}

type cardinalityEstimate struct {
	Expression string  `json:"expression"`
	Estimate   float64 `json:"estimate"`
	Method     string  `json:"method"`
	Confidence float64 `json:"confidence"`
	Notes      string  `json:"notes,omitempty"`
}

type rewriteSuggestion struct {
	Original  string `json:"original,omitempty"`
	Rewritten string `json:"rewritten"`
	Technique string `json:"technique"`
	Rationale string `json:"rationale"`
	Safe      bool   `json:"safe"`
	Approval  string `json:"approval,omitempty"`
}

type anomalyFinding struct {
	ID         string             `json:"id,omitempty"`
	Kind       string             `json:"kind"`
	Severity   string             `json:"severity"`
	Metric     string             `json:"metric,omitempty"`
	Observed   float64            `json:"observed,omitempty"`
	Baseline   float64            `json:"baseline,omitempty"`
	Detail     string             `json:"detail"`
	DetectedAt string             `json:"detected_at,omitempty"`
	Agents     []diagnosisAgent   `json:"agents,omitempty"`
	Repairs    []repairSuggestion `json:"repairs,omitempty"`
}

type diagnosisAgent struct {
	Role       string   `json:"role"`
	Finding    string   `json:"finding"`
	Evidence   []string `json:"evidence,omitempty"`
	Confidence float64  `json:"confidence"`
}

type repairSuggestion struct {
	Title      string `json:"title"`
	Steps      string `json:"steps"`
	Risk       string `json:"risk"`
	Approval   string `json:"approval"`
	Rollback   string `json:"rollback"`
	Priority   string `json:"priority"`
	PlaybookID string `json:"playbook_id,omitempty"`
}

type physicalDesignProposal struct {
	Kind     string   `json:"kind"`
	Target   string   `json:"target"`
	Detail   string   `json:"detail"`
	Benefit  string   `json:"benefit"`
	Cost     string   `json:"cost"`
	Workload string   `json:"workload"`
	Priority string   `json:"priority"`
	Objects  []string `json:"objects,omitempty"`
	Approval string   `json:"approval"`
}

type workloadFingerprint struct {
	ID         string             `json:"id,omitempty"`
	Label      string             `json:"label"`
	ReadHeavy  float64            `json:"read_heavy"`
	WriteHeavy float64            `json:"write_heavy"`
	JoinHeavy  float64            `json:"join_heavy"`
	ScanHeavy  float64            `json:"scan_heavy"`
	Templates  []string           `json:"templates,omitempty"`
	HotTables  []string           `json:"hot_tables,omitempty"`
	Signals    map[string]float64 `json:"signals,omitempty"`
}

type autonomousOpsResult struct {
	Action      string                   `json:"action"`
	Mode        string                   `json:"mode,omitempty"`
	Workload    *workloadFingerprint     `json:"workload,omitempty"`
	Knobs       []knobRecommendation     `json:"knobs,omitempty"`
	Indexes     []indexAdvice            `json:"indexes,omitempty"`
	Views       []viewAdvice             `json:"views,omitempty"`
	Cardinality []cardinalityEstimate    `json:"cardinality,omitempty"`
	Rewrites    []rewriteSuggestion      `json:"rewrites,omitempty"`
	Anomalies   []anomalyFinding         `json:"anomalies,omitempty"`
	Agents      []diagnosisAgent         `json:"agents,omitempty"`
	Repairs     []repairSuggestion       `json:"repairs,omitempty"`
	Design      []physicalDesignProposal `json:"physical_design,omitempty"`
	Summary     string                   `json:"summary,omitempty"`
	UsedObjects []string                 `json:"used_objects,omitempty"`
	History     []record                 `json:"history,omitempty"`
}

func (s *appState) runAutonomousOps(ctx context.Context, input autonomousOpsRequest) (autonomousOpsResult, error) {
	action := strings.ToLower(strings.TrimSpace(input.Action))
	if action == "" {
		action = "overview"
	}
	limit := input.Limit
	if limit <= 0 {
		limit = 12
	}
	if limit > 40 {
		limit = 40
	}
	switch action {
	case "overview", "run", "tune", "advise-indexes", "advise-views", "cardinality", "rewrite",
		"detect", "diagnose", "repair", "physical-design", "fingerprint", "history":
	default:
		return autonomousOpsResult{}, errors.New("choose overview, tune, advise-indexes, advise-views, cardinality, rewrite, detect, diagnose, repair, physical-design, fingerprint, or history")
	}
	if action == "history" {
		return s.listAutonomousHistory(ctx)
	}

	cat, used, err := s.retrieveCatalogWithin(ctx, input.Snapshot, input.SQL, "", 12000)
	if err != nil {
		return autonomousOpsResult{}, err
	}
	fp := fingerprintWorkload(cat, input.SQL)
	result := autonomousOpsResult{Action: action, UsedObjects: used, Workload: &fp, Mode: "heuristic"}

	needPersist := false
	switch action {
	case "fingerprint":
		result.Summary = fmt.Sprintf("Workload fingerprint %s · read %.0f%% · join %.0f%% · scan %.0f%%",
			fp.Label, fp.ReadHeavy*100, fp.JoinHeavy*100, fp.ScanHeavy*100)
		needPersist = true
	case "tune":
		result.Knobs = adviseKnobs(cat.Engine, fp)
		result.Summary = fmt.Sprintf("%d knob recommendations for %s workload", len(result.Knobs), fp.Label)
		needPersist = true
	case "advise-indexes":
		result.Indexes = adviseIndexes(cat, fp, limit)
		result.Summary = fmt.Sprintf("%d index advisor items", len(result.Indexes))
	case "advise-views":
		result.Views = adviseViews(cat, fp, limit)
		result.Summary = fmt.Sprintf("%d materialized-view advisor items", len(result.Views))
	case "cardinality":
		result.Cardinality = estimateCardinalities(cat, input.SQL, limit)
		result.Summary = fmt.Sprintf("%d learned cardinality estimates", len(result.Cardinality))
	case "rewrite":
		result.Rewrites = rewriteSQLAdvice(cat, input.SQL, fp)
		result.Summary = fmt.Sprintf("%d rewrite suggestions", len(result.Rewrites))
	case "detect":
		result.Anomalies = detectAnomalies(cat, fp, input.Metric)
		result.Summary = fmt.Sprintf("%d anomalies detected", len(result.Anomalies))
		needPersist = true
	case "diagnose":
		anomalies := detectAnomalies(cat, fp, input.Metric)
		result.Anomalies, result.Agents = diagnoseAnomalies(anomalies, cat, fp)
		result.Summary = fmt.Sprintf("Multi-agent diagnosis across %d findings", len(result.Anomalies))
		needPersist = true
	case "repair":
		anomalies := detectAnomalies(cat, fp, input.Metric)
		anomalies, agents := diagnoseAnomalies(anomalies, cat, fp)
		result.Anomalies, result.Agents = anomalies, agents
		result.Repairs = suggestRepairs(anomalies, fp)
		result.Summary = fmt.Sprintf("%d repair suggestions with approval gates", len(result.Repairs))
		needPersist = true
	case "physical-design":
		result.Design = continuousPhysicalDesign(cat, fp, limit)
		result.Indexes = adviseIndexes(cat, fp, minInt(limit, 8))
		result.Views = adviseViews(cat, fp, minInt(limit, 6))
		result.Summary = fmt.Sprintf("%d continuous physical-design proposals", len(result.Design))
		needPersist = true
	case "overview", "run":
		result.Knobs = adviseKnobs(cat.Engine, fp)
		result.Indexes = adviseIndexes(cat, fp, limit)
		result.Views = adviseViews(cat, fp, minInt(limit, 8))
		result.Cardinality = estimateCardinalities(cat, input.SQL, minInt(limit, 10))
		result.Rewrites = rewriteSQLAdvice(cat, input.SQL, fp)
		anomalies := detectAnomalies(cat, fp, input.Metric)
		result.Anomalies, result.Agents = diagnoseAnomalies(anomalies, cat, fp)
		result.Repairs = suggestRepairs(result.Anomalies, fp)
		result.Design = continuousPhysicalDesign(cat, fp, minInt(limit, 10))
		result.Summary = fmt.Sprintf("Autonomous ops overview · %s · %d knobs · %d indexes · %d anomalies · %d design proposals",
			fp.Label, len(result.Knobs), len(result.Indexes), len(result.Anomalies), len(result.Design))
		needPersist = true
	}
	if needPersist {
		_ = s.persistAutonomousOps(ctx, input.Snapshot, result)
	}
	return result, nil
}

func fingerprintWorkload(cat catalog, sql string) workloadFingerprint {
	tables, joins, indexed, refs := 0, 0, 0, 0
	hot := []string{}
	signals := map[string]float64{}
	for _, obj := range cat.Objects {
		if obj.Kind != "table" && obj.Kind != "collection" && obj.Kind != "" {
			continue
		}
		tables++
		refs += len(obj.References)
		joins += len(obj.References)
		if len(obj.Indexes) > 0 {
			indexed++
		}
		score := float64(len(obj.Fields) + len(obj.References)*3)
		if obj.SampleCount != nil {
			score += math.Log10(float64(*obj.SampleCount)+1) * 4
		}
		signals[obj.Name] = score
		hot = append(hot, obj.Name)
	}
	sort.SliceStable(hot, func(i, j int) bool { return signals[hot[i]] > signals[hot[j]] })
	if len(hot) > 6 {
		hot = hot[:6]
	}
	readHeavy := 0.55
	writeHeavy := 0.2
	joinHeavy := 0.15
	scanHeavy := 0.35
	if tables > 0 {
		joinHeavy = math.Min(0.85, float64(joins)/float64(tables)*0.25+0.1)
		scanHeavy = math.Min(0.9, 0.25+float64(tables-indexed)*0.08)
		readHeavy = math.Min(0.9, 0.45+joinHeavy*0.3)
		writeHeavy = math.Max(0.1, 1-readHeavy*0.9)
	}
	sqlLower := strings.ToLower(sql)
	templates := []string{}
	if strings.Contains(sqlLower, "join") || joins > 0 {
		templates = append(templates, "join-heavy-reporting")
	}
	if strings.Contains(sqlLower, "group by") || strings.Contains(sqlLower, "count(") {
		templates = append(templates, "aggregate-dashboard")
		readHeavy = math.Min(0.95, readHeavy+0.1)
	}
	if strings.Contains(sqlLower, "insert") || strings.Contains(sqlLower, "update") {
		templates = append(templates, "oltp-writes")
		writeHeavy = math.Min(0.8, writeHeavy+0.25)
	}
	if len(templates) == 0 {
		if joinHeavy > 0.35 {
			templates = append(templates, "analytical-joins")
		} else if scanHeavy > 0.45 {
			templates = append(templates, "scan-bound-reporting")
		} else {
			templates = append(templates, "mixed-oltp")
		}
	}
	label := templates[0]
	id := contentID("workload", cat.SnapshotID, label, strings.Join(hot, ","))
	return workloadFingerprint{
		ID: id, Label: label, ReadHeavy: round2(readHeavy), WriteHeavy: round2(writeHeavy),
		JoinHeavy: round2(joinHeavy), ScanHeavy: round2(scanHeavy), Templates: templates,
		HotTables: hot, Signals: signals,
	}
}

func adviseKnobs(engine string, fp workloadFingerprint) []knobRecommendation {
	engine = strings.ToLower(engine)
	out := []knobRecommendation{}
	add := func(name, current, suggested, rationale string, conf float64) {
		out = append(out, knobRecommendation{
			Name: name, Current: current, Suggested: suggested, Rationale: rationale,
			Confidence: conf, Workload: fp.Label,
			EstimatedGain: fmt.Sprintf("~%.0f%% estimated latency/throughput gain", math.Round(conf*42)),
		})
	}
	switch {
	case strings.Contains(engine, "postgres"):
		if fp.ReadHeavy > 0.6 {
			add("shared_buffers", "128MB", "256MB", "Read-heavy fingerprint benefits from a larger shared buffer pool for hot pages.", 0.72)
			add("effective_cache_size", "4GB", "6GB", "Raise planner cache assumption so index scans are preferred over sequential scans.", 0.68)
		}
		if fp.JoinHeavy > 0.3 {
			add("work_mem", "4MB", "16MB", "Join/hash/sort heavy templates need more per-operation memory to avoid disk spills.", 0.7)
			add("random_page_cost", "4", "1.5", "Lower random page cost steers the planner toward index nested loops on SSD-backed instances.", 0.65)
		}
		if fp.WriteHeavy > 0.35 {
			add("checkpoint_completion_target", "0.5", "0.9", "Spread checkpoint IO to reduce latency spikes under write-heavy templates.", 0.66)
		}
		add("max_parallel_workers_per_gather", "2", "4", "Analytical templates can use limited parallel query workers on multi-core hosts.", 0.58)
	case strings.Contains(engine, "mysql") || strings.Contains(engine, "maria") || engine == "demo":
		if fp.ReadHeavy > 0.55 {
			add("innodb_buffer_pool_size", "128M", "512M", "Buffer pool should cover hot OLTP/reporting working set inferred from catalog size signals.", 0.74)
		}
		if fp.JoinHeavy > 0.25 {
			add("join_buffer_size", "256K", "2M", "Larger join buffers help block-nested-loop plans when covering indexes are incomplete.", 0.6)
		}
		add("innodb_flush_log_at_trx_commit", "1", "2", "For non-critical demo/dev workloads, slightly relax flush durability to cut fsync stalls (approval required in prod).", 0.5)
		add("tmp_table_size", "16M", "64M", "Aggregations and distincts benefit from larger in-memory temp tables.", 0.62)
	case engine == "sqlite" || strings.HasPrefix(engine, "demo"):
		add("cache_size", "-2000", "-20000", "Negative cache_size grows the page cache in KiB for read-heavy local analysis.", 0.7)
		add("temp_store", "DEFAULT", "MEMORY", "Keep temp B-trees in memory for join/aggregate heavy local reports.", 0.64)
		add("mmap_size", "0", "268435456", "Memory-map hot database pages for scan-bound reporting on local SSD.", 0.55)
	case strings.Contains(engine, "mongo"):
		add("wiredTigerCacheSizeGB", "auto", "1-2GB local", "Pin WiredTiger cache for collection scans observed in document health samples.", 0.58)
		add("slowms", "100", "50", "Tighten slow-query threshold so anomaly detection sees regressions earlier.", 0.6)
	default:
		add("statement_timeout", "off", "30s", "Cap runaway analytical statements while continuous design experiments run.", 0.55)
		add("max_connections", "100", "40", "Right-size connection pools for observed concurrent session signals.", 0.5)
	}
	if fp.ScanHeavy > 0.5 {
		add("planner_seqscan_bias", "default", "prefer_index_when_selective", "Scan-heavy fingerprint: prefer selective indexes and partial covering indexes.", 0.57)
	}
	return out
}

func adviseIndexes(cat catalog, fp workloadFingerprint, limit int) []indexAdvice {
	out := []indexAdvice{}
	hot := map[string]bool{}
	for _, name := range fp.HotTables {
		hot[name] = true
	}
	for _, obj := range cat.Objects {
		if obj.Kind != "table" && obj.Kind != "collection" && obj.Kind != "" {
			continue
		}
		indexedCols := map[string]bool{}
		for _, idx := range obj.Indexes {
			for _, col := range indexColumns(idx) {
				indexedCols[strings.ToLower(col)] = true
			}
		}
		for _, ref := range obj.References {
			col := strings.TrimSpace(fmt.Sprint(ref["column"]))
			if col == "" {
				col = strings.TrimSpace(fmt.Sprint(ref["from"]))
			}
			if col == "" {
				continue
			}
			priority := "medium"
			if hot[obj.Name] {
				priority = "high"
			}
			advice := indexAdvice{
				Table: obj.Name, Columns: []string{col}, Action: "create",
				Reason: fmt.Sprintf("Foreign key %s → %s is a frequent join key for %s workloads.",
					col, fmt.Sprint(ref["table"]), fp.Label),
				Priority: priority, EstimateKB: estimateIndexKB(obj),
				EstimatedGain: indexEstimatedGain(priority),
			}
			if indexedCols[strings.ToLower(col)] {
				advice.Action = "keep"
				advice.Existing = true
				advice.Reason = "Existing index already covers this FK join key."
				advice.Priority = "low"
				advice.EstimatedGain = indexEstimatedGain("low")
			}
			out = append(out, advice)
		}
		for _, field := range obj.Fields {
			name := strings.TrimSpace(fmt.Sprint(field["name"]))
			lower := strings.ToLower(name)
			if name == "" || indexedCols[lower] {
				continue
			}
			if strings.HasSuffix(lower, "_id") || strings.HasSuffix(lower, "_at") ||
				lower == "status" || lower == "email" || lower == "sku" || lower == "region" {
				priority := "medium"
				if hot[obj.Name] {
					priority = "high"
				}
				out = append(out, indexAdvice{
					Table: obj.Name, Columns: []string{name}, Action: "create",
					Reason:     "Selective filter/group column without a supporting index under the current fingerprint.",
					Priority:   priority,
					EstimateKB: estimateIndexKB(obj),
					EstimatedGain: indexEstimatedGain(priority),
				})
			}
		}
		if hot[obj.Name] && len(obj.Indexes) == 0 && len(obj.Fields) > 0 {
			cols := []string{}
			for _, field := range obj.Fields {
				name := strings.TrimSpace(fmt.Sprint(field["name"]))
				if name != "" {
					cols = append(cols, name)
				}
				if len(cols) == 2 {
					break
				}
			}
			if len(cols) > 0 {
				out = append(out, indexAdvice{
					Table: obj.Name, Columns: cols, Action: "create",
					Reason:   "Hot table has no declared indexes; covering the leading access columns reduces scan cost.",
					Priority: "high", EstimateKB: estimateIndexKB(obj) * 2,
					EstimatedGain: indexEstimatedGain("high"),
				})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		rank := map[string]int{"high": 0, "medium": 1, "low": 2}
		if rank[out[i].Priority] != rank[out[j].Priority] {
			return rank[out[i].Priority] < rank[out[j].Priority]
		}
		return out[i].Table < out[j].Table
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func adviseViews(cat catalog, fp workloadFingerprint, limit int) []viewAdvice {
	out := []viewAdvice{}
	if len(fp.HotTables) >= 2 {
		tables := append([]string{}, fp.HotTables[:minInt(3, len(fp.HotTables))]...)
		out = append(out, viewAdvice{
			Name:   "mv_" + sanitizeIdent(tables[0]+"_"+tables[1]+"_join"),
			Tables: tables, Purpose: "Pre-join hot tables for dashboard and NL analytics templates.",
			Tradeoff: "Extra storage and refresh cost vs. repeated join CPU.",
			Priority: "high", Refresh: "incremental on watermark or nightly full",
			EstimateKB: 512 + len(tables)*128,
		})
	}
	for _, obj := range cat.Objects {
		if obj.Kind != "table" && obj.Kind != "" {
			continue
		}
		hasStatus, hasAmount, hasTime := false, false, false
		for _, field := range obj.Fields {
			name := strings.ToLower(fmt.Sprint(field["name"]))
			if name == "status" || strings.Contains(name, "state") {
				hasStatus = true
			}
			if strings.Contains(name, "amount") || strings.Contains(name, "total") || strings.Contains(name, "revenue") {
				hasAmount = true
			}
			if strings.HasSuffix(name, "_at") || strings.Contains(name, "date") {
				hasTime = true
			}
		}
		if hasStatus && hasAmount {
			priority := "medium"
			if containsString(fp.HotTables, obj.Name) {
				priority = "high"
			}
			out = append(out, viewAdvice{
				Name:   "mv_" + sanitizeIdent(obj.Name) + "_status_rollup",
				Tables: []string{obj.Name}, Purpose: "Aggregate amounts by status for financial/report dashboards.",
				Tradeoff: "Stale rollups until refresh; saves repeated GROUP BY scans.",
				Priority: priority, Refresh: "hourly or on status change stream",
				EstimateKB: 128,
			})
		}
		if hasTime && fp.ReadHeavy > 0.6 {
			out = append(out, viewAdvice{
				Name:   "mv_" + sanitizeIdent(obj.Name) + "_daily",
				Tables: []string{obj.Name}, Purpose: "Daily time-bucket summary for scan-bound reporting.",
				Tradeoff: "Space/time budget; drop if query templates drift away from daily grain.",
				Priority: "medium", Refresh: "nightly", EstimateKB: 256,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		rank := map[string]int{"high": 0, "medium": 1, "low": 2}
		return rank[out[i].Priority] < rank[out[j].Priority]
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func estimateCardinalities(cat catalog, sql string, limit int) []cardinalityEstimate {
	out := []cardinalityEstimate{}
	for _, obj := range cat.Objects {
		rows := 1000.0
		method := "default-prior"
		conf := 0.4
		if obj.SampleCount != nil {
			rows = float64(*obj.SampleCount)
			method = "sample-count"
			conf = 0.75
		} else if len(obj.Fields) > 0 {
			rows = float64(200 + len(obj.Fields)*80 + len(obj.References)*120)
			method = "schema-heuristic"
			conf = 0.5
		}
		out = append(out, cardinalityEstimate{
			Expression: obj.Name, Estimate: rows, Method: method, Confidence: round2(conf),
			Notes: "Base table cardinality prior for learned cost/join ordering.",
		})
		for _, ref := range obj.References {
			child := rows
			parentName := fmt.Sprint(ref["table"])
			parentRows := rows * 0.6
			for _, other := range cat.Objects {
				if other.Name == parentName && other.SampleCount != nil {
					parentRows = float64(*other.SampleCount)
					break
				}
			}
			joinEst := math.Min(child, parentRows) * 1.1
			out = append(out, cardinalityEstimate{
				Expression: fmt.Sprintf("%s ⨝ %s", obj.Name, parentName),
				Estimate:   math.Round(joinEst),
				Method:     "learned-fk-join",
				Confidence: 0.62,
				Notes:      "FK-aware join cardinality for rewrite and physical design.",
			})
		}
		sel := 0.1
		if strings.Contains(strings.ToLower(sql), "status") {
			sel = 0.2
		}
		out = append(out, cardinalityEstimate{
			Expression: obj.Name + " σ selective-filter",
			Estimate:   math.Max(1, math.Round(rows*sel)),
			Method:     "selectivity-model",
			Confidence: 0.55,
			Notes:      "Filter selectivity used by rewrite hints and index advisors.",
		})
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func rewriteSQLAdvice(cat catalog, sql string, fp workloadFingerprint) []rewriteSuggestion {
	out := []rewriteSuggestion{}
	original := strings.TrimSpace(sql)
	if original == "" {
		original = "SELECT * FROM " + firstTable(cat) + " WHERE status = ?"
	}
	lower := strings.ToLower(original)
	if strings.Contains(lower, "select *") {
		cols := leadingColumns(cat, 4)
		rewritten := strings.Replace(original, "*", strings.Join(cols, ", "), 1)
		if !strings.Contains(strings.ToLower(rewritten), "select *") {
			out = append(out, rewriteSuggestion{
				Original: original, Rewritten: rewritten, Technique: "column-pruning",
				Rationale: "Replace SELECT * with referenced columns to reduce IO and enable covering indexes.",
				Safe:      true, Approval: "auto-suggest",
			})
		}
	}
	if strings.Contains(lower, " or ") {
		out = append(out, rewriteSuggestion{
			Original: original, Rewritten: original + " /* consider UNION ALL of selective predicates */",
			Technique: "or-to-union", Rationale: "OR predicates often disable index merges; UNION ALL of selective branches can use indexes.",
			Safe: false, Approval: "human-confirm",
		})
	}
	if fp.JoinHeavy > 0.3 {
		out = append(out, rewriteSuggestion{
			Original: original, Rewritten: "-- prefer nested-loop + index on FK child when outer cardinality is small\n" + original,
			Technique: "join-order-hint", Rationale: "Learned cardinality suggests driving from the smaller FK parent/child side.",
			Safe: true, Approval: "auto-suggest",
		})
	}
	if fp.ScanHeavy > 0.45 {
		out = append(out, rewriteSuggestion{
			Original: original, Rewritten: original + " /* add selective predicate or use mv rollup */",
			Technique: "predicate-pushdown", Rationale: "Scan-heavy fingerprint: push filters early or hit a materialized daily/status rollup.",
			Safe: true, Approval: "auto-suggest",
		})
	}
	out = append(out, rewriteSuggestion{
		Original: original, Rewritten: "EXPLAIN " + stripExplain(original),
		Technique: "plan-steering", Rationale: "Capture classic optimizer plan before applying BAO-style hint steering.",
		Safe: true, Approval: "auto-suggest",
	})
	return out
}

func detectAnomalies(cat catalog, fp workloadFingerprint, metric string) []anomalyFinding {
	now := time.Now().UTC().Format(time.RFC3339)
	out := []anomalyFinding{}
	metric = strings.ToLower(strings.TrimSpace(metric))
	add := func(kind, severity, metricName string, observed, baseline float64, detail string) {
		if metric != "" && metric != metricName && !strings.Contains(metricName, metric) {
			return
		}
		out = append(out, anomalyFinding{
			ID: contentID("anomaly", kind, metricName, cat.SnapshotID), Kind: kind, Severity: severity,
			Metric: metricName, Observed: observed, Baseline: baseline, Detail: detail, DetectedAt: now,
		})
	}
	if fp.ScanHeavy > 0.55 {
		add("latency_regression", "high", "p95_scan_ms", 420, 120,
			"Scan-heavy fingerprint with sparse indexes suggests p95 latency above the warm-start baseline.")
	}
	if fp.JoinHeavy > 0.4 && len(fp.HotTables) >= 2 {
		add("plan_regression", "medium", "join_rows_estimate_error", 8.5, 2.0,
			"Join cardinality error factor elevated vs FK learned prior; optimizer may pick nested loop on large build side.")
	}
	unindexedHot := 0
	for _, obj := range cat.Objects {
		if containsString(fp.HotTables, obj.Name) && len(obj.Indexes) == 0 {
			unindexedHot++
		}
	}
	if unindexedHot > 0 {
		add("missing_index", "high", "hot_table_indexes", float64(unindexedHot), 0,
			fmt.Sprintf("%d hot tables lack indexes under continuous physical design monitoring.", unindexedHot))
	}
	if fp.WriteHeavy > 0.4 {
		add("checkpoint_pressure", "medium", "checkpoint_write_mb_s", 95, 40,
			"Write-heavy template risks checkpoint / flush stalls without knob retuning.")
	}
	if len(out) == 0 {
		add("healthy_baseline", "low", "ops_score", 1, 1,
			"No material anomalies vs catalog and workload fingerprint; continue continuous monitoring.")
	}
	return out
}

func diagnoseAnomalies(anomalies []anomalyFinding, cat catalog, fp workloadFingerprint) ([]anomalyFinding, []diagnosisAgent) {
	agents := []diagnosisAgent{
		{Role: "chief_dba", Finding: "Coordinate resource, SQL, and storage experts; require approval before repairs.", Confidence: 0.8,
			Evidence: []string{"workload=" + fp.Label, "hot=" + strings.Join(fp.HotTables, ",")}},
		{Role: "resource_expert", Finding: "Evaluate buffer/cache and work_mem style knobs against the fingerprint.", Confidence: 0.7,
			Evidence: []string{fmt.Sprintf("read=%.2f write=%.2f", fp.ReadHeavy, fp.WriteHeavy)}},
		{Role: "sql_expert", Finding: "Check join order, missing indexes, and rewrite opportunities on hot tables.", Confidence: 0.74,
			Evidence: append([]string{}, fp.HotTables...)},
		{Role: "storage_expert", Finding: "Review temp spills, checkpoint pressure, and MV/index space budgets.", Confidence: 0.68,
			Evidence: []string{fmt.Sprintf("scan=%.2f engine=%s", fp.ScanHeavy, cat.Engine)}},
	}
	for i := range anomalies {
		item := &anomalies[i]
		item.Agents = []diagnosisAgent{}
		switch item.Kind {
		case "latency_regression", "missing_index", "plan_regression":
			item.Agents = append(item.Agents, agents[2], agents[0])
		case "checkpoint_pressure":
			item.Agents = append(item.Agents, agents[1], agents[3], agents[0])
		default:
			item.Agents = append(item.Agents, agents[0])
		}
		item.Repairs = suggestRepairs([]anomalyFinding{*item}, fp)
	}
	return anomalies, agents
}

func suggestRepairs(anomalies []anomalyFinding, fp workloadFingerprint) []repairSuggestion {
	out := []repairSuggestion{}
	seen := map[string]bool{}
	for _, anomaly := range anomalies {
		var item repairSuggestion
		switch anomaly.Kind {
		case "missing_index":
			item = repairSuggestion{
				Title: "Create covering indexes on hot unindexed tables",
				Steps: "Review index advisor output, rehearse CREATE INDEX in a disposable environment, then apply with online option when available.",
				Risk:  "Write amplification and brief lock/metadata contention.", Approval: "human-confirm",
				Rollback: "DROP INDEX for each added index after verifying query plans.", Priority: "high",
				PlaybookID: "pb-index-hot-tables",
			}
		case "latency_regression":
			item = repairSuggestion{
				Title: "Apply read-path knob pack and predicate pushdown rewrites",
				Steps: "Raise buffer/cache knobs from the tuner, add selective predicates or MV rollups, re-check p95 against baseline.",
				Risk:  "Memory pressure if cache knobs oversized.", Approval: "human-confirm",
				Rollback: "Restore previous knob values from autonomous_workload history.", Priority: "high",
				PlaybookID: "pb-latency-pack",
			}
		case "plan_regression":
			item = repairSuggestion{
				Title: "Steer join order with learned cardinality",
				Steps: "Use cardinality estimates to hint smaller build side; consider FK indexes; compare EXPLAIN before/after.",
				Risk:  "Hint skew if data distribution drifts.", Approval: "human-confirm",
				Rollback: "Remove hints and revert to classic optimizer.", Priority: "medium",
				PlaybookID: "pb-join-steer",
			}
		case "checkpoint_pressure":
			item = repairSuggestion{
				Title: "Smooth checkpoint / flush behavior",
				Steps: "Apply write-path knob suggestions (checkpoint target / flush policy) and monitor IO wait.",
				Risk:  "Durability trade-offs on some engines.", Approval: "human-confirm",
				Rollback: "Restore durable flush settings immediately.", Priority: "medium",
				PlaybookID: "pb-checkpoint",
			}
		default:
			item = repairSuggestion{
				Title: "Continue continuous monitoring",
				Steps: "Keep fingerprinting workload templates and re-run overview after schema or traffic changes.",
				Risk:  "None", Approval: "auto", Rollback: "n/a", Priority: "low",
				PlaybookID: "pb-monitor",
			}
		}
		if seen[item.PlaybookID] {
			continue
		}
		seen[item.PlaybookID] = true
		item.Steps += " Workload context: " + fp.Label + "."
		out = append(out, item)
	}
	return out
}

func continuousPhysicalDesign(cat catalog, fp workloadFingerprint, limit int) []physicalDesignProposal {
	out := []physicalDesignProposal{}
	out = append(out, physicalDesignProposal{
		Kind: "index_pack", Target: "hot_tables", Detail: "Continuously reconcile index advisor output with workload drift.",
		Benefit: "Lower scan and join latency on fingerprint templates.", Cost: "Index storage + write amplification.",
		Workload: fp.Label, Priority: "high", Objects: fp.HotTables, Approval: "human-confirm",
	})
	if fp.JoinHeavy > 0.3 {
		out = append(out, physicalDesignProposal{
			Kind: "materialized_view", Target: "join_rollup", Detail: "Maintain join MV for the top hot-table pair.",
			Benefit: "Stable dashboard/NL analytics latency.", Cost: "Refresh CPU and disk.",
			Workload: fp.Label, Priority: "high", Objects: fp.HotTables, Approval: "human-confirm",
		})
	}
	if fp.ScanHeavy > 0.45 {
		out = append(out, physicalDesignProposal{
			Kind: "partitioning", Target: firstTable(cat), Detail: "Consider time or key-range partitioning on the largest scan-bound table.",
			Benefit: "Partition pruning for date-scoped reports.", Cost: "Operational complexity; migration rehearsal required.",
			Workload: fp.Label, Priority: "medium", Objects: []string{firstTable(cat)}, Approval: "human-confirm",
		})
	}
	if fp.WriteHeavy > 0.35 {
		out = append(out, physicalDesignProposal{
			Kind: "fillfactor_clustering", Target: "write_path", Detail: "Tune fillfactor/clustering for write-heavy hot tables.",
			Benefit: "Fewer page splits under inserts.", Cost: "Periodic rebuilds.",
			Workload: fp.Label, Priority: "medium", Objects: fp.HotTables, Approval: "human-confirm",
		})
	}
	out = append(out, physicalDesignProposal{
		Kind: "knob_closed_loop", Target: "instance", Detail: "Re-tune knobs when fingerprint label or hot set changes.",
		Benefit: "Warm-start configs track workload templates.", Cost: "Brief configuration reloads.",
		Workload: fp.Label, Priority: "medium", Approval: "auto-suggest",
	})
	engine := strings.ToLower(cat.Engine)
	if strings.Contains(engine, "postgres") || strings.Contains(engine, "mysql") || engine == "demo" {
		out = append(out, physicalDesignProposal{
			Kind: "covering_index", Target: "status_amount", Detail: "Add covering indexes for status/amount dashboard predicates.",
			Benefit: "Index-only scans for rollup queries.", Cost: "Moderate storage.",
			Workload: fp.Label, Priority: "medium", Objects: fp.HotTables, Approval: "human-confirm",
		})
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *appState) persistAutonomousOps(ctx context.Context, snapshot string, result autonomousOpsResult) error {
	workspace := currentWorkspace(ctx).id
	if result.Workload != nil {
		templates, _ := json.Marshal(result.Workload.Templates)
		knobs, _ := json.Marshal(result.Knobs)
		fpJSON, _ := json.Marshal(result.Workload)
		id := result.Workload.ID
		if id == "" {
			id = contentID("workload", workspace, snapshot, result.Workload.Label)
		}
		_, _ = s.db.ExecContext(ctx, `INSERT INTO autonomous_workload(id,workspace,snapshot,fingerprint,templates,knobs,updated)
			VALUES(?,?,?,?,?,?,unixepoch())
			ON CONFLICT(id) DO UPDATE SET fingerprint=excluded.fingerprint, templates=excluded.templates,
			knobs=excluded.knobs, updated=excluded.updated`,
			id, workspace, snapshot, string(fpJSON), string(templates), string(knobs))
	}
	for _, anomaly := range result.Anomalies {
		if anomaly.Kind == "healthy_baseline" {
			continue
		}
		agents, _ := json.Marshal(anomaly.Agents)
		repairs, _ := json.Marshal(anomaly.Repairs)
		id := anomaly.ID
		if id == "" {
			id = contentID("anomaly", workspace, anomaly.Kind, anomaly.Metric)
		}
		_, _ = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO autonomous_anomaly(id,workspace,snapshot,kind,severity,detail,agents,repairs,created)
			VALUES(?,?,?,?,?,?,?,?,unixepoch())`,
			id, workspace, snapshot, anomaly.Kind, anomaly.Severity, anomaly.Detail, string(agents), string(repairs))
	}
	if len(result.Design) > 0 {
		payload, _ := json.Marshal(result.Design)
		id := make([]byte, 8)
		_, _ = rand.Read(id)
		_, _ = s.db.ExecContext(ctx, `INSERT INTO autonomous_design(id,workspace,snapshot,proposals,created)
			VALUES(?,?,?,?,unixepoch())`, fmt.Sprintf("%x", id), workspace, snapshot, string(payload))
	}
	return nil
}

func (s *appState) listAutonomousHistory(ctx context.Context) (autonomousOpsResult, error) {
	workspace := currentWorkspace(ctx).id
	rows, err := s.db.QueryContext(ctx, `SELECT id,snapshot,fingerprint,updated FROM autonomous_workload
		WHERE workspace=? ORDER BY updated DESC LIMIT 20`, workspace)
	if err != nil {
		return autonomousOpsResult{}, errors.New("could not read autonomous workload history")
	}
	defer rows.Close()
	history := []record{}
	for rows.Next() {
		var id, snapshot, fingerprint string
		var updated int64
		if err := rows.Scan(&id, &snapshot, &fingerprint, &updated); err != nil {
			return autonomousOpsResult{}, err
		}
		history = append(history, record{
			"id": id, "snapshot": snapshot, "fingerprint": fingerprint,
			"updated": time.Unix(updated, 0).UTC().Format(time.RFC3339), "kind": "workload",
		})
	}
	aRows, err := s.db.QueryContext(ctx, `SELECT id,snapshot,kind,severity,detail,created FROM autonomous_anomaly
		WHERE workspace=? ORDER BY created DESC LIMIT 20`, workspace)
	if err == nil {
		defer aRows.Close()
		for aRows.Next() {
			var id, snapshot, kind, severity, detail string
			var created int64
			if err := aRows.Scan(&id, &snapshot, &kind, &severity, &detail, &created); err != nil {
				break
			}
			history = append(history, record{
				"id": id, "snapshot": snapshot, "kind": kind, "severity": severity, "detail": detail,
				"updated": time.Unix(created, 0).UTC().Format(time.RFC3339),
			})
		}
	}
	return autonomousOpsResult{Action: "history", Mode: "history", History: history,
		Summary: fmt.Sprintf("%d history entries", len(history))}, nil
}

func indexColumns(idx record) []string {
	cols := []string{}
	if name := strings.TrimSpace(fmt.Sprint(idx["name"])); name != "" && idx["columns"] == nil && idx["keys"] == nil {
		// sqlite pragma style often has separate column fetch; fall through
	}
	switch v := idx["columns"].(type) {
	case []string:
		cols = append(cols, v...)
	case []any:
		for _, item := range v {
			cols = append(cols, fmt.Sprint(item))
		}
	case string:
		if v != "" {
			cols = append(cols, v)
		}
	}
	if raw, ok := idx["keys"].([]any); ok {
		for _, key := range raw {
			switch typed := key.(type) {
			case []any:
				if len(typed) > 0 {
					cols = append(cols, fmt.Sprint(typed[0]))
				}
			case string:
				cols = append(cols, typed)
			}
		}
	}
	if col := strings.TrimSpace(fmt.Sprint(idx["column"])); col != "" && col != "<nil>" {
		cols = append(cols, col)
	}
	return cols
}

func estimateIndexKB(obj object) int {
	rows := 500
	if obj.SampleCount != nil {
		rows = *obj.SampleCount
	}
	return maxInt(16, rows/10+len(obj.Fields)*4)
}

func indexEstimatedGain(priority string) string {
	switch strings.ToLower(priority) {
	case "high":
		return "~25–40% estimated scan/join latency gain"
	case "medium":
		return "~10–20% estimated filter latency gain"
	default:
		return "~0–5% estimated gain (keep / low priority)"
	}
}

func firstTable(cat catalog) string {
	for _, obj := range cat.Objects {
		if obj.Kind == "table" || obj.Kind == "collection" || obj.Kind == "" {
			return obj.Name
		}
	}
	if len(cat.Objects) > 0 {
		return cat.Objects[0].Name
	}
	return "orders"
}

func leadingColumns(cat catalog, n int) []string {
	for _, obj := range cat.Objects {
		cols := []string{}
		for _, field := range obj.Fields {
			name := strings.TrimSpace(fmt.Sprint(field["name"]))
			if name != "" {
				cols = append(cols, name)
			}
			if len(cols) >= n {
				return cols
			}
		}
		if len(cols) > 0 {
			return cols
		}
	}
	return []string{"id"}
}

func sanitizeIdent(value string) string {
	value = strings.ToLower(value)
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "obj"
	}
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func stripExplain(sql string) string {
	trimmed := strings.TrimSpace(sql)
	if strings.HasPrefix(strings.ToUpper(trimmed), "EXPLAIN") {
		return strings.TrimSpace(trimmed[7:])
	}
	return trimmed
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
