package analyzer

import "testing"

func TestProductHelpMatches(t *testing.T) {
	result, err := answerProductHelp(t.Context(), "How do I browse table rows?!", false)
	if err != nil || result["cache_match"] != "exact" {
		t.Fatalf("exact help lookup: %v, %v", result, err)
	}
	result, err = answerProductHelp(t.Context(), "What is my current account balance?", false)
	if err != nil || result["cache_match"] != "miss" {
		t.Fatalf("out-of-scope lookup: %v, %v", result, err)
	}
	query := []float32{1, 0}
	if matchProductFAQ(query, [][]float32{{.95, .15}, {0, 1}}) != 0 {
		t.Fatal("clear paraphrase should match")
	}
	for _, vectors := range [][][]float32{{{1, .01}, {1, .02}}, {{0, 1}}, {{1}, {0, 0}}} {
		if matchProductFAQ(query, vectors) != -1 {
			t.Fatalf("ambiguous or invalid vectors should miss: %v", vectors)
		}
	}
}
