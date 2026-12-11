package analyzer

import (
	"context"
	"strings"
	"testing"
)

func TestDatabaseAdvisorBuildsStructuredPlan(t *testing.T) {
	input := advisorInput{
		UseCase:   "Store orders and cache the public product catalog.",
		Documents: []contextDocument{{Name: "requirements.md", Text: "Orders must survive a restart."}},
	}
	plan, err := buildAdvisorPlan(t.Context(), input, func(_ context.Context, messages []message) (string, error) {
		if len(messages) != 2 || !strings.Contains(messages[0].Content, "untrusted reference data") ||
			!strings.Contains(messages[1].Content, "requirements.md") || !strings.Contains(messages[1].Content, "survive a restart") {
			t.Fatalf("unexpected prompts: %+v", messages)
		}
		return `{"summary":"Keep the transactional record separate from the cache.","choices":[
			{"data":"Orders","database":"PostgreSQL","role":"System of record","why":"Transactional writes","tradeoff":"Backup and maintenance"},
			{"data":"Product cache","database":"Redis","role":"Cache","why":"Fast repeat reads","tradeoff":"Explicit invalidation"}],
			"phases":[{"name":"Build storage","actions":["Create an orders schema."]},{"name":"Verify recovery","actions":["Restore a test backup."]}],
			"questions":["What is the required recovery time?"]}`, nil
	})
	if err != nil || len(plan.Choices) != 2 || len(plan.Phases) != 2 ||
		plan.Choices[0].AppSupport != "SQL workbench and schema tools" ||
		plan.Choices[1].AppSupport != "Key metadata and health checks" {
		t.Fatalf("unexpected plan: %+v (%v)", plan, err)
	}
}

func TestDatabaseAdvisorRejectsOversizedFilesAndInvalidResults(t *testing.T) {
	input := advisorInput{UseCase: "Store customer records.", Documents: []contextDocument{
		{Name: "requirements.md", Text: strings.Repeat("x", advisorFileLimit+1)},
	}}
	_, err := buildAdvisorPlan(t.Context(), input, func(context.Context, []message) (string, error) {
		t.Fatal("invalid uploads should never reach the provider")
		return "", nil
	})
	if err == nil {
		t.Fatal("expected an upload size error")
	}
	input.Documents = nil
	_, err = buildAdvisorPlan(t.Context(), input, func(context.Context, []message) (string, error) {
		return `{"summary":"Use a database.","choices":[]}`, nil
	})
	if err == nil {
		t.Fatal("expected an incomplete plan error")
	}
}
