package domain

import (
	"strings"
	"testing"
)

func TestClassifyQueryShape(t *testing.T) {
	join := ClassifyQueryShape("show their order totals", 2, 1)
	if join.Class != "join" {
		t.Fatalf("join class = %s", join.Class)
	}
	nested := ClassifyQueryShape("customers with more than the average order", 1, 0)
	if nested.Class != "nested" {
		t.Fatalf("nested class = %s", nested.Class)
	}
	agg := ClassifyQueryShape("count orders by status", 1, 0)
	if agg.Class != "non-nested" {
		t.Fatalf("aggregate class = %s", agg.Class)
	}
	easy := ClassifyQueryShape("open orders", 1, 0)
	if easy.Class != "easy" {
		t.Fatalf("easy class = %s", easy.Class)
	}
}

func TestSkeletonMaskAndExampleScore(t *testing.T) {
	sql := "SELECT status, COUNT(*) FROM orders GROUP BY status"
	skeleton := SQLSkeleton(sql)
	if skeleton != "SELECT COUNT FROM GROUP BY" {
		t.Fatalf("skeleton = %q", skeleton)
	}
	masked := MaskIdentifiers(sql, []string{"orders", "status"})
	if masked == sql || !strings.Contains(masked, "<id>") {
		t.Fatalf("masked = %q", masked)
	}
	score := BlendExampleScore(0.4, SkeletonSimilarity(skeleton, "SELECT COUNT FROM GROUP BY"))
	if score <= 0.4 {
		t.Fatalf("blended score = %v", score)
	}
}

func TestSelectSchemaCoversMostOfTheScore(t *testing.T) {
	selected, dropped := SelectSchema([]ScoredName{
		{Name: "orders", Score: 10},
		{Name: "customers", Score: 6},
		{Name: "noise", Score: 1},
	}, 6)
	if len(selected) < 2 || selected[0] != "orders" {
		t.Fatalf("selected = %#v", selected)
	}
	if len(dropped) != 1 || dropped[0] != "noise" {
		t.Fatalf("dropped = %#v", dropped)
	}
}

func TestWorkloadDistanceAndHints(t *testing.T) {
	same := WorkloadProfile{Read: 0.8, Write: 0.2, Join: 0.4, Scan: 0.5}
	if WorkloadDistance(same, same) != 0 {
		t.Fatal("identical profiles should have distance 0")
	}
	far := WorkloadDistance(same, WorkloadProfile{Read: 0.1, Write: 0.9, Join: 0, Scan: 0})
	if far <= 0.35 {
		t.Fatalf("distance = %v", far)
	}
	knobs := ImportantKnobs("postgresql", same)
	if len(knobs) == 0 {
		t.Fatal("expected important postgres knobs")
	}
	hints := OptimizerHints("postgresql", 0.4, 0.2)
	if len(hints) != 1 || hints[0].SQL == "" {
		t.Fatalf("hints = %#v", hints)
	}
	if len(OptimizerHints("redis", 0.9, 0.9)) != 0 {
		t.Fatal("redis has no optimizer hint set")
	}
}
