package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Lean Data/DBA multi-agent runtime (DB-GPT/ROMAS/Data Agent/CleanAgent/AutoPrep inspired).
// Planner → workers → monitor with human Approve. Reuses quality, autonomous ops, investigation.

const dataDBASchema = `
CREATE TABLE IF NOT EXISTS data_dba_run(
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, snapshot TEXT NOT NULL,
  mode TEXT NOT NULL, question TEXT NOT NULL DEFAULT '',
  plan_json BLOB NOT NULL, agents_json BLOB NOT NULL, result_json BLOB NOT NULL,
  summary TEXT NOT NULL, created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS data_dba_run_ws ON data_dba_run(workspace, created DESC);
CREATE TABLE IF NOT EXISTS data_dba_decision(
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, snapshot TEXT NOT NULL,
  kind TEXT NOT NULL, title TEXT NOT NULL, decision TEXT NOT NULL,
  payload BLOB NOT NULL, created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS data_dba_decision_ws ON data_dba_decision(workspace, created DESC);
`

type dataDBARequest struct {
	inspection
	Action   string `json:"action"`
	Snapshot string `json:"snapshot_id"`
	Mode     string `json:"mode,omitempty"`
	Question string `json:"question,omitempty"`
	Title    string `json:"title,omitempty"`
	Kind     string `json:"kind,omitempty"`
	RunID    string `json:"run_id,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Payload  record `json:"payload,omitempty"`
}

type dataDBAAgent struct {
	Role       string   `json:"role"`
	Finding    string   `json:"finding"`
	Evidence   []string `json:"evidence,omitempty"`
	Confidence float64  `json:"confidence"`
	Status     string   `json:"status"`
}

type dataDBATask struct {
	ID       string   `json:"id"`
	Role     string   `json:"role"`
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
	Status   string   `json:"status"`
	Approval string   `json:"approval,omitempty"`
	Steps    []string `json:"steps,omitempty"`
}

type prepProposal struct {
	Table      string   `json:"table"`
	Column     string   `json:"column,omitempty"`
	Kind       string   `json:"kind"`
	Action     string   `json:"action"`
	Detail     string   `json:"detail"`
	Priority   string   `json:"priority"`
	QualityRule string  `json:"quality_rule,omitempty"`
	Approval   string   `json:"approval"`
	Confidence float64  `json:"confidence"`
	QuestionAware bool  `json:"question_aware,omitempty"`
}

type dataDBAResult struct {
	Action        string                 `json:"action"`
	Mode          string                 `json:"mode,omitempty"`
	RunID         string                 `json:"run_id,omitempty"`
	Plan          []dataDBATask          `json:"plan,omitempty"`
	Agents        []dataDBAAgent         `json:"agents,omitempty"`
	Prep          []prepProposal         `json:"prep,omitempty"`
	Ops           *autonomousOpsResult   `json:"ops,omitempty"`
	Investigation *investigationResult   `json:"investigation,omitempty"`
	Report        string                 `json:"report,omitempty"`
	Decisions     []dataDBADecision      `json:"decisions,omitempty"`
	History       []record               `json:"history,omitempty"`
	UsedObjects   []string               `json:"used_objects,omitempty"`
	Summary       string                 `json:"summary,omitempty"`
	NextStep      string                 `json:"next_step,omitempty"`
	Generated     string                 `json:"generated,omitempty"`
}

type dataDBADecision struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Decision  string `json:"decision"`
	Snapshot  string `json:"snapshot,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	Payload   record `json:"payload,omitempty"`
}

func (s *appState) runDataDBAAgents(ctx context.Context, input dataDBARequest) (dataDBAResult, error) {
	action := strings.ToLower(strings.TrimSpace(input.Action))
	if action == "" {
		action = "run"
	}
	mode := normalizeDataDBAMode(input.Mode, action)
	limit := input.Limit
	if limit <= 0 {
		limit = 12
	}
	if limit > 40 {
		limit = 40
	}
	switch action {
	case "overview", "run", "plan", "prep", "clean", "monitor", "repair", "report", "approve", "ignore", "history":
	default:
		return dataDBAResult{}, errors.New("choose run, plan, prep, clean, monitor, repair, report, approve, ignore, overview, or history")
	}
	if action == "history" {
		return s.listDataDBAHistory(ctx)
	}
	if action == "approve" || action == "ignore" {
		return s.recordDataDBADecision(ctx, input, action)
	}
	if strings.TrimSpace(input.Snapshot) == "" {
		return dataDBAResult{}, errors.New("inspect a source before starting Data/DBA agents")
	}

	cat, used, err := s.retrieveCatalogWithin(ctx, input.Snapshot, input.Question, "", 12000)
	if err != nil {
		return dataDBAResult{}, err
	}
	question := strings.TrimSpace(input.Question)
	result := dataDBAResult{
		Action: action, Mode: mode, UsedObjects: used,
		Generated: time.Now().UTC().Format(time.RFC3339),
	}

	// Shared planner always runs first (lean ROMAS-style role assignment).
	plan, planner := planDataDBA(mode, question, cat, used)
	result.Plan = plan
	result.Agents = append(result.Agents, planner)

	runPrep := mode == "prep" || mode == "full" || action == "prep" || action == "clean" || action == "overview" || action == "run"
	runMonitor := mode == "monitor" || mode == "full" || action == "monitor" || action == "repair" || action == "overview" || action == "run"
	runReport := mode == "report" || mode == "full" || action == "report" || action == "overview" || action == "run"

	if action == "plan" {
		result.Summary = fmt.Sprintf("Planner drafted %d tasks for mode=%s", len(plan), mode)
		result.NextStep = "Run prep, monitor, report, or full run; Approve any high-risk tasks before applying."
		markPlanStatus(result.Plan, "done")
		if id, err := s.persistDataDBARun(ctx, input.Snapshot, result); err == nil {
			result.RunID = id
		}
		return result, nil
	}

	if runPrep && (action == "prep" || action == "clean" || action == "run" || action == "overview" || mode == "prep" || mode == "full") {
		prep, agents := proposePrepClean(cat, question, limit, action == "clean" || mode == "prep")
		result.Prep = prep
		result.Agents = append(result.Agents, agents...)
		setTaskStatus(result.Plan, "prep", "done", fmt.Sprintf("%d prep/clean proposals", len(prep)))
		setTaskStatus(result.Plan, "clean", "done", fmt.Sprintf("%d standardization proposals", countPrepKind(prep, "standardize")))
	}

	if runMonitor && (action == "monitor" || action == "repair" || action == "run" || action == "overview" || mode == "monitor" || mode == "full") {
		opsAction := "diagnose"
		if action == "repair" || mode == "monitor" {
			opsAction = "repair"
		}
		if action == "monitor" {
			opsAction = "detect"
		}
		ops, opsErr := s.runAutonomousOps(ctx, autonomousOpsRequest{
			inspection: input.inspection, Action: opsAction, Snapshot: input.Snapshot, SQL: question, Limit: limit,
		})
		if opsErr != nil {
			result.Agents = append(result.Agents, dataDBAAgent{
				Role: "monitor", Finding: opsErr.Error(), Status: "failed", Confidence: 0.2,
			})
			setTaskStatus(result.Plan, "monitor", "failed", opsErr.Error())
		} else {
			result.Ops = &ops
			monitorAgent := dataDBAAgent{
				Role: "monitor", Status: "done", Confidence: 0.78,
				Finding: fmt.Sprintf("Reused autonomous ops (%s): %d anomalies · %d repairs", ops.Action, len(ops.Anomalies), len(ops.Repairs)),
				Evidence: []string{ops.Summary, ops.NextStep},
			}
			if len(ops.Agents) > 0 {
				for _, a := range ops.Agents {
					result.Agents = append(result.Agents, dataDBAAgent{
						Role: a.Role, Finding: a.Finding, Evidence: a.Evidence, Confidence: a.Confidence, Status: "done",
					})
				}
			}
			result.Agents = append(result.Agents, monitorAgent)
			setTaskStatus(result.Plan, "monitor", "done", monitorAgent.Finding)
			setTaskStatus(result.Plan, "repair", "needs_approve", fmt.Sprintf("%d repair playbooks pending Approve", len(ops.Repairs)))
		}
	}

	if runReport && (action == "report" || action == "run" || action == "overview" || mode == "report" || mode == "full") {
		reportQ := question
		if reportQ == "" {
			reportQ = defaultDataDBAReportQuestion(mode, result)
		}
		inv, invErr := s.runInvestigation(ctx, investigationRequest{
			Action: "start", Snapshot: input.Snapshot, Question: reportQ,
			Title: "Data/DBA agent report", UseMemory: true,
		})
		if invErr != nil {
			// Soft-fail: still emit a structured report from prep/ops without blocking the run.
			result.Report = composeDataDBAReport(mode, result, nil)
			result.Agents = append(result.Agents, dataDBAAgent{
				Role: "report_worker", Finding: "Investigation unavailable; composed local report. " + invErr.Error(),
				Status: "done", Confidence: 0.55, Evidence: []string{result.Report},
			})
			setTaskStatus(result.Plan, "report", "done", "Local report composed")
		} else {
			result.Investigation = &inv
			result.Report = composeDataDBAReport(mode, result, &inv)
			result.Agents = append(result.Agents, dataDBAAgent{
				Role: "report_worker", Finding: "Packaged investigation evidence into Data/DBA report",
				Status: "done", Confidence: 0.82, Evidence: []string{trimInvestigationText(inv.Answer, 200)},
			})
			setTaskStatus(result.Plan, "report", "done", "Investigation + agent report ready")
		}
	}

	// Monitor role closes the loop: flag anything still needing human Approve.
	pending := pendingApprovals(result)
	result.Agents = append(result.Agents, dataDBAAgent{
		Role: "chief_monitor", Status: "done", Confidence: 0.9,
		Finding: fmt.Sprintf("Loop complete · %d items need human Approve before apply", pending),
		Evidence: []string{"No DDL/DML applied by agents", "Approve persists intent; Change center rehearses"},
	})
	setTaskStatus(result.Plan, "approve_gate", "needs_approve", fmt.Sprintf("%d pending approvals", pending))

	result.Summary = summarizeDataDBA(action, mode, result)
	result.NextStep = nextDataDBAStep(result)
	if id, err := s.persistDataDBARun(ctx, input.Snapshot, result); err == nil {
		result.RunID = id
	}
	return result, nil
}

func normalizeDataDBAMode(mode, action string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "prep", "clean", "monitor", "repair", "report", "full":
		if mode == "clean" {
			return "prep"
		}
		if mode == "repair" {
			return "monitor"
		}
		return mode
	}
	switch action {
	case "prep", "clean":
		return "prep"
	case "monitor", "repair":
		return "monitor"
	case "report":
		return "report"
	case "plan":
		return "full"
	default:
		return "full"
	}
}

func planDataDBA(mode, question string, cat catalog, used []string) ([]dataDBATask, dataDBAAgent) {
	tasks := []dataDBATask{
		{ID: "plan", Role: "planner", Title: "Draft role plan", Detail: "Assign prep/clean, monitor/repair, and report workers", Status: "done", Steps: []string{
			"Scope catalog objects", "Assign worker roles", "Require human Approve for risky steps",
		}},
	}
	if mode == "prep" || mode == "full" {
		tasks = append(tasks,
			dataDBATask{ID: "prep", Role: "prep_worker", Title: "Question-aware data prep", Detail: "Profile columns and propose prep steps (AutoPrep-style)", Status: "queued", Approval: "human-confirm"},
			dataDBATask{ID: "clean", Role: "clean_worker", Title: "Standardization & quality", Detail: "Propose CleanAgent-style standardization and quality checks", Status: "queued", Approval: "human-confirm"},
		)
	}
	if mode == "monitor" || mode == "full" {
		tasks = append(tasks,
			dataDBATask{ID: "monitor", Role: "monitor", Title: "Monitor & diagnose", Detail: "Reuse autonomous ops anomaly detect/diagnose", Status: "queued"},
			dataDBATask{ID: "repair", Role: "repair_worker", Title: "Repair planning", Detail: "Surface repair playbooks with Approve gates", Status: "queued", Approval: "human-confirm"},
		)
	}
	if mode == "report" || mode == "full" {
		tasks = append(tasks, dataDBATask{ID: "report", Role: "report_worker", Title: "Compose evidence report", Detail: "Reuse guided investigation for narrative + SQL evidence", Status: "queued"})
	}
	tasks = append(tasks, dataDBATask{ID: "approve_gate", Role: "chief_monitor", Title: "Human Approve gate", Detail: "Nothing applied until Approve + Change center", Status: "queued", Approval: "human-confirm"})

	evidence := []string{fmt.Sprintf("engine=%s", cat.Engine), fmt.Sprintf("objects=%d", len(cat.Objects))}
	if len(used) > 0 {
		evidence = append(evidence, "focused: "+strings.Join(used, ", "))
	}
	if question != "" {
		evidence = append(evidence, "question: "+trimInvestigationText(question, 120))
	}
	planner := dataDBAAgent{
		Role: "planner", Status: "done", Confidence: 0.88,
		Finding: fmt.Sprintf("Planned %d tasks for mode=%s (ROMAS/Data Agent roles)", len(tasks), mode),
		Evidence: evidence,
	}
	return tasks, planner
}

func proposePrepClean(cat catalog, question string, limit int, emphasizeClean bool) ([]prepProposal, []dataDBAAgent) {
	q := strings.ToLower(question)
	out := []prepProposal{}
	focus := map[string]bool{}
	for _, name := range strings.FieldsFunc(q, func(r rune) bool {
		return r == ' ' || r == ',' || r == ';' || r == '/' || r == '\\' || r == '"' || r == '\''
	}) {
		focus[strings.ToLower(name)] = true
	}

	for _, obj := range cat.Objects {
		if obj.Kind != "" && obj.Kind != "table" && obj.Kind != "collection" && obj.Kind != "view" {
			continue
		}
		tableFocus := focus[strings.ToLower(obj.Name)]
		for _, field := range obj.Fields {
			name := recordString(field, "name")
			if name == "" {
				continue
			}
			kind := strings.ToLower(recordString(field, "type"))
			lname := strings.ToLower(name)
			colFocus := tableFocus || focus[lname] || (q != "" && strings.Contains(q, lname))
			priority := "medium"
			conf := 0.62
			if colFocus {
				priority = "high"
				conf = 0.84
			}
			add := func(p prepProposal) {
				if len(out) >= limit {
					return
				}
				p.Table, p.Column = obj.Name, name
				p.Priority, p.Confidence = priority, conf
				p.Approval = "human-confirm"
				p.QuestionAware = colFocus
				out = append(out, p)
			}
			switch {
			case strings.Contains(lname, "email"):
				add(prepProposal{Kind: "standardize", Action: "normalize_email", Detail: "Lowercase and trim emails; flag invalid formats before ML/export.", QualityRule: "unexpected"})
				add(prepProposal{Kind: "quality", Action: "check_duplicates", Detail: "Run duplicate quality check on email as a business key.", QualityRule: "duplicate"})
			case strings.Contains(lname, "phone") || strings.Contains(lname, "mobile"):
				add(prepProposal{Kind: "standardize", Action: "normalize_phone", Detail: "Strip punctuation and normalize to E.164-like digits where possible.", QualityRule: "unexpected"})
			case strings.Contains(lname, "status") || strings.Contains(lname, "state") || strings.Contains(lname, "type"):
				add(prepProposal{Kind: "standardize", Action: "canonicalize_enum", Detail: "Map synonyms to a closed vocabulary; quality-check unexpected values.", QualityRule: "unexpected"})
			case strings.Contains(lname, "date") || strings.Contains(lname, "time") || strings.HasPrefix(kind, "timestamp") || kind == "date":
				add(prepProposal{Kind: "quality", Action: "freshness_check", Detail: "Add a stale-row quality check for operational freshness.", QualityRule: "stale"})
			case strings.Contains(lname, "amount") || strings.Contains(lname, "total") || strings.Contains(lname, "price") || strings.Contains(kind, "numeric") || strings.Contains(kind, "decimal") || strings.Contains(kind, "money"):
				add(prepProposal{Kind: "prep", Action: "impute_or_flag_nulls", Detail: "Flag missing numeric measures; impute only after Approve for training sets.", QualityRule: "missing"})
			case strings.Contains(lname, "id") && !strings.Contains(lname, "uuid"):
				add(prepProposal{Kind: "quality", Action: "check_missing_keys", Detail: "Ensure join keys are populated before prep/ETL.", QualityRule: "missing"})
			default:
				if emphasizeClean || colFocus {
					add(prepProposal{Kind: "prep", Action: "profile_and_trim", Detail: "Profile null rate and trim whitespace; annotate semantic type for catalog enrichment.", QualityRule: "missing"})
				}
			}
			if len(out) >= limit {
				break
			}
		}
		if len(out) >= limit {
			break
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].QuestionAware != out[j].QuestionAware {
			return out[i].QuestionAware
		}
		return priorityRank(out[i].Priority) < priorityRank(out[j].Priority)
	})
	if len(out) > limit {
		out = out[:limit]
	}

	agents := []dataDBAAgent{
		{
			Role: "prep_worker", Status: "done", Confidence: 0.8,
			Finding: fmt.Sprintf("Proposed %d question-aware prep steps (AutoPrep-style)", countPrepKind(out, "prep")+countQuestionAware(out)),
			Evidence: samplePrepEvidence(out, "prep"),
		},
		{
			Role: "clean_worker", Status: "done", Confidence: 0.8,
			Finding: fmt.Sprintf("Proposed %d standardization/quality actions (CleanAgent-style)", countPrepKind(out, "standardize")+countPrepKind(out, "quality")),
			Evidence: samplePrepEvidence(out, "standardize"),
		},
	}
	return out, agents
}

func priorityRank(p string) int {
	switch strings.ToLower(p) {
	case "high":
		return 0
	case "medium":
		return 1
	default:
		return 2
	}
}

func countPrepKind(items []prepProposal, kind string) int {
	n := 0
	for _, item := range items {
		if item.Kind == kind {
			n++
		}
	}
	return n
}

func countQuestionAware(items []prepProposal) int {
	n := 0
	for _, item := range items {
		if item.QuestionAware {
			n++
		}
	}
	return n
}

func samplePrepEvidence(items []prepProposal, kind string) []string {
	out := []string{}
	for _, item := range items {
		if kind != "" && item.Kind != kind && !(kind == "prep" && item.QuestionAware) {
			continue
		}
		out = append(out, fmt.Sprintf("%s.%s · %s", item.Table, item.Column, item.Action))
		if len(out) >= 4 {
			break
		}
	}
	return out
}

func markPlanStatus(plan []dataDBATask, status string) {
	for i := range plan {
		if plan[i].ID != "approve_gate" {
			plan[i].Status = status
		}
	}
}

func setTaskStatus(plan []dataDBATask, id, status, detail string) {
	for i := range plan {
		if plan[i].ID == id {
			plan[i].Status = status
			if detail != "" {
				plan[i].Detail = detail
			}
			return
		}
	}
}

func pendingApprovals(result dataDBAResult) int {
	n := 0
	for _, p := range result.Prep {
		if p.Approval == "human-confirm" && (p.Priority == "high" || p.Kind == "standardize") {
			n++
		}
	}
	if result.Ops != nil {
		n += len(result.Ops.Repairs)
		for _, a := range result.Ops.Anomalies {
			n += len(a.Repairs)
		}
	}
	for _, t := range result.Plan {
		if t.Status == "needs_approve" {
			n++
		}
	}
	return n
}

func defaultDataDBAReportQuestion(mode string, result dataDBAResult) string {
	switch mode {
	case "prep":
		return "Summarize data quality and preparation risks for the main business tables."
	case "monitor":
		return "Summarize database anomalies and recommended repair playbooks."
	default:
		if len(result.Prep) > 0 {
			return "Summarize prep/clean findings and the highest-priority data quality risks."
		}
		return "Summarize database health, quality risks, and recommended next actions."
	}
}

func composeDataDBAReport(mode string, result dataDBAResult, inv *investigationResult) string {
	var b strings.Builder
	b.WriteString("# Data/DBA agent report\n")
	b.WriteString(fmt.Sprintf("Mode: %s\n", mode))
	if len(result.Agents) > 0 {
		b.WriteString("\n## Agent roles\n")
		for _, a := range result.Agents {
			b.WriteString(fmt.Sprintf("- **%s** (%s, conf %.2f): %s\n", a.Role, a.Status, a.Confidence, a.Finding))
		}
	}
	if len(result.Prep) > 0 {
		b.WriteString("\n## Prep / clean proposals\n")
		for i, p := range result.Prep {
			if i >= 8 {
				b.WriteString(fmt.Sprintf("- … %d more\n", len(result.Prep)-8))
				break
			}
			flag := ""
			if p.QuestionAware {
				flag = " [question-aware]"
			}
			b.WriteString(fmt.Sprintf("- %s.%s · %s/%s · %s%s\n", p.Table, p.Column, p.Kind, p.Action, p.Detail, flag))
		}
	}
	if result.Ops != nil {
		b.WriteString("\n## Monitor / repair\n")
		b.WriteString(result.Ops.Summary + "\n")
		if result.Ops.NextStep != "" {
			b.WriteString("Next: " + result.Ops.NextStep + "\n")
		}
	}
	if inv != nil {
		b.WriteString("\n## Investigation evidence\n")
		if inv.Answer != "" {
			b.WriteString(inv.Answer + "\n")
		}
		if inv.SQL != "" {
			b.WriteString("\n```sql\n" + inv.SQL + "\n```\n")
		}
	}
	b.WriteString("\n## Human gate\nNothing is applied until Approve; rehearsal stays in Change center / autonomous ops Dry-run.\n")
	return b.String()
}

func summarizeDataDBA(action, mode string, result dataDBAResult) string {
	return fmt.Sprintf("Data/DBA agents · %s · mode=%s · %d plan steps · %d agents · %d prep · ops=%v · report=%v",
		action, mode, len(result.Plan), len(result.Agents), len(result.Prep), result.Ops != nil, result.Report != "")
}

func nextDataDBAStep(result dataDBAResult) string {
	if len(result.Prep) > 0 {
		return "Review prep/clean cards, Approve high-priority standardization, then run quality checks or Open Autonomous ops for repairs."
	}
	if result.Ops != nil && (len(result.Ops.Repairs) > 0 || len(result.Ops.Anomalies) > 0) {
		return "Dry-run a repair playbook in Autonomous ops, Approve, then re-measure."
	}
	if result.Report != "" {
		return "Share the report, or continue with Guided investigation for follow-up questions."
	}
	return "Run prep, monitor, or full mode against an inspected snapshot."
}

func (s *appState) persistDataDBARun(ctx context.Context, snapshot string, result dataDBAResult) (string, error) {
	workspace := currentWorkspace(ctx).id
	id := strings.TrimSpace(result.RunID)
	if id == "" {
		raw := make([]byte, 8)
		_, _ = rand.Read(raw)
		id = fmt.Sprintf("%x", raw)
	}
	plan, _ := json.Marshal(result.Plan)
	agents, _ := json.Marshal(result.Agents)
	payload, _ := json.Marshal(record{
		"prep": result.Prep, "report": result.Report, "summary": result.Summary,
		"mode": result.Mode, "used_objects": result.UsedObjects,
	})
	_, err := s.db.ExecContext(ctx, `INSERT INTO data_dba_run(id,workspace,snapshot,mode,question,plan_json,agents_json,result_json,summary,created)
		VALUES(?,?,?,?,?,?,?,?,?,unixepoch())`,
		id, workspace, snapshot, result.Mode, "", string(plan), string(agents), string(payload), result.Summary)
	if err != nil {
		return "", err
	}
	return id, nil
}

func (s *appState) recordDataDBADecision(ctx context.Context, input dataDBARequest, decision string) (dataDBAResult, error) {
	workspace := currentWorkspace(ctx).id
	title := strings.TrimSpace(input.Title)
	kind := strings.TrimSpace(input.Kind)
	if title == "" {
		title = strings.TrimSpace(fmt.Sprint(input.Payload["title"]))
	}
	if title == "" {
		title = strings.TrimSpace(fmt.Sprint(input.Payload["action"]))
	}
	if title == "" {
		return dataDBAResult{}, errors.New("title is required to Approve or Ignore a Data/DBA recommendation")
	}
	if kind == "" {
		kind = "prep"
	}
	payload := input.Payload
	if payload == nil {
		payload = record{}
	}
	raw, _ := json.Marshal(payload)
	id := contentID("data-dba", workspace, decision, kind, title)
	_, err := s.db.ExecContext(ctx, `INSERT INTO data_dba_decision(id,workspace,snapshot,kind,title,decision,payload,created)
		VALUES(?,?,?,?,?,?,?,unixepoch())
		ON CONFLICT(id) DO UPDATE SET decision=excluded.decision, payload=excluded.payload, created=excluded.created`,
		id, workspace, input.Snapshot, kind, title, decision, string(raw))
	if err != nil {
		return dataDBAResult{}, errors.New("could not persist Data/DBA decision")
	}
	rec := dataDBADecision{
		ID: id, Kind: kind, Title: title, Decision: decision, Snapshot: input.Snapshot,
		CreatedAt: time.Now().UTC().Format(time.RFC3339), Payload: payload,
	}
	next := "Approved intent recorded. Rehearse via quality checks / Autonomous ops Dry-run / Change center — agents do not apply DDL."
	if decision == "ignore" {
		next = "Ignored proposals stay out of the active prep set; re-run planners when the catalog changes."
	}
	return dataDBAResult{
		Action: decision, Mode: "decision", Decisions: []dataDBADecision{rec},
		Summary:  fmt.Sprintf("%s recorded for %s · %s", decisionLabel(decision), kind, title),
		NextStep: next,
	}, nil
}

func (s *appState) listDataDBAHistory(ctx context.Context) (dataDBAResult, error) {
	workspace := currentWorkspace(ctx).id
	history := []record{}
	rows, err := s.db.QueryContext(ctx, `SELECT id,snapshot,mode,summary,created FROM data_dba_run
		WHERE workspace=? ORDER BY created DESC LIMIT 20`, workspace)
	if err != nil {
		return dataDBAResult{}, errors.New("could not read Data/DBA run history")
	}
	defer rows.Close()
	for rows.Next() {
		var id, snapshot, mode, summary string
		var created int64
		if err := rows.Scan(&id, &snapshot, &mode, &summary, &created); err != nil {
			return dataDBAResult{}, err
		}
		history = append(history, record{
			"id": id, "snapshot": snapshot, "kind": "run", "mode": mode, "detail": summary,
			"updated": time.Unix(created, 0).UTC().Format(time.RFC3339),
		})
	}
	dRows, err := s.db.QueryContext(ctx, `SELECT id,snapshot,kind,title,decision,created FROM data_dba_decision
		WHERE workspace=? ORDER BY created DESC LIMIT 20`, workspace)
	decisions := []dataDBADecision{}
	if err == nil {
		defer dRows.Close()
		for dRows.Next() {
			var id, snapshot, kind, title, decision string
			var created int64
			if err := dRows.Scan(&id, &snapshot, &kind, &title, &decision, &created); err != nil {
				break
			}
			rec := dataDBADecision{
				ID: id, Kind: kind, Title: title, Decision: decision, Snapshot: snapshot,
				CreatedAt: time.Unix(created, 0).UTC().Format(time.RFC3339),
			}
			decisions = append(decisions, rec)
			history = append(history, record{
				"id": id, "snapshot": snapshot, "kind": "decision:" + decision,
				"detail": title, "mode": kind, "updated": rec.CreatedAt,
			})
		}
	}
	return dataDBAResult{
		Action: "history", Mode: "history", History: history, Decisions: decisions,
		Summary:  fmt.Sprintf("%d Data/DBA history entries", len(history)),
		NextStep: "Re-run full mode or Approve remaining prep/repair cards.",
	}, nil
}
