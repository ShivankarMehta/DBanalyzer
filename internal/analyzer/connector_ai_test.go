package analyzer

import (
	"context"
	"strings"
	"testing"
)

func TestConnectorCatalogAnswerUsesOnlyInspectedMetadata(t *testing.T) {
	obj := newObject("orders_index", "search index")
	obj.Fields = append(obj.Fields, record{"name": "status", "sample": "sensitive sample"})
	links := []schemaLinkHit{{Table: obj.Name, Samples: []string{"sensitive sample"}}, {Table: "uninspected"}}
	answer := answerConnectorCatalog(t.Context(), "What status fields exist?", []object{obj}, links, nil,
		func(_ context.Context, messages []message) (string, error) {
			if strings.Contains(messages[1].Content, "sensitive sample") || strings.Contains(messages[1].Content, "uninspected") {
				t.Fatal("prompt included evidence outside the selected metadata")
			}
			return `{"answer":"The catalog lists a status field.","sources":["S1"]}`, nil
		})
	if answer.Status != "answered" || len(answer.Sources) != 1 || answer.Sources[0].Name != obj.Name {
		t.Fatalf("unexpected answer %+v", answer)
	}
	rejected := answerConnectorCatalog(t.Context(), "What fields exist?", []object{obj}, links, nil,
		func(context.Context, []message) (string, error) {
			return `{"answer":"A fabricated citation.","sources":["S9"]}`, nil
		})
	if rejected.Status != "catalog" || strings.Contains(rejected.Answer, "fabricated") {
		t.Fatalf("accepted unknown source: %+v", rejected)
	}
}
