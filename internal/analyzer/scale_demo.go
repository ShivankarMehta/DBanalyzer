package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

type scaleFixture struct {
	Engine string `json:"engine"`
	Path   string `json:"path,omitempty"`
	Port   string `json:"port,omitempty"`
}
type scaleManifest struct {
	Rows         int            `json:"rows"`
	ExtraObjects int            `json:"extra_objects"`
	Fixtures     []scaleFixture `json:"fixtures"`
}

var scaleFixtures = map[string]scaleFixture{}

func readScaleManifest(path string) (scaleManifest, error) {
	var m scaleManifest
	raw, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, err
	}
	if !validScaleSize(m.Rows, m.ExtraObjects) || len(m.Fixtures) == 0 {
		return m, errors.New("invalid scale fixture configuration")
	}
	seen := map[string]bool{}
	for i, item := range m.Fixtures {
		if seen[item.Engine] {
			return m, errors.New("duplicate scale fixture engine")
		}
		seen[item.Engine] = true
		switch item.Engine {
		case "sqlite":
			if item.Path == "" {
				return m, errors.New("SQLite fixture path missing")
			}
			if !filepath.IsAbs(item.Path) {
				m.Fixtures[i].Path = filepath.Join(filepath.Dir(path), item.Path)
			}
		case "mysql", "postgresql", "mongodb":
			port, err := strconv.Atoi(item.Port)
			if err != nil || port < 1 || port > 65535 {
				return m, errors.New("invalid live fixture port")
			}
		default:
			return m, errors.New("unsupported fixture engine")
		}
	}
	return m, nil
}

func validScaleSize(rows, objects int) bool {
	return rows >= 100 && rows <= 10000000 && objects >= 0 && objects <= 2000
}

func (f scaleFixture) source() inspection {
	tls := false
	config := connection{Path: f.Path, Host: "127.0.0.1", Port: f.Port, Database: "scale_demo", User: "scale_reader", Password: "scale-fixture-read", TLS: &tls}
	if f.Engine == "mongodb" {
		config.URI = "mongodb://scale_reader:scale-fixture-read@127.0.0.1:" + f.Port + "/scale_demo"
	}
	return inspection{Engine: f.Engine, Config: config}
}

func (f scaleFixture) name() string {
	return map[string]string{"sqlite": "SQLite", "mysql": "MySQL", "postgresql": "PostgreSQL", "mongodb": "MongoDB"}[f.Engine]
}

func scaleSummaryPlan() reportPlan {
	return reportPlan{Table: "scale_events", Operation: "sum", Group: "region", Measure: "amount", Chart: "bar", Order: "category"}
}
func scaleDetailPlan() reportPlan {
	return reportPlan{Table: "scale_events", Operation: "detail", Columns: []string{"id", "region", "amount", "category", "day_number"}, Chart: "table"}
}

func registerScaleFixtures(m scaleManifest) {
	for _, fixture := range m.Fixtures {
		id := "scale-" + fixture.Engine
		scaleFixtures[id] = fixture
		connectors = append(connectors, connector{ID: id, Label: fixture.name() + " · Scale demo", Demo: true})
	}
}

func scaleSource(input reportInput) reportInput {
	if fixture, ok := scaleFixtures[input.Engine]; ok {
		input.inspection = fixture.source()
	}
	return input
}

func inspectScaleFixture(ctx context.Context, id string, fixture scaleFixture) (catalog, error) {
	c, err := inspect(ctx, fixture.source())
	if err != nil {
		return c, err
	}
	label := fixture.name() + " · Scale demo"
	c.DemoID = id
	c.Demo = &demoSpec{Label: label, Description: "Large synthetic fixture inspected through the native " + fixture.name() + " connector.",
		Prompt:  "Which schema objects contain event amounts and regions?",
		Reports: []demoReport{demoReport{Label: "Event totals by region", Plan: scaleSummaryPlan()}, demoReport{Label: "Browse event rows", Plan: scaleDetailPlan()}}}
	return c, nil
}

const scaleExtraColumns = "id INTEGER PRIMARY KEY,region VARCHAR(8),amount INTEGER,category INTEGER,day_number INTEGER,customer_id INTEGER,channel INTEGER,units INTEGER,score INTEGER,segment INTEGER,priority INTEGER,source_id INTEGER"

func seedScaleSQLite(ctx context.Context, path string, rows, objects int) error {
	if !validScaleSize(rows, objects) {
		return errors.New("invalid fixture sizes")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	created, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("create new SQLite fixture: %w", err)
	}
	created.Close()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(path)
		}
	}()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
  CREATE TABLE scale_customers (region TEXT PRIMARY KEY);
  INSERT INTO scale_customers VALUES ('r0'),('r1'),('r2'),('r3'),('r4'),('r5'),('r6'),('r7');
  CREATE TABLE scale_events(id INTEGER PRIMARY KEY,region TEXT NOT NULL REFERENCES scale_customers(region),
    amount INTEGER NOT NULL,category INTEGER NOT NULL,day_number INTEGER NOT NULL);`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `WITH RECURSIVE numbers(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM numbers WHERE n < ?)
  INSERT INTO scale_events SELECT n,'r'||(n%8),n%1000,n%20,n%365 FROM numbers`, rows); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "CREATE INDEX scale_events_region ON scale_events(region)"); err != nil {
		return err
	}
	for i := 1; i <= objects; i++ {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("CREATE TABLE scale_partition_%04d (%s)", i, scaleExtraColumns)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	success = true
	return nil
}

type scaleResult struct {
	Engine         string  `json:"engine"`
	Rows           int     `json:"verified_rows"`
	Objects        int     `json:"catalog_objects"`
	InspectMS      float64 `json:"inspect_ms"`
	IndexMS        float64 `json:"index_ms"`
	RetrievalP95MS float64 `json:"retrieval_p95_ms"`
	ReportP50MS    float64 `json:"report_p50_ms"`
	ReportP95MS    float64 `json:"report_p95_ms"`
	ReportRuns     int     `json:"report_runs"`
	ExportMS       float64 `json:"export_ms"`
	ExportRows     int     `json:"export_rows"`
	ExportBytes    int64   `json:"export_bytes"`
}

func elapsedMS(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
func samplePercentile(samples []time.Duration, percent int) float64 {
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	return elapsedMS(samples[(len(samples)*percent+99)/100-1])
}
func verifyScaleReport(data reportData, expected [8]int64) error {
	if len(data.Rows) != len(expected) {
		return fmt.Errorf("expected eight grouped results, got %d", len(data.Rows))
	}
	for i, row := range data.Rows {
		n, ok := reportNumber(row[1])
		if !ok || row[0] != fmt.Sprintf("r%d", i) || n != float64(expected[i]) {
			return fmt.Errorf("incorrect scale report aggregate at region %d", i)
		}
	}
	return nil
}

func measureScale(ctx context.Context, state *appState, f scaleFixture, m scaleManifest, workers, rounds int) (scaleResult, error) {
	result := scaleResult{Engine: f.Engine, Rows: m.Rows, ReportRuns: workers * rounds}
	source := f.source()
	stage := time.Now()
	c, err := inspect(ctx, source)
	if err != nil {
		return result, err
	}
	result.InspectMS = elapsedMS(time.Since(stage))
	result.Objects = len(c.Objects)
	if result.Objects != m.ExtraObjects+2 {
		return result, fmt.Errorf("expected %d objects, got %d", m.ExtraObjects+2, result.Objects)
	}
	stage = time.Now()
	c, err = state.saveCatalog(ctx, c)
	if err != nil {
		return result, err
	}
	result.IndexMS = elapsedMS(time.Since(stage))
	retrievals := make([]time.Duration, 20)
	for i := range retrievals {
		stage = time.Now()
		_, names, err := state.retrieveCatalog(ctx, c.SnapshotID, "scale_events sum amount by region", "")
		if err != nil {
			return result, err
		}
		if len(names) == 0 || (names[0] != "scale_events" && names[0] != "public.scale_events") {
			return result, fmt.Errorf("retrieval did not rank the event table first")
		}
		retrievals[i] = time.Since(stage)
	}
	result.RetrievalP95MS = samplePercentile(retrievals, 95)
	countPlan := scaleSummaryPlan()
	countPlan.Operation, countPlan.Chart = "count", "table"
	countReport, err := buildReport(ctx, reportInput{inspection: source, reportPlan: countPlan})
	if err != nil {
		return result, err
	}
	var counts, totals [8]int64
	for n := 1; n <= m.Rows; n++ {
		counts[n%8]++
		totals[n%8] += int64(n % 1000)
	}
	if err := verifyScaleReport(countReport, counts); err != nil {
		return result, err
	}
	type sample struct {
		elapsed time.Duration
		err     error
	}
	samples := make(chan sample, workers*rounds)
	var group sync.WaitGroup
	for i := 0; i < workers; i++ {
		group.Go(func() {
			for j := 0; j < rounds; j++ {
				start := time.Now()
				report, err := buildReport(ctx, reportInput{inspection: source, reportPlan: scaleSummaryPlan()})
				if err == nil {
					err = verifyScaleReport(report, totals)
				}
				samples <- sample{time.Since(start), err}
			}
		})
	}
	group.Wait()
	close(samples)
	var durations []time.Duration
	for s := range samples {
		if s.err != nil {
			return result, s.err
		}
		durations = append(durations, s.elapsed)
	}
	result.ReportP50MS, result.ReportP95MS = samplePercentile(durations, 50), samplePercentile(durations, 95)
	stage = time.Now()
	entry, err := state.startExport(ctx, reportInput{inspection: source, reportPlan: scaleDetailPlan()})
	if err != nil {
		return result, err
	}
	state.runNextJob(ctx, "export")
	entry, err = state.getJob(ctx, entry.ID)
	if err != nil {
		return result, err
	}
	if entry.Status != "done" || entry.Progress.Completed != min(m.Rows, maxLargeExportRows) {
		return result, fmt.Errorf("unexpected background export: %s", entry.Error)
	}
	file, err := os.Stat(state.workbookPath(entry.ID))
	if err != nil {
		return result, err
	}
	result.ExportMS, result.ExportRows, result.ExportBytes = elapsedMS(time.Since(stage)), entry.Progress.Completed, file.Size()
	return result, nil
}

func runScaleCLI(args []string) error {
	if len(args) < 1 {
		return errors.New("choose scale-demo seed-sqlite or scale-demo measure")
	}
	options := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "seed-sqlite":
		path := options.String("file", "", "new SQLite fixture file")
		rows := options.Int("rows", 1000000, "event rows")
		objects := options.Int("extra-objects", 250, "additional tables")
		if err := options.Parse(args[1:]); err != nil {
			return err
		}
		if *path == "" {
			return errors.New("provide -file")
		}
		return seedScaleSQLite(context.Background(), *path, *rows, *objects)
	case "measure":
		path := options.String("manifest", ".scale-demo/manifest.json", "fixture manifest")
		workers := options.Int("workers", 5, "concurrent report users")
		rounds := options.Int("rounds", 2, "reports per user")
		if err := options.Parse(args[1:]); err != nil {
			return err
		}
		if *workers < 1 || *workers > 16 || *rounds < 1 || *rounds > 20 {
			return errors.New("use 1–16 workers and 1–20 rounds")
		}
		m, err := readScaleManifest(*path)
		if err != nil {
			return err
		}
		dir, err := os.MkdirTemp(filepath.Dir(*path), "run-")
		if err != nil {
			return err
		}
		state, err := openAppState(dir)
		if err != nil {
			return err
		}
		defer state.db.Close()
		results := make([]scaleResult, 0, len(m.Fixtures))
		for _, fixture := range m.Fixtures {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			result, err := measureScale(ctx, state, fixture, m, *workers, *rounds)
			cancel()
			if err != nil {
				return fmt.Errorf("%s: %w", fixture.name(), err)
			}
			results = append(results, result)
			fmt.Fprintf(os.Stderr, "Measured %s (%d rows, %d objects)\n", fixture.name(), result.Rows, result.Objects)
		}
		output := record{"measured_at": time.Now().Format(time.RFC3339), "workers": *workers, "rounds": *rounds, "engines": results, "metrics": metricsSnapshot()}
		data, err := json.MarshalIndent(output, "", "  ")
		if err != nil {
			return err
		}
		outputPath := filepath.Join(dir, "results.json")
		if err := os.WriteFile(outputPath, data, 0600); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(*path), "latest-results.json"), data, 0600); err != nil {
			return err
		}
		fmt.Println(outputPath)
		return nil
	default:
		return errors.New("choose scale-demo seed-sqlite or scale-demo measure")
	}
}
