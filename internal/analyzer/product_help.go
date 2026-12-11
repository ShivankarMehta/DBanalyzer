package analyzer

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const helpEmbeddingModel = "nomic-embed-text"

var productFAQs = []struct{ question, answer string }{
	{"How do I connect to a database?", "Open Databases → Connections. Choose an engine, enter the connection details, and select Inspect database. Use Check readiness to diagnose connection problems."},
	{"How do I browse table rows?", "Open Databases → Explore tables, select a table, and choose View table rows. Use the pagination controls to move through the records."},
	{"How do I turn a question into a chart?", "Open Reports → Build a report → Ask your database. Choose Chart, draft the query, then review and run it."},
	{"How do I share report rows with a QR code?", "Run the report, then choose Share rows on this page. Select the rows and columns and choose Generate QR and link. Anyone with the link can read its contents."},
	{"How do I choose a local AI model?", "Open Settings → AI Settings and choose Ollama. You can set a default model and separate models for SQL drafting and analysis."},
	{"How do I add a report to a dashboard?", "Save the report with a name, then open Reports → Dashboards and select the saved report as a widget."},
	{"How do I find duplicate rows?", "Open Operations → Check data quality. Choose a duplicate-key check, select the table and key fields, and run the check to review the count and sample."},
	{"How do I transfer tables between MySQL databases?", "Open Databases → Data Transfer, select source and destination connections, and map the tables. Review the preview before starting the copy."},
}

var productHelpVectors aiResultCache[[][]float32]
var productHelpGate aiRequestGate

func normalizeHelpQuestion(value string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " ")
}

func answerProductHelp(ctx context.Context, question string, semantic bool) (record, error) {
	question = strings.TrimSpace(question)
	if question == "" || utf8.RuneCountInString(question) > 320 {
		return nil, errors.New("enter a product help question of up to 320 characters")
	}
	normalized := normalizeHelpQuestion(question)
	answer := func(index int, match string) record {
		return record{"answer": productFAQs[index].answer, "cache_match": match, "matched_question": productFAQs[index].question}
	}
	for i, faq := range productFAQs {
		if normalized == normalizeHelpQuestion(faq.question) {
			return answer(i, "exact"), nil
		}
	}
	miss := record{"answer": "No verified help article matched. Try a suggested question, or choose a database-specific mode to ask about your data.", "cache_match": "miss"}
	if !semantic || len(strings.Fields(normalized)) < 3 || strings.ContainsAny(question, "@\n") || strings.Contains(question, "://") {
		return miss, nil
	}
	release, err := productHelpGate.take(currentWorkspace(ctx).id, time.Now())
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	const prefix = "clustering: "
	vectors, err := productHelpVectors.get(ctx, helpEmbeddingModel, func() ([][]float32, error) {
		texts := make([]string, 0, len(productFAQs))
		for _, faq := range productFAQs {
			texts = append(texts, prefix+faq.question)
		}
		return embedDocumentText(ctx, helpEmbeddingModel, texts)
	})
	if err != nil {
		miss["answer"] = "Semantic matching is unavailable. Choose a suggested question for an exact match, or start Ollama with nomic-embed-text installed."
		return miss, nil
	}
	embedding, err := embedDocumentText(ctx, helpEmbeddingModel, []string{prefix + question})
	if err != nil {
		return miss, nil
	}
	if index := matchProductFAQ(embedding[0], vectors); index >= 0 {
		return answer(index, "semantic"), nil
	}
	return miss, nil
}

func matchProductFAQ(query []float32, candidates [][]float32) int {
	best, second, index := -1.0, -1.0, -1
	for i, candidate := range candidates {
		if len(query) != len(candidate) {
			continue
		}
		var dot, left, right float64
		for j, value := range query {
			a, b := float64(value), float64(candidate[j])
			dot, left, right = dot+a*b, left+a*a, right+b*b
		}
		if left == 0 || right == 0 {
			continue
		}
		score := dot / math.Sqrt(left*right)
		if score > best {
			best, second, index = score, best, i
		} else if score > second {
			second = score
		}
	}
	if best < .84 || best-second < .035 {
		return -1
	}
	return index
}
