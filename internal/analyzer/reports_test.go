package analyzer

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestReportAndExcelExport(t *testing.T) {
	const origin = "http://127.0.0.1:8765"
	server := handler("8765")
	post := func(path string, body []byte) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, origin+path, bytes.NewReader(body))
		request.Header.Set("Origin", origin)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.ServeHTTP(response, request)
		return response
	}
	response := post("/report", []byte(`{
		"engine":"demo","config":{},"table":"order_items","group":"product_id","measure":"quantity",
		"operation":"sum","chart":"column","order":"value","filters":[{"field":"order_id","operator":"lte","type":"number","value":"4"}]
	}`))
	var report reportData
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &report) != nil {
		t.Fatalf("could not read demo report: %d %s", response.Code, response.Body.String())
	}
	if len(report.Rows) != 3 || report.ChartRows != 3 || report.Rows[0][0] != float64(2) || report.Rows[0][1] != float64(14) {
		t.Fatalf("unexpected report result: %+v", report)
	}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	export := post("/report-xlsx", data)
	if export.Code != http.StatusOK {
		t.Fatalf("export failed: %s", export.Body.String())
	}
	workbook, err := excelize.OpenReader(bytes.NewReader(export.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer workbook.Close()
	value, err := workbook.GetCellValue("Report", "B5")
	if err != nil || value != "14" {
		t.Fatalf("incorrect workbook cell: %q %v", value, err)
	}
	query, err := workbook.GetCellValue("Source SQL", "A2")
	if err != nil || query != report.SQL || !strings.HasPrefix(query, "SELECT ") {
		t.Fatalf("workbook did not preserve its source query: %q %v", query, err)
	}
	archive, err := zip.NewReader(bytes.NewReader(export.Body.Bytes()), int64(export.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range archive.File {
		if strings.HasPrefix(file.Name, "xl/charts/chart") {
			return
		}
	}
	t.Fatal("native Excel chart missing")
}

func TestReportRejectsMissingColumn(t *testing.T) {
	input := reportInput{
		inspection: inspection{Engine: "demo"}, reportPlan: reportPlan{Table: "orders",
			Operation: "detail", Chart: "table", Columns: []string{"column_that_does_not_exist"}},
	}
	if _, err := buildReport(t.Context(), input); err == nil {
		t.Fatal("unknown column was accepted")
	}
}

func TestBuiltInExamplesProduceCharts(t *testing.T) {
	expected := map[string]struct {
		table  string
		groups int
	}{
		"demo":            {"order_items", 35},
		"demo-mysql":      {"inventory_movements", 3},
		"demo-postgresql": {"monthly_revenue", 28},
		"demo-mongodb":    {"events", 6},
	}
	for engine, want := range expected {
		t.Run(engine, func(t *testing.T) {
			input := inspection{Engine: engine}
			c, err := inspect(t.Context(), input)
			if err != nil || c.Demo == nil || len(c.Demo.Reports) < 3 || c.Demo.Reports[0].Plan.Table != want.table || len(c.Objects) == 0 {
				t.Fatalf("invalid demo catalog: %+v %v", c, err)
			}
			for i, example := range c.Demo.Reports {
				request := reportInput{inspection: input, reportPlan: example.Plan}
				command, err := previewReportCommand(request)
				if err != nil {
					t.Fatal(err)
				}
				report, err := buildReport(t.Context(), request)
				if err != nil || len(report.Rows) == 0 || report.Chart != example.Plan.Chart {
					t.Fatalf("invalid sample report %q: %+v %v", example.Label, report, err)
				}
				if i == 0 && (len(report.Rows) != want.groups || report.ChartRows != min(want.groups, chartLimits[report.Chart])) {
					t.Fatalf("incorrect primary report: %+v", report)
				}
				if (engine == "demo-mongodb") != (report.SQL == "") {
					t.Fatal("report does not reflect the demo query family")
				}
				if report.SQL != command.SQL || report.Mongosh != command.Mongosh {
					t.Fatal("preview and report commands differ")
				}
				if engine == "demo-mongodb" && (!strings.HasPrefix(command.Mongosh, `db.getCollection("`+example.Plan.Table+`").aggregate([`) ||
					!strings.Contains(command.Mongosh, `"$limit": 501`)) {
					t.Fatalf("expected formatted mongosh command: %s", command.Mongosh)
				}
				excel, err := reportWorkbook(report)
				if err != nil {
					t.Fatal(err)
				}
				if engine == "demo-mongodb" {
					file, err := excelize.OpenReader(bytes.NewReader(excel.Bytes()))
					if err != nil {
						t.Fatal(err)
					}
					source, err := file.GetCellValue("Source Command", "A2")
					file.Close()
					if err != nil || source != command.Mongosh {
						t.Fatalf("workbook did not preserve command: %q %v", source, err)
					}
				}
			}
		})
	}
}

func TestDraftReportRunsReviewedSQL(t *testing.T) {
	c, err := inspect(t.Context(), inspection{Engine: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	args := reportDraftInput{Schema: c, Description: "Total quantities by product as a bar chart"}
	reply := `{"plan":{"table":"order_items","operation":"sum","group":"product_id","measure":"quantity","chart":"bar","order":"value","filters":[{"field":"order_id","operator":"lte","type":"number","value":"4"}]}}`
	model := func(_ context.Context, messages []message) (string, error) {
		if !strings.Contains(messages[1].Content, "order_items") || !strings.Contains(messages[1].Content, args.Description) {
			t.Fatal("report description or schema missing from request")
		}
		return reply, nil
	}
	draft, err := draftReport(t.Context(), args, model)
	if err != nil || draft.Plan == nil || !strings.HasPrefix(draft.SQL, "SELECT ") {
		t.Fatalf("invalid report draft: %+v %v", draft, err)
	}
	run, err := buildReport(t.Context(), reportInput{inspection: inspection{Engine: "demo"}, reportPlan: *draft.Plan})
	if err != nil || run.SQL != draft.SQL || len(run.Rows) != 3 || run.Rows[0][1] != float64(14) {
		t.Fatalf("running the draft produced different SQL or results: %+v %v", run, err)
	}
	workbench, err := executeRunner(t.Context(), runnerRequest{
		Action: "query", SQL: draft.SQL, ParameterJSON: draft.ParameterJSON,
		Targets: []runnerTarget{{Label: "Store orders", inspection: inspection{Engine: "demo"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(workbench.Outcomes[0].Rows) != len(run.Rows) {
		t.Fatalf("the drafted SQL did not return the report rows in Database Runner: %+v", workbench.Outcomes[0])
	}
	reply = `{"plan":{"table":"order_items","operation":"sum","group":"product_id","measure":"missing","chart":"bar","order":"value"}}`
	if _, err := draftReport(t.Context(), args, model); err == nil {
		t.Fatal("hallucinated column was accepted")
	}
	reply = `{"sql":"DELETE FROM orders"}`
	if _, err := draftReport(t.Context(), args, model); err == nil {
		t.Fatal("arbitrary model SQL was accepted")
	}
}
