package analyzer

import (
	"context"
	"errors"
	"strings"
	"time"
)

type investigationRequest struct {
	Action    string `json:"action"`
	Snapshot  string `json:"snapshot_id"`
	Question  string `json:"question"`
	RunID     string `json:"run_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Step      int    `json:"step,omitempty"`
	Title     string `json:"title,omitempty"`
	UseMemory bool   `json:"use_memory,omitempty"`
}

type investigationStep struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Evidence any    `json:"evidence,omitempty"`
}

type investigationResult struct {
	RunID     string              `json:"run_id,omitempty"`
	SessionID string              `json:"session_id,omitempty"`
	Title     string              `json:"title"`
	Question  string              `json:"question"`
	Steps     []investigationStep `json:"steps"`
	Answer    string              `json:"answer,omitempty"`
	SQL       string              `json:"sql,omitempty"`
	Chart     string              `json:"chart,omitempty"`
	Evidence  any                 `json:"evidence,omitempty"`
	Memory    []string            `json:"memory,omitempty"`
	Turns     []record            `json:"turns,omitempty"`
	Handoff   string              `json:"handoff_id,omitempty"`
	Generated string              `json:"generated,omitempty"`
}

func (s *appState) runInvestigation(ctx context.Context, input investigationRequest) (investigationResult, error) {
	result := investigationResult{Question: strings.TrimSpace(input.Question), Title: strings.TrimSpace(input.Title), SessionID: strings.TrimSpace(input.SessionID)}
	if input.Action == "handoff" {
		if input.RunID == "" {
			return result, errors.New("choose an investigation run to hand off")
		}
		step := input.Step
		if step <= 0 {
			step = 1
		}
		out, err := s.agentCheckpointAction(ctx, checkpointRequest{
			Action: "submit", Run: input.RunID, Step: step,
		}, true)
		if err != nil {
			return result, err
		}
		if rec, ok := out.(record); ok {
			result.Handoff, _ = rec["id"].(string)
		}
		result.RunID = input.RunID
		result.Steps = []investigationStep{{ID: "handoff", Label: "Handoff", Status: "done", Detail: "Checkpoint shared with workspace agents"}}
		return result, nil
	}
	if result.Question == "" || len(result.Question) > 500 {
		return result, errors.New("enter an investigation question up to 500 characters")
	}
	if input.Snapshot == "" {
		return result, errors.New("inspect a source before starting an investigation")
	}
	if result.Title == "" {
		result.Title = "Investigation"
	}
	switch input.Action {
	case "", "start", "continue":
		return s.startInvestigation(ctx, input, result)
	default:
		return result, errors.New("choose start, continue, or handoff")
	}
}

func (s *appState) investigationMemory(ctx context.Context, input investigationRequest) []string {
	notes := []string{}
	if input.SessionID != "" {
		prior, err := s.nlAnalyticsTurns(ctx, input.SessionID)
		if err == nil {
			for _, turn := range prior.Turns {
				q, _ := turn["question"].(string)
				a, _ := turn["answer"].(string)
				if q != "" {
					notes = append(notes, "Prior Q: "+q)
				}
				if a != "" {
					notes = append(notes, "Prior A: "+trimInvestigationText(a, 240))
				}
			}
		}
	}
	if input.UseMemory {
		items, err := s.agentMemory(ctx, agentMemoryRequest{Action: "list"})
		if err == nil {
			for _, item := range items {
				notes = append(notes, item.Title+": "+item.Text)
			}
		}
	}
	if len(notes) > 12 {
		notes = notes[len(notes)-12:]
	}
	return notes
}

func trimInvestigationText(value string, limit int) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…"
}

func (s *appState) startInvestigation(ctx context.Context, input investigationRequest, result investigationResult) (investigationResult, error) {
	steps := []investigationStep{
		{ID: "plan", Label: "Draft investigation plan", Status: "running"},
		{ID: "schema", Label: "Ground in schema", Status: "queued"},
		{ID: "evidence", Label: "Collect evidence", Status: "queued"},
		{ID: "answer", Label: "Compose answer", Status: "queued"},
		{ID: "checkpoint", Label: "Optional checkpoint", Status: "queued"},
	}
	memory := s.investigationMemory(ctx, input)
	result.Memory = memory
	started, err := s.agentCheckpointAction(ctx, checkpointRequest{
		Action: "start", Title: result.Title,
	}, true)
	if err == nil {
		if rec, ok := started.(record); ok {
			result.RunID, _ = rec["run_id"].(string)
		}
	}
	glossary := s.relevantGlossary(ctx, input.Snapshot, result.Question)
	docs, _ := s.relevantContext(ctx, input.Snapshot, result.Question)
	scoped, names, err := s.retrieveCatalog(ctx, input.Snapshot, contextSearch(glossarySearch(result.Question, glossary), docs), "")
	if err != nil {
		steps[0].Status, steps[0].Detail = "failed", err.Error()
		result.Steps = steps
		return result, err
	}
	planDetail := "Plan: inspect relevant objects, draft a read-only report when possible, then summarize with evidence."
	if input.Action == "continue" || input.SessionID != "" {
		planDetail = "Multi-turn continue: reuse session memory, collect SQL evidence, and update the report."
	}
	steps[0].Status = "done"
	steps[0].Detail = planDetail
	steps[1].Status = "running"
	if len(names) == 0 {
		steps[1].Status, steps[1].Detail = "failed", "No matching schema objects"
		result.Steps = steps
		return result, errors.New("which table or metric should this investigation use?")
	}
	steps[1].Status = "done"
	steps[1].Detail = "Consulted: " + strings.Join(names, ", ")
	steps[1].Evidence = names
	steps[2].Status = "running"
	var evidence any
	question := result.Question
	if len(memory) > 0 {
		question = result.Question + "\n\nPrior investigation context:\n" + strings.Join(memory, "\n")
	}
	nlReq := nlAnalyticsRequest{
		Action: "ask", Snapshot: input.Snapshot, Question: question,
		Session: input.SessionID, Execute: true, MaxLoops: 3,
	}
	if meta, metaErr := s.catalogMeta(ctx, input.Snapshot); metaErr == nil {
		nlReq.Engine = meta.Engine
		nlReq.ConnectorID = meta.ConnectorID
	}
	nl, nlErr := s.runNLAnalytics(ctx, nlReq)
	if nlErr == nil {
		result.SessionID = nl.SessionID
		result.Turns = nl.Turns
		result.SQL = nl.SQL
		result.Chart = nl.Chart
		if nl.Evidence != nil {
			evidence = record{
				"plan": nl.Plan, "rows": nl.Evidence.Rows, "sql": nl.Evidence.SQL,
				"mongosh": nl.Evidence.Mongosh, "limited": nl.Evidence.Limited, "headers": nl.Evidence.Headers,
				"chart": nl.Chart, "corrections": nl.Corrections,
			}
			result.Evidence = evidence
			steps[2].Status = "done"
			steps[2].Detail = "Collected SQL evidence with self-correcting NL analytics"
			steps[2].Evidence = evidence
		}
		if nl.Answer != "" {
			result.Answer = nl.Answer
		}
	}
	if steps[2].Status != "done" && len(scoped.Objects) > 0 {
		table := scoped.Objects[0].Name
		draft, draftErr := s.draftFromSnapshot(ctx, reportDraftInput{Snapshot: input.Snapshot, Description: result.Question, Table: table, Glossary: glossary})
		if draftErr == nil && draft.Plan != nil {
			reportInput := reportInput{Snapshot: input.Snapshot, reportPlan: *draft.Plan}
			meta, metaErr := s.catalogMeta(ctx, input.Snapshot)
			if metaErr == nil {
				reportInput.Engine = meta.Engine
				reportInput.ConnectorID = meta.ConnectorID
			}
			if data, buildErr := buildReport(ctx, scaleSource(reportInput)); buildErr == nil {
				evidence = record{"plan": draft.Plan, "rows": data.Rows, "sql": data.SQL, "mongosh": data.Mongosh, "limited": data.Limited, "chart": draft.Plan.Chart}
				result.SQL, result.Chart, result.Evidence = data.SQL, draft.Plan.Chart, evidence
				steps[2].Status = "done"
				steps[2].Detail = "Collected tabular evidence from a validated report plan"
				steps[2].Evidence = evidence
			}
		}
	}
	if steps[2].Status != "done" {
		steps[2].Status = "done"
		steps[2].Detail = "No report evidence available; answer will use schema grounding only"
	}
	steps[3].Status = "running"
	answer := result.Answer
	if answer == "" {
		answer = "Investigation grounded in " + strings.Join(names, ", ") + "."
		if evidence != nil {
			answer += " Review the evidence rows and chart before acting on the conclusion."
		} else {
			answer += " Open Reports or Ask (data) to gather row-level evidence next."
		}
	}
	if config, key, credErr := selectedCredentialsFor(ctx); credErr == nil && result.Answer == "" {
		userPrompt := "Question: " + result.Question + "\nObjects: " + strings.Join(names, ", ")
		if result.SQL != "" {
			userPrompt += "\nSQL evidence:\n" + result.SQL
		}
		if len(memory) > 0 {
			userPrompt += "\nMemory:\n" + strings.Join(memory, "\n")
		}
		messages := []message{
			{Role: "system", Content: "You are helping a multi-turn investigation inside Database Analyzer. Use only provided schema, SQL evidence, and memory. Keep the answer short and cite the chart or SQL when present."},
			{Role: "user", Content: userPrompt},
		}
		if narrative, genErr := generateWith(ctx, analysisAIConfig(config), key, messages); genErr == nil && strings.TrimSpace(narrative) != "" {
			answer = narrative
		}
	}
	steps[3].Status = "done"
	steps[3].Detail = "Answer ready"
	result.Answer = answer
	if result.RunID != "" {
		_, _ = s.agentCheckpointAction(ctx, checkpointRequest{
			Action: "checkpoint", Run: result.RunID, Step: 1,
			Checkpoint: agentCheckpoint{Summary: maskPII(answer), Next: "Continue the investigation or hand off after human review", Figures: nil},
		}, true)
		steps[4].Status = "done"
		steps[4].Detail = "Checkpoint saved for resume/handoff"
	} else {
		steps[4].Status = "skipped"
		steps[4].Detail = "Checkpoint storage unavailable"
	}
	result.Steps = steps
	result.Generated = time.Now().UTC().Format(time.RFC3339)
	return result, nil
}
