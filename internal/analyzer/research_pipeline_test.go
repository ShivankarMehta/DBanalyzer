package analyzer

import "testing"

func TestAssembleNLResearchJoinPipeline(t *testing.T) {
	research := assembleNLResearch("show their order totals", []schemaLinkHit{
		{Table: "orders", Score: 10, FKs: []string{"orders→customers"}, Samples: []string{"open"}},
		{Table: "customers", Score: 6},
		{Table: "noise", Score: 1},
	})
	if research.Shape.Class != "join" {
		t.Fatalf("shape = %+v", research.Shape)
	}
	if len(research.Selected) < 2 || len(research.Dropped) == 0 {
		t.Fatalf("selection = selected %v dropped %v", research.Selected, research.Dropped)
	}
	if research.Skeleton == "" || len(research.Keywords) == 0 {
		t.Fatalf("research = %+v", research)
	}
	stages := researchStages(research, []nlSubQuestion{{Step: 1, Question: "orders"}, {Step: 2, Question: "totals"}}, []nlSchemaRoute{{
		Engine: "postgresql", Database: "shop", Current: true, Tables: research.Selected,
	}})
	if len(stages) < 5 {
		t.Fatalf("stages = %+v", stages)
	}
}
