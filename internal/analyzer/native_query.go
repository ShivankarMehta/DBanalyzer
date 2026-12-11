package analyzer

import (
	"context"
	"strings"
)

type nativeQueryEvidence struct {
	Language      string `json:"language"`
	Command       string `json:"command"`
	Status        string `json:"status"`
	Total         *int64 `json:"total,omitempty"`
	TotalRelation string `json:"total_relation,omitempty"`
	Note          string `json:"note,omitempty"`
	Analysis      string `json:"analysis,omitempty"`
	AnalysisNote  string `json:"analysis_note,omitempty"`
}

func runNativeQueryFixtures(ctx context.Context) []record {
	cases := []struct {
		name, body, status string
		limited            bool
	}{
		{"Search distinguishes an empty result", `{"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`, "empty", false},
		{"An exact result at the row limit is complete", `{"hits":{"total":{"value":1,"relation":"eq"},"hits":[{"_id":"fixture"}]}}`, "complete", false},
		{"Search reports shard failures as partial", `{"_shards":{"failed":1},"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`, "partial", true},
		{"Search preserves lower-bound counts", `{"hits":{"total":{"value":1000,"relation":"gte"},"hits":[{"_id":"fixture"}]}}`, "complete", true},
	}
	results := make([]record, 0, len(cases)+1)
	for _, test := range cases {
		report, err := decodeSearchReport(reportData{Native: &nativeQueryEvidence{}}, []byte(test.body), 1)
		results = append(results, record{"name": test.name, "passed": err == nil && report.Native.Status == test.status && report.Limited == test.limited})
	}
	input := reportInput{inspection: inspection{Engine: "demo-mongodb"}, reportPlan: reportPlan{
		Table: "events", Operation: "count", Group: "event_type", Chart: "bar", Order: "value", RowLimit: 2}}
	data, err := buildReport(ctx, input)
	results = append(results, record{"name": "MongoDB demo groups events and preserves the requested row cap",
		"passed":  err == nil && len(data.Rows) == 2 && strings.Contains(data.Mongosh, "$group") && strings.Contains(data.Mongosh, "$limit"),
		"command": data.Mongosh})
	return results
}
