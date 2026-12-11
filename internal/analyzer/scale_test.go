package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestPoolReusesCredentialsAndCancelsWait(t *testing.T) {
	pool := sourcePools[int]{size: 1, close: func(int) {}}
	request := inspection{Engine: "mysql", Config: connection{Host: "fixture", User: "reader", Password: "first"}}
	opened := 0
	open := func() (int, error) { opened++; return opened, nil }
	first, release, err := pool.acquire(t.Context(), request, open)
	if err != nil {
		t.Fatal(err)
	}
	wait, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if _, _, err := pool.acquire(wait, request, open); !errors.Is(err, context.DeadlineExceeded) {
		release()
		t.Fatalf("pool wait did not cancel: %v", err)
	}
	release()
	same, release, err := pool.acquire(t.Context(), request, open)
	if err != nil || same != first || opened != 1 {
		t.Fatalf("pool was not reused: %d %d %v", first, same, err)
	}
	release()
	request.Config.Password = "second"
	different, release, err := pool.acquire(t.Context(), request, open)
	if err != nil || different == first {
		t.Fatalf("credentials shared a pool: %v", err)
	}
	release()
}

func TestCatalogRetrievalUsesDescriptionsAndForeignKeys(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	orders := newObject("orders", "table")
	orders.Fields = []record{{"name": "customer_id", "type": "integer", "description": "Billing account for the sale"}}
	orders.References = []record{{"target_table": "customers"}}
	customers := newObject("customers", "table")
	unrelated := newObject("archive", "table")
	c, err := state.saveCatalog(t.Context(), catalog{Engine: "sqlite", Database: "fixture", Objects: []object{unrelated, orders, customers}})
	if err != nil {
		t.Fatal(err)
	}
	loaded, names, err := state.retrieveCatalog(t.Context(), c.SnapshotID, "Which records store billing accounts?", "")
	if err != nil || strings.Join(names, ",") != "orders,customers" || len(loaded.Objects) != 2 {
		t.Fatalf("unexpected relevant objects: %v %v", names, err)
	}
	scoped, names, err := state.retrieveCatalog(t.Context(), c.SnapshotID, "billing", "orders")
	if err != nil || len(scoped.Objects) != 1 || names[0] != "orders" {
		t.Fatalf("explicit scope ignored: %v %v", names, err)
	}
	raw, _ := json.Marshal(loaded)
	if len(raw) > schemaPromptBytes {
		t.Fatal("schema exceeded its retrieval budget")
	}
}

func TestAnalysisCheckpointSurvivesAppRestart(t *testing.T) {
	dir := t.TempDir()
	state, err := openAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.db.Close() }()
	c := catalog{Engine: "sqlite", Database: "fixture", Objects: []object{newObject("orders", "table"), newObject("customers", "table")}}
	for index := range c.Objects {
		c.Objects[index].Fields = []record{{"description": strings.Repeat("x", 10000)}}
	}
	snapshot, err := state.saveCatalog(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	entry := job{ID: "test-analysis", Kind: "analysis", Status: "running", Snapshot: snapshot.SnapshotID, Config: aiConfig{Provider: "ollama", Model: "test"}}
	if err := state.enqueue(t.Context(), entry); err != nil {
		t.Fatal(err)
	}
	calls := 0
	failure := errors.New("temporary fixture failure")
	err = state.runAnalysisJob(t.Context(), &entry, func(_ context.Context, _ aiConfig, _ string, _ []message) (string, error) {
		calls++
		if calls == 2 {
			return "", failure
		}
		return "first batch", nil
	})
	if !errors.Is(err, failure) {
		t.Fatalf("expected interrupted job, got %v", err)
	}
	if err := state.db.Close(); err != nil {
		t.Fatal(err)
	}
	state, err = openAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.recoverJobs(); err != nil {
		t.Fatal(err)
	}
	resumed, err := state.getJob(t.Context(), entry.ID)
	if err != nil || resumed.Status != "queued" || resumed.Progress.Completed != 1 {
		t.Fatalf("job resumed incorrectly: %+v %v", resumed, err)
	}
	resumed.Status = "running"
	if err := state.saveJob(t.Context(), resumed, "queued"); err != nil {
		t.Fatal(err)
	}
	calls = 0
	err = state.runAnalysisJob(t.Context(), &resumed, func(_ context.Context, _ aiConfig, _ string, messages []message) (string, error) {
		calls++
		if strings.Contains(messages[1].Content, "batch 1 of 2") {
			t.Fatal("checkpoint was rerun")
		}
		return "resumed", nil
	})
	if err != nil || calls != 2 || resumed.Progress.Phase != "done" {
		t.Fatalf("checkpoint did not resume: %d %v", calls, err)
	}
}

func TestReportPreviewStopsAtByteLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wide.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE wide (id INTEGER PRIMARY KEY, payload TEXT);
		INSERT INTO wide VALUES (1, hex(zeroblob(1048576))), (2, hex(zeroblob(1048576))), (3, 'tail');`)
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("could not create fixture: %v %v", err, closeErr)
	}
	input := reportInput{inspection: inspection{Engine: "sqlite", Config: connection{Path: path}},
		reportPlan: reportPlan{Table: "wide", Operation: "detail", Chart: "table", Columns: []string{"id", "payload"}}}
	result, err := buildReport(t.Context(), input)
	if err != nil || !result.Limited || !result.SizeLimited || len(result.Rows) != 1 {
		t.Fatalf("unexpected preview: rows=%d limited=%t size_limited=%t error=%v", len(result.Rows), result.Limited, result.SizeLimited, err)
	}
}

func TestQueuedExportStreamsBeyondPreviewLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "large.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE invoices (id INTEGER);
		WITH RECURSIVE rows(id) AS (SELECT 1 UNION ALL SELECT id+1 FROM rows WHERE id<10005)
		INSERT INTO invoices SELECT id FROM rows;`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	state, err := openAppState(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	input := reportInput{inspection: inspection{Engine: "sqlite", Config: connection{Path: path}},
		reportPlan: reportPlan{Table: "invoices", Operation: "detail", Chart: "table", Columns: []string{"id"}}}
	queued, err := state.startExport(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	state.runNextJob(t.Context(), "export")
	finished, err := state.getJob(t.Context(), queued.ID)
	if err != nil || finished.Status != "done" || finished.Progress.Completed != 10000 || !finished.Progress.Limited {
		t.Fatalf("unexpected job output: %+v %v", finished, err)
	}
	workbook, err := excelize.OpenFile(state.workbookPath(queued.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer workbook.Close()
	row, err := workbook.GetCellValue("Report", "A10004")
	if err != nil || row != "10000" {
		t.Fatalf("incorrect last data cell: %q %v", row, err)
	}
}

func TestLiveConnectorFixtures(t *testing.T) {
	tls := false
	for _, engine := range []string{"mysql", "postgresql", "mongodb"} {
		t.Run(engine, func(t *testing.T) {
			port := os.Getenv("ANALYZER_TEST_" + strings.ToUpper(engine) + "_PORT")
			if port == "" {
				t.Skip("set the fixture port to run this live test")
			}
			config := connection{Host: "127.0.0.1", Port: port, Database: "fixture", User: "fixture_reader", Password: "fixture-reader-only", TLS: &tls}
			if engine == "mongodb" {
				config.URI = "mongodb://fixture_reader:fixture-reader-only@127.0.0.1:" + port + "/fixture"
				config.Sample = true
			}
			input := inspection{Engine: engine, Config: config}
			c, err := inspect(t.Context(), input)
			if err != nil || len(c.Objects) < 1 {
				t.Fatalf("could not inspect live fixture: %+v %v", c, err)
			}
			state, err := openAppState(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer state.db.Close()
			c, err = state.saveCatalog(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			if engine != "mongodb" {
				_, names, err := state.retrieveCatalog(t.Context(), c.SnapshotID, "billed invoices", "")
				if err != nil || len(names) != 2 {
					t.Fatalf("live foreign key indexing failed: %v %v", names, err)
				}
			}
			report, err := buildReport(t.Context(), reportInput{inspection: input, reportPlan: reportPlan{
				Table: "invoices", Group: "category", Measure: "amount", Operation: "sum", Chart: "bar", Order: "value"}})
			if err != nil || len(report.Rows) != 2 || report.Rows[0][1] != float64(18) {
				t.Fatalf("unexpected live results: %+v %v", report, err)
			}
			if engine != "mongodb" {
				db, release, err := leaseSQL(t.Context(), input)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				if _, err := db.ExecContext(t.Context(), "DELETE FROM invoices WHERE 1=0"); err == nil {
					t.Fatal("live fixture account has write privileges")
				}
			} else {
				client, release, err := leaseMongo(t.Context(), config)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				if _, err := client.Database("fixture").Collection("invoices").UpdateOne(t.Context(),
					record{"_id": "read-only-permission-check"}, record{"$set": record{"category": "unused"}}); err == nil {
					t.Fatal("live fixture account has write privileges")
				}
			}
		})
	}
}

func BenchmarkCatalogRetrieval10k(b *testing.B) {
	state, err := openAppState(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer state.db.Close()
	const objects = 10000
	fields := make([]record, 30)
	for i := range fields {
		fields[i] = record{"name": fmt.Sprintf("field_%02d", i), "type": "integer", "description": "Synthetic report field"}
	}
	c := catalog{Engine: "sqlite", Database: "benchmark", Objects: make([]object, objects)}
	for i := range c.Objects {
		obj := newObject(fmt.Sprintf("table_%05d", i), "table")
		obj.Fields = fields
		c.Objects[i] = obj
	}
	start := time.Now()
	c, err = state.saveCatalog(b.Context(), c)
	if err != nil {
		b.Fatal(err)
	}
	indexDuration := time.Since(start)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, names, err := state.retrieveCatalog(b.Context(), c.SnapshotID, "Show table_09999 field_12", "")
		if err != nil || len(names) == 0 || names[0] != "table_09999" {
			b.Fatalf("unexpected retrieval: %v %v", names, err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(indexDuration.Milliseconds()), "index-ms")
}

func TestScaleDemoRunsFullWorkloadOnSQLite(t *testing.T) {
	dir := t.TempDir()
	fixture := scaleFixture{Engine: "sqlite", Path: filepath.Join(dir, "scale.sqlite")}
	manifest := scaleManifest{Rows: 1200, ExtraObjects: 12, Fixtures: []scaleFixture{fixture}}
	if err := seedScaleSQLite(t.Context(), fixture.Path, manifest.Rows, manifest.ExtraObjects); err != nil {
		t.Fatal(err)
	}
	state, err := openAppState(filepath.Join(dir, "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	result, err := measureScale(t.Context(), state, fixture, manifest, 3, 2)
	if err != nil {
		t.Fatal(err)
	}
	if result.Rows != 1200 || result.Objects != 14 || result.ReportRuns != 6 || result.ExportRows != 1200 || result.ExportBytes == 0 {
		t.Fatalf("incorrect benchmark: %+v", result)
	}
}
