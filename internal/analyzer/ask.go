package analyzer

import (
	"context"
	"errors"
	"time"
)

type askRequest struct {
	Mode          string                 `json:"mode"`
	Report        *reportDraftInput      `json:"report,omitempty"`
	Data          *dataChatInput         `json:"data,omitempty"`
	Document      *documentQuestion      `json:"document,omitempty"`
	LocalDocument *localDocumentQuestion `json:"local_document,omitempty"`
}

func (s *appState) askWorkspace(ctx context.Context, input askRequest) (any, error) {
	switch input.Mode {
	case "sql":
		if input.Report != nil && input.Report.Snapshot != "" && input.Data == nil && input.Document == nil && input.LocalDocument == nil {
			return s.draftFromSnapshot(ctx, *input.Report)
		}
	case "data":
		if input.Data != nil && input.Report == nil && input.Document == nil && input.LocalDocument == nil {
			return s.answerDataQuestion(ctx, *input.Data)
		}
	case "document":
		if governedMode() {
			return nil, errors.New("document access is unavailable under the active data policy")
		}
		if input.LocalDocument != nil && input.Document == nil && input.Report == nil && input.Data == nil {
			run, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			return s.askLocalDocument(run, *input.LocalDocument)
		}
		if input.Document != nil && input.Report == nil && input.Data == nil && input.LocalDocument == nil {
			run, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			return analyzeDocument(run, *input.Document)
		}
	}
	return nil, errors.New("choose SQL, data analysis, or a document and supply only its matching input")
}

func (s *appState) draftFromSnapshot(ctx context.Context, input reportDraftInput) (reportDraft, error) {
	input.Glossary = s.relevantGlossary(ctx, input.Snapshot, input.Description)
	docs, err := s.relevantContext(ctx, input.Snapshot, input.Description)
	if err != nil {
		return reportDraft{}, err
	}
	input.Context = docs
	c, names, err := s.retrieveCatalog(ctx, input.Snapshot, contextSearch(glossarySearch(input.Description, input.Glossary), docs), input.Table)
	if err != nil {
		return reportDraft{}, err
	}
	if len(names) == 0 {
		return reportDraft{Clarification: "Which table, column, or metric should I use?", UsedObjects: names, Glossary: input.Glossary}, nil
	}
	input.Schema = c
	input.Demo = c.DemoID == "demo-mongodb"
	draft, err := draftConfigured(ctx, input)
	draft.UsedObjects = names
	draft.Glossary = input.Glossary
	return draft, err
}

func (s *appState) answerDataQuestion(ctx context.Context, input dataChatInput) (record, error) {
	config, key, err := selectedCredentialsFor(ctx)
	if err != nil || config.Provider != "ollama" {
		return nil, errors.New("choose a local Ollama model in AI Settings to analyze database results")
	}
	release, err := dataChatGate.take(currentWorkspace(ctx).id, time.Now())
	if err != nil {
		metrics.aiRateBlocks.Add(1)
		return nil, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	planner, analyst := queryAIConfig(ctx, config), analysisAIConfig(config)
	ctx = context.WithValue(ctx, modelContextKey{}, configuredAIContext(ctx, analyst))
	return s.analyzeDataQuestion(ctx, input, func(ctx context.Context, messages []message) (string, error) {
		ctx = context.WithValue(ctx, modelContextKey{}, configuredAIContext(ctx, planner))
		return generateWith(ctx, planner, key, messages)
	}, func(ctx context.Context, messages []message) (string, error) {
		return generateWith(ctx, analyst, key, messages)
	})
}
