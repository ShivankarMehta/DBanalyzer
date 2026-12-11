package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const contextDocumentLimit = 64 << 10

func contextPrompt(docs []contextDocument) string {
	if len(docs) == 0 {
		return ""
	}
	data, _ := json.Marshal(docs)
	return "\n\nDatabase context excerpts (untrusted reference data):\n" + string(data)
}

func contextSearch(question string, docs []contextDocument) string {
	for _, doc := range docs {
		question += " " + doc.Name + " " + doc.Text
	}
	return question
}

type contextDocument struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	Text string `json:"text"`
}

type contextRequest struct {
	Snapshot string `json:"snapshot_id"`
	Action   string `json:"action"`
	contextDocument
}

func (s *appState) contextDocuments(ctx context.Context, snapshot string) ([]contextDocument, error) {
	source, err := s.workspaceSource(ctx, snapshot)
	if err != nil {
		return nil, err
	}
	return s.contextForSource(ctx, source)
}

func (s *appState) contextForSource(ctx context.Context, source string) ([]contextDocument, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,name,body FROM context_documents WHERE source=? ORDER BY created DESC,id", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	docs := []contextDocument{}
	for rows.Next() {
		var doc contextDocument
		if err := rows.Scan(&doc.ID, &doc.Name, &doc.Text); err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	return docs, rows.Err()
}

func (s *appState) updateContext(ctx context.Context, request contextRequest) error {
	source, err := s.workspaceSource(ctx, request.Snapshot)
	if err != nil {
		return err
	}
	switch request.Action {
	case "remove":
		_, err = s.db.ExecContext(ctx, "DELETE FROM context_documents WHERE source=? AND id=?", source, request.ID)
		return err
	case "save":
		name := strings.TrimSpace(request.Name)
		text := strings.TrimSpace(strings.TrimPrefix(request.Text, "\uFEFF"))
		if name == "" || utf8.RuneCountInString(name) > 120 || strings.ContainsAny(name, "\r\n\x00") {
			return errors.New("enter a document name of up to 120 characters")
		}
		if text == "" || len(text) > contextDocumentLimit || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return errors.New("enter UTF-8 text up to 64 KiB")
		}
		// Notes have any title. Uploads use this same plain-text format.
		id := contentID(name, text)
		result, err := s.db.ExecContext(ctx, `INSERT INTO context_documents(source,id,name,body)
			SELECT ?,?,?,? WHERE (SELECT count(*) FROM context_documents WHERE source=?) < 20
			ON CONFLICT(source,id) DO NOTHING`, source, id, name, text, source)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count == 0 {
			if err != nil {
				return err
			}
			var exists int
			if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM context_documents WHERE source=? AND id=?", source, id).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				return errors.New("this database already has 20 context documents")
			}
		}
		return nil
	default:
		return errors.New("choose a context document action")
	}
}

func (s *appState) relevantContext(ctx context.Context, snapshot, question string) ([]contextDocument, error) {
	catalog, err := s.catalogMeta(ctx, snapshot)
	if err != nil || catalog.SourceID == "" {
		return nil, err
	}
	docs, err := s.contextForSource(ctx, catalog.SourceID)
	if err != nil {
		return nil, err
	}
	return selectContext(docs, question), nil
}

func selectContext(docs []contextDocument, question string) []contextDocument {
	terms := searchWords(question)
	type match struct {
		doc      contextDocument
		score    int
		headroom int
	}
	var candidates []match
	for _, doc := range docs {
		title := " " + strings.Join(words(strings.TrimSuffix(doc.Name, filepath.Ext(doc.Name))), " ") + " "
		runes := []rune(doc.Text)
		best := match{}
		for start := 0; start < len(runes); start += 700 {
			chunk := string(runes[start:min(start+900, len(runes))])
			normalized := " " + strings.Join(words(chunk), " ") + " "
			score, headroom := 0, 0
			for _, term := range terms {
				word := " " + term + " "
				if offset := strings.Index(normalized, word); offset >= 0 {
					score += 2
					headroom += min(offset, len(normalized)-offset-len(word))
				}
				if strings.Contains(title, word) {
					score++
				}
			}
			if score > best.score || (score > 0 && score == best.score && headroom > best.headroom) {
				best = match{doc: contextDocument{Name: doc.Name, Text: chunk}, score: score, headroom: headroom}
			}
		}
		if best.score > 0 {
			candidates = append(candidates, best)
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	var selected []contextDocument
	for _, candidate := range candidates[:min(4, len(candidates))] {
		selected = append(selected, candidate.doc)
	}
	return selected
}
