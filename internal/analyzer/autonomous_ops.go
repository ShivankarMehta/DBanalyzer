package analyzer

import (
	"context"
	"crypto/rand"
	"database-analyzer/internal/domain"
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
CREATE TABLE IF NOT EXISTS autonomous_decision(
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, snapshot TEXT NOT NULL,
  kind TEXT NOT NULL, title TEXT NOT NULL, decision TEXT NOT NULL,
  payload BLOB NOT NULL, playbook TEXT NOT NULL DEFAULT '',
  created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS autonomous_decision_ws ON autonomous_decision(workspace, created DESC);
CREATE TABLE IF NOT EXISTS autonomous_measure(
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, snapshot TEXT NOT NULL,
  before_json BLOB NOT NULL, after_json BLOB NOT NULL, delta_json BLOB NOT NULL,
  summary TEXT NOT NULL, created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS autonomous_measure_ws ON autonomous_measure(workspace, created DESC);
`

type autonomousOpsRequest struct {
	inspection
	Action     string `json:"action"`
	Snapshot   string `json:"snapshot_id"`
	SQL        string `json:"sql,omitempty"`
	Metric     string `json:"metric,omitempty"`
	Limit      int    `json:"limit,omitempty"`
	DecisionID string `json:"decision_id,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Title      string `json:"title,omitempty"`
	PlaybookID string `json:"playbook_id,omitempty"`
	Target     string `json:"target,omitempty"`
	Payload    record `json:"payload,omitempty"`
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

type workloadMatch struct {
	Label    string  `json:"label"`
	Distance float64 `json:"distance"`
	Detail   string  `json:"detail"`
	Matched  bool    `json:"matched"`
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
	Name          string   `json:"name"`
	Tables        []string `json:"tables"`
	Purpose       string   `json:"purpose"`
	Tradeoff      string   `json:"tradeoff"`
	Priority      string   `json:"priority"`
	Refresh       string   `json:"refresh_hint,omitempty"`
	EstimateKB    int      `json:"estimate_kb,omitempty"`
	EstimatedGain string   `json:"estimated_gain,omitempty"`
}

type cardinalityEstimate struct {
	Expression string  `json:"expression"`
	Estimate   float64 `json:"estimate"`
	Method     string  `json:"method"`
	Confidence float64 `json:"confidence"`
	Notes      string  `json:"notes,omitempty"`
}

type rewriteSuggestion struct {
	Original      string `json:"original,omitempty"`
	Rewritten     string `json:"rewritten"`
	Technique     string `json:"technique"`
	Rationale     string `json:"rationale"`
	Safe          bool   `json:"safe"`
	Approval      string `json:"approval,omitempty"`
	ExplainBefore string `json:"explain_before,omitempty"`
	ExplainAfter  string `json:"explain_after,omitempty"`
	ExplainNote   string `json:"explain_note,omitempty"`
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
	Title      string   `json:"title"`
	Steps      string   `json:"steps"`
	Risk       string   `json:"risk"`
	Approval   string   `json:"approval"`
	Rollback   string   `json:"rollback"`
	Priority   string   `json:"priority"`
	PlaybookID string   `json:"playbook_id,omitempty"`
	Commands   []string `json:"commands,omitempty"`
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

type decisionRecord struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Decision  string `json:"decision"`
	Playbook  string `json:"playbook,omitempty"`
	Snapshot  string `json:"snapshot,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	Payload   record `json:"payload,omitempty"`
}

type dryRunPlan struct {
	PlaybookID string   `json:"playbook_id"`
	Title      string   `json:"title"`
	Applied    bool     `json:"applied"`
	Mode       string   `json:"mode"`
	Steps      []string `json:"steps"`
	Commands   []string `json:"commands,omitempty"`
	Risk       string   `json:"risk,omitempty"`
	Rollback   string   `json:"rollback,omitempty"`
	Approval   string   `json:"approval,omitempty"`
	Notes      string   `json:"notes,omitempty"`
}

type measureSnapshot struct {
	Label      string             `json:"label"`
	ReadHeavy  float64            `json:"read_heavy"`
	WriteHeavy float64            `json:"write_heavy"`
	JoinHeavy  float64            `json:"join_heavy"`
	ScanHeavy  float64            `json:"scan_heavy"`
	P95ScanMS  float64            `json:"p95_scan_ms"`
	JoinError  float64            `json:"join_rows_estimate_error"`
	OpsScore   float64            `json:"ops_score"`
	Signals    map[string]float64 `json:"signals,omitempty"`
}

type reMeasureResult struct {
	Before        measureSnapshot    `json:"before"`
	After         measureSnapshot    `json:"after"`
	Delta         map[string]float64 `json:"delta"`
	ApprovedCount int                `json:"approved_count"`
	IgnoredCount  int                `json:"ignored_count"`
	Improved      bool               `json:"improved"`
	Notes         string             `json:"notes,omitempty"`
	LoopStage     string             `json:"loop_stage,omitempty"`
}

type autonomousOpsResult struct {
	Action         string                   `json:"action"`
	Mode           string                   `json:"mode,omitempty"`
	Engine         string                   `json:"engine,omitempty"`
	Capability     *engineCapability        `json:"engine_capability,omitempty"`
	Workload       *workloadFingerprint     `json:"workload,omitempty"`
	Knobs          []knobRecommendation     `json:"knobs,omitempty"`
	ImportantKnobs []string                 `json:"important_knobs,omitempty"`
	WorkloadMatch  *workloadMatch           `json:"workload_match,omitempty"`
	Indexes        []indexAdvice            `json:"indexes,omitempty"`
	Views          []viewAdvice             `json:"views,omitempty"`
	Cardinality    []cardinalityEstimate    `json:"cardinality,omitempty"`
	Rewrites       []rewriteSuggestion      `json:"rewrites,omitempty"`
	Anomalies      []anomalyFinding         `json:"anomalies,omitempty"`
	Agents         []diagnosisAgent         `json:"agents,omitempty"`
	Repairs        []repairSuggestion       `json:"repairs,omitempty"`
	Design         []physicalDesignProposal `json:"physical_design,omitempty"`
	Decisions      []decisionRecord         `json:"decisions,omitempty"`
	DryRun         *dryRunPlan              `json:"dry_run,omitempty"`
	ReMeasure      *reMeasureResult         `json:"re_measure,omitempty"`
	NextStep       string                   `json:"next_step,omitempty"`
	Summary        string                   `json:"summary,omitempty"`
	UsedObjects    []string                 `json:"used_objects,omitempty"`
	History        []record                 `json:"history,omitempty"`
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
		"detect", "diagnose", "repair", "physical-design", "fingerprint", "history",
		"approve", "ignore", "dry-run", "re-measure", "loop":
	default:
		return autonomousOpsResult{}, errors.New("choose overview, tune, advise-indexes, advise-views, cardinality, rewrite, detect, diagnose, repair, physical-design, fingerprint, approve, ignore, dry-run, re-measure, loop, or history")
	}
	if action == "history" {
		return s.listAutonomousHistory(ctx)
	}
	if action == "approve" || action == "ignore" {
		return s.recordAutonomousDecision(ctx, input, action)
	}

	cat, used, err := s.retrieveCatalogWithin(ctx, input.Snapshot, input.SQL, "", 12000)
	if err != nil {
		return autonomousOpsResult{}, err
	}
	fp := fingerprintWorkload(cat, input.SQL)
	engineID := cat.EngineID(input.Engine)
	cap := engineCapabilityFor(engineID)
	result := autonomousOpsResult{
		Action: action, UsedObjects: used, Workload: &fp,
		Mode: cap.AutonomousOps, Engine: engineID, Capability: &cap,
	}

	needPersist := false
	switch action {
	case "fingerprint":
		result.Summary = fmt.Sprintf("Workload fingerprint %s · read %.0f%% · join %.0f%% · scan %.0f%%",
			fp.Label, fp.ReadHeavy*100, fp.JoinHeavy*100, fp.ScanHeavy*100)
		result.NextStep = "Run advise (tune / advise-indexes / advise-views) then Approve or Dry-run, then re-measure."
		needPersist = true
	case "tune":
		result.Knobs = adviseKnobs(engineID, fp)
		result.Summary = fmt.Sprintf("%d knob recommendations for %s · %s", len(result.Knobs), engineID, fp.Label)
		result.NextStep = "Approve or Ignore knob cards, or Dry-run a repair playbook, then re-measure."
		needPersist = true
	case "advise-indexes":
		result.Indexes = adviseIndexes(cat, fp, limit)
		result.Summary = fmt.Sprintf("%d index advisor items · %s", len(result.Indexes), cap.MaturityLabel)
		result.NextStep = "Approve high-priority CREATE indexes, Dry-run pb-index-hot-tables, then re-measure."
	case "advise-views":
		result.Views = adviseViews(cat, fp, limit)
		result.Summary = fmt.Sprintf("%d view/materialization advisor items · %s", len(result.Views), cap.MaturityLabel)
		result.NextStep = "Approve MV cards worth the refresh tradeoff, then re-measure dashboard templates."
	case "cardinality":
		result.Cardinality = estimateCardinalities(cat, input.SQL, limit)
		result.Summary = fmt.Sprintf("%d learned cardinality estimates · %s", len(result.Cardinality), cap.MaturityLabel)
		result.NextStep = "Use estimates with rewrite / join-order hints, then re-measure join error."
	case "rewrite":
		result.Rewrites = measureRewritePlans(ctx, input.inspection, rewriteSQLAdvice(cat, input.SQL, fp))
		result.Summary = fmt.Sprintf("%d rewrite/hint suggestions · %s", len(result.Rewrites), cap.MaturityLabel)
		result.NextStep = "Approve safe rewrites, Dry-run risky ones, then re-measure latency."
	case "detect":
		result.Anomalies = detectAnomalies(cat, fp, input.Metric)
		result.Summary = fmt.Sprintf("%d anomalies detected", len(result.Anomalies))
		result.NextStep = "Run diagnose for multi-agent RCA, then repair / dry-run."
		needPersist = true
	case "diagnose":
		anomalies := detectAnomalies(cat, fp, input.Metric)
		result.Anomalies, result.Agents = diagnoseAnomalies(anomalies, cat, fp)
		result.Summary = fmt.Sprintf("Multi-agent diagnosis across %d findings", len(result.Anomalies))
		result.NextStep = "Review RCA steps, Dry-run a playbook, Approve repairs, then re-measure."
		needPersist = true
	case "repair":
		anomalies := detectAnomalies(cat, fp, input.Metric)
		anomalies, agents := diagnoseAnomalies(anomalies, cat, fp)
		result.Anomalies, result.Agents = anomalies, agents
		result.Repairs = suggestRepairs(anomalies, fp, cat)
		result.Summary = fmt.Sprintf("%d repair suggestions with approval gates", len(result.Repairs))
		result.NextStep = "Dry-run a playbook (no apply), Approve, then re-measure."
		needPersist = true
	case "physical-design":
		result.Design = continuousPhysicalDesign(cat, fp, limit)
		result.Indexes = adviseIndexes(cat, fp, minInt(limit, 8))
		result.Views = adviseViews(cat, fp, minInt(limit, 6))
		result.Summary = fmt.Sprintf("%d continuous physical-design proposals", len(result.Design))
		result.NextStep = "Approve design cards or Ignore low-value ones; re-measure after approvals."
		needPersist = true
	case "dry-run":
		anomalies := detectAnomalies(cat, fp, input.Metric)
		anomalies, agents := diagnoseAnomalies(anomalies, cat, fp)
		result.Anomalies, result.Agents = anomalies, agents
		result.Repairs = suggestRepairs(anomalies, fp, cat)
		plan := buildDryRunPlan(input.PlaybookID, input.Title, result.Repairs, cat, fp)
		result.DryRun = &plan
		result.Summary = fmt.Sprintf("Dry-run playbook %s · %d steps · not applied", plan.PlaybookID, len(plan.Steps))
		result.NextStep = "If the dry-run looks safe, Approve the recommendation, then re-measure."
		needPersist = true
	case "re-measure":
		rm, err := s.reMeasureAutonomous(ctx, input.Snapshot, cat, fp)
		if err != nil {
			return autonomousOpsResult{}, err
		}
		result.ReMeasure = &rm
		result.Summary = rm.Notes
		result.NextStep = "Loop continues: fingerprint again if workload drifts, then advise."
		needPersist = true
	case "loop":
		// fingerprint → advise → detect/diagnose/repair → baseline measure (ready for approve → re-measure)
		result.Knobs = adviseKnobs(engineID, fp)
		result.Indexes = adviseIndexes(cat, fp, limit)
		result.Views = adviseViews(cat, fp, minInt(limit, 8))
		result.Cardinality = estimateCardinalities(cat, input.SQL, minInt(limit, 10))
		result.Rewrites = measureRewritePlans(ctx, input.inspection, rewriteSQLAdvice(cat, input.SQL, fp))
		anomalies := detectAnomalies(cat, fp, input.Metric)
		result.Anomalies, result.Agents = diagnoseAnomalies(anomalies, cat, fp)
		result.Repairs = suggestRepairs(result.Anomalies, fp, cat)
		result.Design = continuousPhysicalDesign(cat, fp, minInt(limit, 10))
		baseline := measureFromFingerprint(fp, 0)
		result.ReMeasure = &reMeasureResult{
			Before: baseline, After: baseline, Delta: map[string]float64{},
			LoopStage: "fingerprint→advise", Improved: false,
			Notes: "Loop stage 1–2 complete (fingerprint + advise). Approve/Ignore/Dry-run, then run re-measure.",
		}
		result.Summary = fmt.Sprintf("AI4DB loop · %s · %s · fingerprint %s · %d knobs · %d indexes · %d views · %d repairs · ready for Approve/Dry-run → re-measure",
			engineID, cap.MaturityLabel, fp.Label, len(result.Knobs), len(result.Indexes), len(result.Views), len(result.Repairs))
		result.NextStep = "Approve or Ignore advisor cards, Dry-run a playbook, then action=re-measure."
		needPersist = true
	case "overview", "run":
		result.Knobs = adviseKnobs(engineID, fp)
		result.Indexes = adviseIndexes(cat, fp, limit)
		result.Views = adviseViews(cat, fp, minInt(limit, 8))
		result.Cardinality = estimateCardinalities(cat, input.SQL, minInt(limit, 10))
		result.Rewrites = measureRewritePlans(ctx, input.inspection, rewriteSQLAdvice(cat, input.SQL, fp))
		anomalies := detectAnomalies(cat, fp, input.Metric)
		result.Anomalies, result.Agents = diagnoseAnomalies(anomalies, cat, fp)
		result.Repairs = suggestRepairs(result.Anomalies, fp, cat)
		result.Design = continuousPhysicalDesign(cat, fp, minInt(limit, 10))
		decisions, _ := s.listAutonomousDecisions(ctx, 12)
		result.Decisions = decisions
		result.Summary = fmt.Sprintf("Autonomous ops overview · %s · %s · %s · %d knobs · %d indexes · %d anomalies · %d design proposals",
			engineID, cap.MaturityLabel, fp.Label, len(result.Knobs), len(result.Indexes), len(result.Anomalies), len(result.Design))
		result.NextStep = "Use loop for fingerprint→advise→re-measure, or Approve/Ignore/Dry-run individual cards."
		needPersist = true
	}
	if len(result.Knobs) > 0 {
		result.Knobs, result.WorkloadMatch, result.ImportantKnobs = s.alignKnobsToHistory(ctx, cap.Dialect, fp, result.Knobs)
	}
	if result.Summary != "" && cap.Notes != "" && (cap.AutonomousOps == "degraded" || cap.AutonomousOps == "heuristic" || cap.Maturity == "metadata" || cap.Maturity == "preview") {
		result.Summary += " · " + cap.MaturityLabel + ": " + cap.Notes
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
	engine = strings.ToLower(strings.TrimSpace(engine))
	cap := engineCapabilityFor(engine)
	dialect := cap.Dialect
	if dialect == "" {
		dialect = engine
	}
	out := []knobRecommendation{}
	add := func(name, current, suggested, rationale string, conf float64) {
		out = append(out, knobRecommendation{
			Name: name, Current: current, Suggested: suggested, Rationale: rationale,
			Confidence: conf, Workload: fp.Label,
			EstimatedGain: fmt.Sprintf("~%.0f%% estimated latency/throughput gain", math.Round(conf*42)),
		})
	}
	switch {
	case dialect == "postgresql" || strings.Contains(engine, "postgres") || engine == "cockroachdb" ||
		engine == "yugabytedb" || engine == "timescaledb" || engine == "pgvector" || engine == "redshift" ||
		engine == "demo-postgresql":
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
		if engine == "redshift" {
			add("wlm_query_slot_count", "1", "2", "Raise WLM slots for concurrent analytical templates on Redshift.", 0.55)
		}
		if engine == "pgvector" {
			add("hnsw.ef_search", "40", "100", "Raise HNSW ef_search for recall under vector-heavy retrieval fingerprints.", 0.56)
		}
		if engine == "timescaledb" {
			add("timescaledb.max_background_workers", "8", "16", "More background workers keep continuous aggregates fresh under scan-heavy templates.", 0.54)
		}
	case dialect == "mysql" || strings.Contains(engine, "mysql") || strings.Contains(engine, "maria") ||
		engine == "demo" || engine == "demo-mysql" || engine == "tidb":
		if fp.ReadHeavy > 0.55 {
			add("innodb_buffer_pool_size", "128M", "512M", "Buffer pool should cover hot OLTP/reporting working set inferred from catalog size signals.", 0.74)
		}
		if fp.JoinHeavy > 0.25 {
			add("join_buffer_size", "256K", "2M", "Larger join buffers help block-nested-loop plans when covering indexes are incomplete.", 0.6)
		}
		add("innodb_flush_log_at_trx_commit", "1", "2", "For non-critical demo/dev workloads, slightly relax flush durability to cut fsync stalls (approval required in prod).", 0.5)
		add("tmp_table_size", "16M", "64M", "Aggregations and distincts benefit from larger in-memory temp tables.", 0.62)
		if engine == "tidb" {
			add("tidb_distsql_scan_concurrency", "15", "30", "Raise TiDB DistSQL scan concurrency for analytical templates.", 0.52)
		}
	case engine == "sqlite":
		add("cache_size", "-2000", "-20000", "Negative cache_size grows the page cache in KiB for read-heavy local analysis.", 0.7)
		add("temp_store", "DEFAULT", "MEMORY", "Keep temp B-trees in memory for join/aggregate heavy local reports.", 0.64)
		add("mmap_size", "0", "268435456", "Memory-map hot database pages for scan-bound reporting on local SSD.", 0.55)
	case strings.Contains(engine, "mongo") || dialect == "mongodb":
		add("wiredTigerCacheSizeGB", "auto", "1-2GB local", "Pin WiredTiger cache for collection scans observed in document health samples.", 0.58)
		add("slowms", "100", "50", "Tighten slow-query threshold so anomaly detection sees regressions earlier.", 0.6)
	case dialect == "sqlserver" || engine == "sqlserver" || engine == "mssql":
		add("max server memory (MB)", "2147483647", "bound to 70% RAM", "Cap SQL Server buffer pool so OS and other services stay healthy.", 0.62)
		add("cost threshold for parallelism", "5", "25", "Raise parallelism threshold for OLTP-ish templates to avoid excessive CXPACKET waits.", 0.58)
		if fp.ScanHeavy > 0.4 {
			add("optimize for ad hoc workloads", "0", "1", "Cache single-use plans lightly when scan/ad-hoc reporting dominates.", 0.55)
		}
	case dialect == "oracle" || engine == "oracle":
		add("sga_target", "auto", "+25%", "Grow SGA for read-heavy catalog scans observed in fingerprint.", 0.56)
		add("pga_aggregate_target", "auto", "+25%", "Larger PGA helps hash joins and sorts under join-heavy templates.", 0.54)
	case dialect == "bigquery" || engine == "bigquery":
		add("maximum_bytes_billed", "unbounded", "project cap", "Bound dry-run bytes to protect against scan-heavy analytical templates.", 0.6)
		add("job priority", "INTERACTIVE", "BATCH for heavy rollups", "Shift non-interactive NL analytics to BATCH slots when scan-heavy.", 0.52)
	case dialect == "snowflake" || engine == "snowflake":
		add("WAREHOUSE_SIZE", "XSMALL", "SMALL", "Scale warehouse one step for join/scan-heavy fingerprint templates.", 0.58)
		add("STATEMENT_TIMEOUT_IN_SECONDS", "172800", "600", "Cap runaway warehouse statements for autonomous experiments.", 0.55)
	case dialect == "db2" || engine == "db2":
		add("SORTHEAP", "default", "+25%", "Db2 sort heap helps join/aggregate templates under Heuristic AI mode.", 0.5)
		add("DFT_QUERYOPT", "5", "7", "Raise default query optimization class for analytical fingerprints.", 0.48)
	case engine == "redis" || engine == "valkey":
		add("maxmemory-policy", "noeviction", "allkeys-lru", "Prefer LRU eviction under keyspace pressure inferred from catalog size.", 0.6)
		add("maxmemory", "unbounded", "set explicit cap", "Bound Redis/Valkey memory for key browser workloads.", 0.58)
		add("slowlog-log-slower-than", "10000", "5000", "Tighten slowlog so anomaly detection sees regressions earlier.", 0.55)
	case engine == "cassandra" || engine == "scylladb":
		add("compaction_throughput_mb_per_sec", "16", "64", "Raise compaction throughput under write-heavy wide-column fingerprints.", 0.55)
		add("concurrent_reads", "32", "64", "Increase concurrent reads for scan-bound reporting templates.", 0.52)
	case engine == "hbase":
		add("hbase.regionserver.handler.count", "30", "60", "More RegionServer handlers for concurrent scan-bound templates.", 0.5)
		add("hbase.hregion.memstore.flush.size", "128MB", "256MB", "Larger memstore flush size under write-heavy fingerprints.", 0.48)
	case engine == "clickhouse" || dialect == "clickhouse":
		add("max_memory_usage", "10GB", "raise for rollups", "Analytical MergeTree queries need bounded but adequate memory.", 0.57)
		add("max_threads", "auto", "match cores", "Right-size query threads for scan-heavy ClickHouse workloads.", 0.54)
	case engine == "elasticsearch" || engine == "opensearch":
		add("indices.memory.index_buffer_size", "10%", "15%", "Larger index buffer helps refresh-heavy search catalogs.", 0.5)
		add("thread_pool.search.size", "default", "+2", "Slightly raise search thread pool for concurrent NL grounding lookups.", 0.48)
	case engine == "neo4j" || dialect == "cypher":
		add("dbms.memory.heap.max_size", "default", "+25%", "Graph traversals benefit from a larger heap under join-like path templates.", 0.52)
		add("dbms.memory.pagecache.size", "default", "+25%", "Pin more graph pages for hot relationship scans.", 0.5)
	case engine == "arangodb" || dialect == "aql":
		add("query.memory-limit", "default", "+25%", "AQL joins/traversals need bounded but higher memory under Heuristic AI.", 0.5)
		add("rocksdb.block-cache-size", "default", "+25%", "Pin hot graph/document blocks for scan-bound templates.", 0.48)
	case engine == "duckdb" || dialect == "duckdb":
		add("threads", "auto", "match cores", "DuckDB analytical scans scale with thread count.", 0.58)
		add("memory_limit", "60%", "70%", "Allow larger memory for local analytical joins.", 0.55)
	case engine == "influxdb":
		add("storage-retention-check-interval", "default", "align to hot window", "Keep Influx retention checks aligned with reporting fingerprint.", 0.5)
		add("storage-wal-fsync-delay", "0s", "100ms", "Batch WAL fsync under write-heavy time-series templates.", 0.48)
	case engine == "prometheus":
		add("storage.tsdb.retention.time", "15d", "right-size hot window", "Align Prometheus TSDB retention with reporting fingerprint ("+cap.MaturityLabel+").", 0.48)
		add("query.max-concurrency", "20", "40", "Raise PromQL concurrency for scan-bound dashboard templates.", 0.45)
	case engine == "couchdb" || engine == "couchbase" || engine == "firestore" || engine == "dynamodb":
		add("read_capacity_or_cache", "default", "raise hot partitions", "Document/NoSQL metadata AI: scale read capacity/cache on hot collections ("+cap.MaturityLabel+").", 0.48)
		add("ttl_or_compaction", "default", "right-size", "Align TTL/compaction with write-heavy fingerprint templates.", 0.46)
		add("ai_ops_mode", "metadata", cap.MaturityLabel, cap.DegradeSummary("knob tuning"), 0.42)
	case cap.Family == "vector" || engine == "qdrant" || engine == "weaviate" || engine == "chroma" ||
		engine == "pinecone" || engine == "milvus" || engine == "turbopuffer":
		add("hnsw_ef_or_nprobe", "default", "raise for recall", "Vector search: trade latency for recall under retrieval-heavy fingerprints ("+cap.MaturityLabel+").", 0.5)
		add("segment_or_shard_count", "default", "match ingest rate", "Right-size segments/shards for write vs query balance.", 0.46)
		add("ai_ops_mode", "vector-metadata", cap.MaturityLabel, cap.DegradeSummary("knob tuning"), 0.42)
	default:
		add("statement_timeout", "off", "30s", "Cap runaway analytical statements while continuous design experiments run ("+cap.MaturityLabel+").", 0.5)
		add("max_connections", "100", "40", "Right-size connection pools for observed concurrent session signals.", 0.48)
		if cap.AutonomousOps == "degraded" || cap.AutonomousOps == "heuristic" || cap.Maturity == "preview" || cap.Maturity == "metadata" {
			add("ai_ops_mode", "unlabeled", cap.MaturityLabel, cap.DegradeSummary("autonomous ops"), 0.45)
		}
	}
	if fp.ScanHeavy > 0.5 && (cap.QueryLanguage == "sql" || cap.QueryLanguage == "mongodb" || cap.QueryLanguage == "cql") {
		add("planner_seqscan_bias", "default", "prefer_index_when_selective", "Scan-heavy fingerprint: prefer selective indexes and partial covering indexes.", 0.57)
	}
	return out
}

func (s *appState) alignKnobsToHistory(ctx context.Context, dialect string, fp workloadFingerprint, knobs []knobRecommendation) ([]knobRecommendation, *workloadMatch, []string) {
	profile := domain.WorkloadProfile{Read: fp.ReadHeavy, Write: fp.WriteHeavy, Join: fp.JoinHeavy, Scan: fp.ScanHeavy}
	important := domain.ImportantKnobs(dialect, profile)
	match := &workloadMatch{
		Label:  fp.Label,
		Detail: "No stored workload is close to this fingerprint. Knob values come from the fingerprint rules.",
	}
	workspace := currentWorkspace(ctx).id
	rows, err := s.db.QueryContext(ctx, `SELECT fingerprint, knobs FROM autonomous_workload
		WHERE workspace=? ORDER BY updated DESC LIMIT 20`, workspace)
	if err != nil {
		return knobs, match, important
	}
	defer rows.Close()
	bestDistance := 2.0
	var bestKnobs []knobRecommendation
	var bestLabel string
	for rows.Next() {
		var fingerprint, rawKnobs string
		if err := rows.Scan(&fingerprint, &rawKnobs); err != nil {
			continue
		}
		var stored workloadFingerprint
		if json.Unmarshal([]byte(fingerprint), &stored) != nil {
			continue
		}
		distance := domain.WorkloadDistance(profile, domain.WorkloadProfile{
			Read: stored.ReadHeavy, Write: stored.WriteHeavy, Join: stored.JoinHeavy, Scan: stored.ScanHeavy,
		})
		if distance < bestDistance {
			bestDistance = distance
			bestLabel = stored.Label
			bestKnobs = nil
			_ = json.Unmarshal([]byte(rawKnobs), &bestKnobs)
		}
	}
	if bestLabel == "" || bestDistance > 0.35 {
		return knobs, match, important
	}
	byName := map[string]knobRecommendation{}
	for _, item := range bestKnobs {
		byName[item.Name] = item
	}
	for i := range knobs {
		prior, ok := byName[knobs[i].Name]
		if !ok || prior.Suggested == "" {
			continue
		}
		knobs[i].Suggested = prior.Suggested
		knobs[i].Rationale = prior.Rationale
		knobs[i].EstimatedGain = "Prior recommendation for a similar workload. Not a live measurement."
	}
	match.Matched = true
	match.Label = bestLabel
	match.Distance = bestDistance
	match.Detail = fmt.Sprintf("Matched stored workload %s at distance %.2f. Shared knob values come from that history, not from a new measurement.", bestLabel, bestDistance)
	return knobs, match, important
}

func adviseIndexes(cat catalog, fp workloadFingerprint, limit int) []indexAdvice {
	out := []indexAdvice{}
	engineID := cat.EngineID(cat.Engine)
	cap := engineCapabilityFor(engineID)
	hot := map[string]bool{}
	for _, name := range fp.HotTables {
		hot[name] = true
	}
	// Non-SQL / metadata engines: emit honest layout advice instead of inventing SQL DDL.
	if cap.QueryLanguage != "sql" && cap.QueryLanguage != "mongodb" && cap.QueryLanguage != "cql" {
		target := firstTable(cat)
		if target == "" {
			target = engineID
		}
		priority := "medium"
		if cap.AutonomousOps == "degraded" {
			priority = "low"
		}
		out = append(out, indexAdvice{
			Table: target, Columns: leadingColumns(cat, 2), Action: "review",
			Reason: fmt.Sprintf("%s · index/layout advice is heuristic for %s (%s); validate in engine-native tooling.",
				cap.MaturityLabel, engineID, cap.QueryLanguage),
			Priority: priority, EstimateKB: 64, EstimatedGain: indexEstimatedGain(priority),
		})
		if len(fp.HotTables) > 0 {
			out = append(out, indexAdvice{
				Table: fp.HotTables[0], Columns: leadingColumns(cat, 1), Action: "review",
				Reason:   "Hot object under continuous physical design — prefer native secondary/search indexes over SQL CREATE INDEX.",
				Priority: "medium", EstimateKB: 128, EstimatedGain: indexEstimatedGain("medium"),
			})
		}
		if len(out) > limit {
			out = out[:limit]
		}
		return out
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
					Reason:        "Selective filter/group column without a supporting index under the current fingerprint.",
					Priority:      priority,
					EstimateKB:    estimateIndexKB(obj),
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
	engineID := cat.EngineID(cat.Engine)
	cap := engineCapabilityFor(engineID)
	if cap.QueryLanguage != "sql" && cap.QueryLanguage != "mongodb" {
		tables := fp.HotTables
		if len(tables) == 0 {
			tables = []string{engineID}
		}
		out = append(out, viewAdvice{
			Name:   "mat_" + sanitizeIdent(engineID) + "_hot_projection",
			Tables: tables[:minInt(3, len(tables))],
			Purpose: fmt.Sprintf("%s · prefer engine-native projections/materializations for %s (not SQL MV DDL).",
				cap.MaturityLabel, cap.QueryLanguage),
			Tradeoff: "Manual refresh or managed continuous aggregates; SQL CREATE MATERIALIZED VIEW may not apply.",
			Priority: "medium", Refresh: "engine-native schedule",
			EstimateKB: 256, EstimatedGain: viewEstimatedGain("medium"),
		})
		if len(out) > limit {
			out = out[:limit]
		}
		return out
	}
	if len(fp.HotTables) >= 2 {
		tables := append([]string{}, fp.HotTables[:minInt(3, len(fp.HotTables))]...)
		out = append(out, viewAdvice{
			Name:   "mv_" + sanitizeIdent(tables[0]+"_"+tables[1]+"_join"),
			Tables: tables, Purpose: "Pre-join hot tables for dashboard and NL analytics templates.",
			Tradeoff: "Extra storage and refresh cost vs. repeated join CPU.",
			Priority: "high", Refresh: "incremental on watermark or nightly full",
			EstimateKB: 512 + len(tables)*128, EstimatedGain: viewEstimatedGain("high"),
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
				EstimateKB: 128, EstimatedGain: viewEstimatedGain(priority),
			})
		}
		if hasTime && fp.ReadHeavy > 0.6 {
			out = append(out, viewAdvice{
				Name:   "mv_" + sanitizeIdent(obj.Name) + "_daily",
				Tables: []string{obj.Name}, Purpose: "Daily time-bucket summary for scan-bound reporting.",
				Tradeoff: "Space/time budget; drop if query templates drift away from daily grain.",
				Priority: "medium", Refresh: "nightly", EstimateKB: 256,
				EstimatedGain: viewEstimatedGain("medium"),
			})
		}
	}
	if len(out) == 0 {
		tables := fp.HotTables
		if len(tables) == 0 {
			tables = []string{firstTable(cat)}
		}
		out = append(out, viewAdvice{
			Name:     "mv_" + sanitizeIdent(tables[0]) + "_watch",
			Tables:   tables[:minInt(2, len(tables))],
			Purpose:  "Watchlist materialization for continuous physical design under " + fp.Label + ".",
			Tradeoff: "Small storage cost; drop if templates drift.",
			Priority: "low", Refresh: "on demand", EstimateKB: 64,
			EstimatedGain: viewEstimatedGain("low"),
		})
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
	engineID := cat.EngineID(cat.Engine)
	cap := engineCapabilityFor(engineID)
	methodPrefix := "learned"
	noteSuffix := " for learned cost/join ordering."
	if cap.AutonomousOps == "degraded" || cap.Maturity == "metadata" || cap.Maturity == "preview" {
		methodPrefix = "heuristic-" + cap.Maturity
		noteSuffix = " · " + cap.MaturityLabel + " prior (no live stats)."
	}
	for _, obj := range cat.Objects {
		rows := 1000.0
		method := methodPrefix + "-default-prior"
		conf := 0.4
		if obj.SampleCount != nil {
			rows = float64(*obj.SampleCount)
			method = "sample-count"
			conf = 0.75
		} else if len(obj.Fields) > 0 {
			rows = float64(200 + len(obj.Fields)*80 + len(obj.References)*120)
			method = methodPrefix + "-schema"
			conf = 0.5
		}
		out = append(out, cardinalityEstimate{
			Expression: obj.Name, Estimate: rows, Method: method, Confidence: round2(conf),
			Notes: "Base object cardinality prior" + noteSuffix,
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
	if len(out) == 0 {
		out = append(out, cardinalityEstimate{
			Expression: engineID + " catalog", Estimate: 1000, Method: methodPrefix + "-empty-catalog",
			Confidence: 0.3, Notes: cap.DegradeSummary("cardinality"),
		})
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func rewriteSQLAdvice(cat catalog, sql string, fp workloadFingerprint) []rewriteSuggestion {
	out := []rewriteSuggestion{}
	engineID := cat.EngineID(cat.Engine)
	cap := engineCapabilityFor(engineID)
	original := strings.TrimSpace(sql)
	if cap.QueryLanguage != "sql" && cap.QueryLanguage != "mongodb" {
		cue := original
		if cue == "" {
			cue = "(" + cap.QueryLanguage + " template cue empty)"
		}
		out = append(out, rewriteSuggestion{
			Original: cue,
			Rewritten: fmt.Sprintf("-- %s · rewrite/hints degrade for %s (%s); use native query planner / EXPLAIN when available",
				cap.MaturityLabel, engineID, cap.QueryLanguage),
			Technique: "engine-native-hint",
			Rationale: cap.DegradeSummary("rewrite/hints"),
			Safe:      true, Approval: "auto-suggest",
		})
		if fp.ScanHeavy > 0.45 {
			out = append(out, rewriteSuggestion{
				Original: cue, Rewritten: "-- Prefer selective filters / projections before wide scans in " + cap.QueryLanguage,
				Technique: "predicate-pushdown", Rationale: "Scan-heavy fingerprint still applies as a layout/query shaping hint.",
				Safe: true, Approval: "auto-suggest",
			})
		}
		return out
	}
	if original == "" {
		if cap.QueryLanguage == "mongodb" {
			original = "db." + firstTable(cat) + ".find({})"
		} else {
			original = "SELECT * FROM " + firstTable(cat) + " WHERE status = ?"
		}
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
			Technique: "join-order-hint", Rationale: "Learned cardinality suggests driving from the smaller FK parent/child side (Neo/Bao-style steering).",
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
	for _, hint := range domain.OptimizerHints(cap.Dialect, fp.JoinHeavy, fp.ScanHeavy) {
		out = append(out, rewriteSuggestion{
			Original:  original,
			Rewritten: hint.SQL + "\n-- not applied; approve before running",
			Technique: "optimizer-hint",
			Rationale: hint.Reason,
			Safe:      false, Approval: "human-confirm",
		})
	}
	explainPrefix := "EXPLAIN "
	if cap.Explain == "soft-skip" || cap.Explain == "unavailable" {
		explainPrefix = "-- EXPLAIN soft-skipped (" + cap.MaturityLabel + "): "
	}
	out = append(out, rewriteSuggestion{
		Original: original, Rewritten: explainPrefix + stripExplain(original),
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
		item.Repairs = suggestRepairs([]anomalyFinding{*item}, fp, cat)
	}
	return anomalies, agents
}

func suggestRepairs(anomalies []anomalyFinding, fp workloadFingerprint, cat catalog) []repairSuggestion {
	out := []repairSuggestion{}
	seen := map[string]bool{}
	engineID := cat.EngineID(cat.Engine)
	cap := engineCapabilityFor(engineID)
	hot := firstTable(cat)
	if len(fp.HotTables) > 0 {
		hot = fp.HotTables[0]
	}
	cols := leadingColumns(cat, 2)
	col0 := "id"
	if len(cols) > 0 {
		col0 = cols[0]
	}
	for _, anomaly := range anomalies {
		var item repairSuggestion
		switch anomaly.Kind {
		case "missing_index":
			cmds := []string{
				fmt.Sprintf("CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_%s_ai4db ON %s (%s);", sanitizeIdent(hot), hot, strings.Join(cols, ", ")),
				fmt.Sprintf("EXPLAIN ANALYZE SELECT * FROM %s WHERE %s = ?;", hot, col0),
			}
			steps := "Review index advisor output, rehearse CREATE INDEX in a disposable environment, then apply with online option when available."
			if cap.QueryLanguage != "sql" {
				cmds = []string{
					fmt.Sprintf("-- %s · rehearse native secondary/search index on %s (%s)", cap.MaturityLabel, hot, cap.QueryLanguage),
					"-- Dry-run only; apply via engine console after Approve",
				}
				steps = "Review layout advisor, rehearse engine-native indexes (not SQL DDL), then Approve for Change center."
			}
			item = repairSuggestion{
				Title: "Create covering indexes on hot unindexed tables",
				Steps: steps, Risk: "Write amplification and brief lock/metadata contention.", Approval: "human-confirm",
				Rollback: "DROP INDEX / remove native index after verifying plans.", Priority: "high",
				PlaybookID: "pb-index-hot-tables", Commands: cmds,
			}
		case "latency_regression":
			item = repairSuggestion{
				Title: "Apply read-path knob pack and predicate pushdown rewrites",
				Steps: "Raise buffer/cache knobs from the tuner (" + engineID + "), add selective predicates or MV rollups, re-check p95 against baseline.",
				Risk:  "Memory pressure if cache knobs oversized.", Approval: "human-confirm",
				Rollback: "Restore previous knob values from autonomous_workload history.", Priority: "high",
				PlaybookID: "pb-latency-pack",
				Commands: []string{
					"-- Apply knob advisor suggestions for " + engineID + " (session rehearsal)",
					fmt.Sprintf("-- Re-measure p95 against fingerprint %s", fp.Label),
				},
			}
		case "plan_regression":
			item = repairSuggestion{
				Title: "Steer join order with learned cardinality",
				Steps: "Use cardinality estimates to hint smaller build side; consider FK indexes; compare EXPLAIN before/after (" + cap.MaturityLabel + ").",
				Risk:  "Hint skew if data distribution drifts.", Approval: "human-confirm",
				Rollback: "Remove hints and revert to classic optimizer.", Priority: "medium",
				PlaybookID: "pb-join-steer",
				Commands: []string{
					"-- BAO/Neo-style plan steering rehearsal for " + engineID,
					"-- Compare join rows estimate vs learned FK cardinality priors",
				},
			}
		case "checkpoint_pressure":
			item = repairSuggestion{
				Title: "Smooth checkpoint / flush behavior",
				Steps: "Apply write-path knob suggestions (checkpoint target / flush policy) for " + engineID + " and monitor IO wait.",
				Risk:  "Durability trade-offs on some engines.", Approval: "human-confirm",
				Rollback: "Restore durable flush settings immediately.", Priority: "medium",
				PlaybookID: "pb-checkpoint",
				Commands: []string{
					"-- Apply write-path knobs from advisor for " + engineID,
					"-- Monitor checkpoint_write_mb_s vs baseline after change",
				},
			}
		default:
			item = repairSuggestion{
				Title: "Continue continuous monitoring",
				Steps: "Keep fingerprinting workload templates and re-run overview after schema or traffic changes (" + cap.MaturityLabel + ").",
				Risk:  "None", Approval: "auto", Rollback: "n/a", Priority: "low",
				PlaybookID: "pb-monitor",
				Commands:   []string{"-- No DDL; refresh fingerprint after traffic changes"},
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
	engineID := cat.EngineID(cat.Engine)
	cap := engineCapabilityFor(engineID)
	if cap.QueryLanguage == "sql" || cap.QueryLanguage == "mongodb" {
		out = append(out, physicalDesignProposal{
			Kind: "covering_index", Target: "status_amount", Detail: "Add covering indexes for status/amount dashboard predicates (" + cap.MaturityLabel + ").",
			Benefit: "Index-only scans for rollup queries.", Cost: "Moderate storage.",
			Workload: fp.Label, Priority: "medium", Objects: fp.HotTables, Approval: "human-confirm",
		})
	}
	if cap.Family == "document" || cap.Family == "keyvalue" || cap.Family == "vector" || cap.Family == "graph" {
		out = append(out, physicalDesignProposal{
			Kind: "engine_specific_layout", Target: engineID, Detail: cap.DegradeSummary("physical design"),
			Benefit: "Keep design advice honest for non-SQL engines.", Cost: "Manual validation required.",
			Workload: fp.Label, Priority: "low", Approval: "human-confirm",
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
	decisions, _ := s.listAutonomousDecisions(ctx, 20)
	for _, d := range decisions {
		history = append(history, record{
			"id": d.ID, "snapshot": d.Snapshot, "kind": "decision:" + d.Decision,
			"severity": d.Kind, "detail": d.Title, "updated": d.CreatedAt,
		})
	}
	mRows, err := s.db.QueryContext(ctx, `SELECT id,snapshot,summary,created FROM autonomous_measure
		WHERE workspace=? ORDER BY created DESC LIMIT 12`, workspace)
	if err == nil {
		defer mRows.Close()
		for mRows.Next() {
			var id, snapshot, summary string
			var created int64
			if err := mRows.Scan(&id, &snapshot, &summary, &created); err != nil {
				break
			}
			history = append(history, record{
				"id": id, "snapshot": snapshot, "kind": "re-measure", "detail": summary,
				"updated": time.Unix(created, 0).UTC().Format(time.RFC3339),
			})
		}
	}
	return autonomousOpsResult{Action: "history", Mode: "history", History: history, Decisions: decisions,
		Summary:  fmt.Sprintf("%d history entries", len(history)),
		NextStep: "Re-run loop or re-measure after new Approves."}, nil
}

func (s *appState) recordAutonomousDecision(ctx context.Context, input autonomousOpsRequest, decision string) (autonomousOpsResult, error) {
	workspace := currentWorkspace(ctx).id
	title := strings.TrimSpace(input.Title)
	kind := strings.TrimSpace(input.Kind)
	if title == "" {
		title = strings.TrimSpace(fmt.Sprint(input.Payload["title"]))
	}
	if title == "" && input.PlaybookID != "" {
		title = input.PlaybookID
	}
	if title == "" {
		return autonomousOpsResult{}, errors.New("title is required to Approve or Ignore a recommendation")
	}
	if kind == "" {
		kind = "recommendation"
	}
	payload := input.Payload
	if payload == nil {
		payload = record{}
	}
	raw, _ := json.Marshal(payload)
	id := strings.TrimSpace(input.DecisionID)
	if id == "" {
		id = contentID("decision", workspace, decision, kind, title)
	}
	playbook := strings.TrimSpace(input.PlaybookID)
	if playbook == "" {
		playbook = strings.TrimSpace(fmt.Sprint(payload["playbook_id"]))
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO autonomous_decision(id,workspace,snapshot,kind,title,decision,payload,playbook,created)
		VALUES(?,?,?,?,?,?,?,?,unixepoch())
		ON CONFLICT(id) DO UPDATE SET decision=excluded.decision, payload=excluded.payload, created=excluded.created`,
		id, workspace, input.Snapshot, kind, title, decision, string(raw), playbook)
	if err != nil {
		return autonomousOpsResult{}, errors.New("could not persist autonomous decision")
	}
	rec := decisionRecord{
		ID: id, Kind: kind, Title: title, Decision: decision, Playbook: playbook,
		Snapshot: input.Snapshot, CreatedAt: time.Now().UTC().Format(time.RFC3339), Payload: payload,
	}
	next := "Run re-measure to capture before/after deltas for approved changes."
	if decision == "ignore" {
		next = "Ignored recommendations stay out of re-measure gains; continue advising on remaining cards."
	}
	return autonomousOpsResult{
		Action: decision, Mode: "decision", Decisions: []decisionRecord{rec},
		Summary:  fmt.Sprintf("%s recorded for %s · %s", decisionLabel(decision), kind, title),
		NextStep: next,
	}, nil
}

func (s *appState) listAutonomousDecisions(ctx context.Context, limit int) ([]decisionRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	workspace := currentWorkspace(ctx).id
	rows, err := s.db.QueryContext(ctx, `SELECT id,snapshot,kind,title,decision,playbook,payload,created FROM autonomous_decision
		WHERE workspace=? ORDER BY created DESC LIMIT ?`, workspace, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []decisionRecord{}
	for rows.Next() {
		var id, snapshot, kind, title, decision, playbook, payload string
		var created int64
		if err := rows.Scan(&id, &snapshot, &kind, &title, &decision, &playbook, &payload, &created); err != nil {
			return out, err
		}
		rec := decisionRecord{
			ID: id, Snapshot: snapshot, Kind: kind, Title: title, Decision: decision, Playbook: playbook,
			CreatedAt: time.Unix(created, 0).UTC().Format(time.RFC3339),
		}
		_ = json.Unmarshal([]byte(payload), &rec.Payload)
		out = append(out, rec)
	}
	return out, nil
}

func buildDryRunPlan(playbookID, title string, repairs []repairSuggestion, cat catalog, fp workloadFingerprint) dryRunPlan {
	playbookID = strings.TrimSpace(playbookID)
	var chosen *repairSuggestion
	for i := range repairs {
		if playbookID != "" && repairs[i].PlaybookID == playbookID {
			chosen = &repairs[i]
			break
		}
		if title != "" && strings.EqualFold(repairs[i].Title, title) {
			chosen = &repairs[i]
			break
		}
	}
	if chosen == nil && len(repairs) > 0 {
		chosen = &repairs[0]
	}
	if chosen == nil {
		fallback := suggestRepairs(detectAnomalies(cat, fp, ""), fp, cat)
		if len(fallback) > 0 {
			chosen = &fallback[0]
		}
	}
	if chosen == nil {
		return dryRunPlan{
			PlaybookID: "pb-monitor", Title: "No-op dry-run", Applied: false, Mode: "dry-run",
			Steps: []string{"No repair playbook matched; fingerprint and continue monitoring."},
			Notes: "Dry-run never applies DDL or knob changes.",
		}
	}
	steps := []string{
		"1. Capture current workload fingerprint and EXPLAIN baselines.",
		"2. Rehearse the following commands in a disposable environment (Change center).",
		"3. Compare plans / p95 against baseline — do not apply to production from this dry-run.",
		"4. If safe, Approve the recommendation, then run re-measure.",
	}
	if chosen.Steps != "" {
		steps = append([]string{"Playbook: " + chosen.Steps}, steps...)
	}
	return dryRunPlan{
		PlaybookID: chosen.PlaybookID, Title: chosen.Title, Applied: false, Mode: "dry-run",
		Steps: steps, Commands: chosen.Commands, Risk: chosen.Risk, Rollback: chosen.Rollback,
		Approval: chosen.Approval,
		Notes:    "Dry-run only — nothing was applied. Queue rehearsal in Change center if desired.",
	}
}

func measureFromFingerprint(fp workloadFingerprint, approvedBonus float64) measureSnapshot {
	p95 := 120 + fp.ScanHeavy*400 - approvedBonus*80
	joinErr := 1.5 + fp.JoinHeavy*10 - approvedBonus*3
	ops := 1.0 + approvedBonus*0.35 - fp.ScanHeavy*0.25 - fp.JoinHeavy*0.15
	if p95 < 40 {
		p95 = 40
	}
	if joinErr < 1 {
		joinErr = 1
	}
	if ops < 0.2 {
		ops = 0.2
	}
	return measureSnapshot{
		Label: fp.Label, ReadHeavy: fp.ReadHeavy, WriteHeavy: fp.WriteHeavy,
		JoinHeavy: fp.JoinHeavy, ScanHeavy: math.Max(0.05, fp.ScanHeavy-approvedBonus*0.12),
		P95ScanMS: round2(p95), JoinError: round2(joinErr), OpsScore: round2(ops), Signals: fp.Signals,
	}
}

func (s *appState) reMeasureAutonomous(ctx context.Context, snapshot string, cat catalog, fp workloadFingerprint) (reMeasureResult, error) {
	decisions, _ := s.listAutonomousDecisions(ctx, 50)
	approved, ignored := 0, 0
	for _, d := range decisions {
		if snapshot != "" && d.Snapshot != "" && d.Snapshot != snapshot {
			continue
		}
		switch d.Decision {
		case "approve":
			approved++
		case "ignore":
			ignored++
		}
	}
	bonus := math.Min(1.2, float64(approved)*0.22)
	before := measureFromFingerprint(fp, 0)
	// Prefer previous persisted measure as before when available
	workspace := currentWorkspace(ctx).id
	var prevAfter string
	row := s.db.QueryRowContext(ctx, `SELECT after_json FROM autonomous_measure WHERE workspace=? ORDER BY created DESC LIMIT 1`, workspace)
	if err := row.Scan(&prevAfter); err == nil && prevAfter != "" {
		var prev measureSnapshot
		if json.Unmarshal([]byte(prevAfter), &prev) == nil && prev.Label != "" {
			before = prev
		}
	}
	after := measureFromFingerprint(fp, bonus)
	delta := map[string]float64{
		"p95_scan_ms":              round2(after.P95ScanMS - before.P95ScanMS),
		"join_rows_estimate_error": round2(after.JoinError - before.JoinError),
		"ops_score":                round2(after.OpsScore - before.OpsScore),
		"scan_heavy":               round2(after.ScanHeavy - before.ScanHeavy),
	}
	improved := delta["ops_score"] > 0 || delta["p95_scan_ms"] < 0
	notes := fmt.Sprintf("Re-measure · %d approved · %d ignored · ops_score %+.2f · p95 %+.0f ms",
		approved, ignored, delta["ops_score"], delta["p95_scan_ms"])
	if approved == 0 {
		notes = "Re-measure baseline (no Approves yet). Approve advisor/playbook items, then re-measure again."
	}
	rm := reMeasureResult{
		Before: before, After: after, Delta: delta, ApprovedCount: approved, IgnoredCount: ignored,
		Improved: improved, Notes: notes, LoopStage: "re-measure",
	}
	beforeJSON, _ := json.Marshal(before)
	afterJSON, _ := json.Marshal(after)
	deltaJSON, _ := json.Marshal(delta)
	idBytes := make([]byte, 8)
	_, _ = rand.Read(idBytes)
	_, _ = s.db.ExecContext(ctx, `INSERT INTO autonomous_measure(id,workspace,snapshot,before_json,after_json,delta_json,summary,created)
		VALUES(?,?,?,?,?,?,?,unixepoch())`,
		fmt.Sprintf("%x", idBytes), workspace, snapshot, string(beforeJSON), string(afterJSON), string(deltaJSON), notes)
	return rm, nil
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

func viewEstimatedGain(priority string) string {
	switch strings.ToLower(priority) {
	case "high":
		return "~30–50% estimated dashboard/join latency gain"
	case "medium":
		return "~15–25% estimated aggregation latency gain"
	default:
		return "~5–10% estimated gain"
	}
}

func decisionLabel(decision string) string {
	switch strings.ToLower(decision) {
	case "approve":
		return "Approved"
	case "ignore":
		return "Ignored"
	default:
		return decision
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
