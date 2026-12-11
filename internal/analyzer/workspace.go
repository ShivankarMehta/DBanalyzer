package analyzer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"database-analyzer/internal/domain"
)

func sourceIdentity(input inspection) string {
	if fixture, ok := scaleFixtures[input.Engine]; ok {
		return contentID(input.Engine, sourceIdentity(fixture.source()))
	}
	if _, ok := demos[input.Engine]; ok {
		return contentID(input.Engine)
	}
	c := input.Config
	if port, ok := metadataPorts[input.Engine]; ok {
		if c.Port != "" {
			port = c.Port
		}
		if input.Engine == "chroma" || input.Engine == "turbopuffer" {
			return contentID(input.Engine, strings.ToLower(c.Host), port, c.Namespace, c.Database)
		}
		return contentID(input.Engine, strings.ToLower(c.Host), port, c.User)
	}
	if isKeyspaceEngine(input.Engine) {
		if c.Port == "" {
			c.Port = "6379"
		}
		return contentID(input.Engine, strings.ToLower(c.Host), c.Port, keyspaceDB(c), c.User)
	}
	if input.Engine == "sqlite" || input.Engine == "duckdb" {
		path, err := filepath.Abs(c.Path)
		if err == nil {
			c.Path = path
		}
		return contentID(input.Engine, c.Path)
	}
	if input.Engine == "db2" {
		return contentID(input.Engine, strings.ToLower(c.Path), c.Namespace, c.User)
	}
	if input.Engine == "mongodb" {
		uri := c.URI
		if scheme, tail, ok := strings.Cut(uri, "://"); ok {
			host, _, _ := strings.Cut(tail, "/")
			if i := strings.LastIndex(host, "@"); i >= 0 {
				user, _, _ := strings.Cut(host[:i], ":")
				host = host[i+1:] + "@" + user
			}
			return contentID(input.Engine, scheme, strings.ToLower(host), c.Database)
		}
		return contentID(input.Engine, c.Database)
	}
	if c.Port == "" {
		c.Port = "3306"
		if input.Engine == "postgresql" {
			c.Port = "5432"
		}
	}
	if input.Engine == "postgresql" && c.Namespace == "" {
		c.Namespace = "public"
	}
	return contentID(input.Engine, strings.ToLower(c.Host), c.Port, c.Database, c.Namespace, c.User)
}

type workspaceItem struct {
	ID         string         `json:"id,omitempty"`
	Kind       string         `json:"kind"`
	Label      string         `json:"label"`
	Plan       *reportPlan    `json:"plan,omitempty"`
	Reports    []string       `json:"reports,omitempty"`
	Filters    []reportFilter `json:"filters,omitempty"`
	Definition string         `json:"definition,omitempty"`
	Quality    *qualityCheck  `json:"quality,omitempty"`
	Owner      string         `json:"owner,omitempty"`
	Approval   string         `json:"approval,omitempty"`
	StaleAfter int64          `json:"stale_after,omitempty"`
	UsedBy     int            `json:"used_by,omitempty"`
}

type workspaceRequest struct {
	Snapshot string        `json:"snapshot_id"`
	Delete   bool          `json:"delete,omitempty"`
	Item     workspaceItem `json:"item"`
}

func (s *appState) workspaceSource(ctx context.Context, id string) (string, error) {
	c, err := s.catalogMeta(ctx, id)
	if err != nil {
		return "", err
	}
	if c.SourceID == "" {
		return "", errors.New("inspect the source again to enable saved workspace data")
	}
	return c.SourceID, nil
}

func (s *appState) workspaceItems(ctx context.Context, id string) ([]workspaceItem, error) {
	source, err := s.workspaceSource(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT payload FROM workspace_items WHERE source=? ORDER BY label,id", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []workspaceItem{}
	for rows.Next() {
		var raw []byte
		var item workspaceItem
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *appState) saveWorkspaceItem(ctx context.Context, input workspaceRequest) (workspaceItem, error) {
	source, err := s.workspaceSource(ctx, input.Snapshot)
	if err != nil {
		return workspaceItem{}, err
	}
	item := input.Item
	if input.Delete {
		var used bool
		err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workspace_items AS w,json_each(w.payload,'$.reports') AS reports
			WHERE w.source=? AND w.kind='dashboard' AND reports.value=?)`, source, item.ID).Scan(&used)
		if err != nil {
			return item, err
		}
		if used {
			return item, errors.New("remove this report from its dashboards before deleting it")
		}
		_, err = s.db.ExecContext(ctx, "DELETE FROM workspace_items WHERE source=? AND id=?", source, item.ID)
		return item, err
	}
	item.Label = strings.TrimSpace(item.Label)
	if item.Label == "" || len([]rune(item.Label)) > 100 {
		return item, errors.New("enter a name of up to 100 characters")
	}
	switch item.Kind {
	case "report":
		if item.Plan == nil {
			return item, errors.New("choose a report to save")
		}
		if _, err := describeReport(*item.Plan); err != nil {
			return item, err
		}
		c, err := s.reportCatalog(ctx, input.Snapshot, item.Plan.Table, item.Plan.Join != "")
		if err != nil {
			return item, err
		}
		if _, err := validateReportCatalog(c, *item.Plan); err != nil {
			return item, err
		}
	case "dashboard":
		if len(item.Reports) == 0 || len(item.Reports) > 8 || len(item.Filters) > 4 {
			return item, errors.New("choose one to eight saved reports and up to four shared filters")
		}
		seen := map[string]bool{}
		for _, id := range item.Reports {
			if seen[id] {
				return item, errors.New("choose each report once")
			}
			seen[id] = true
			var kind string
			if err := s.db.QueryRowContext(ctx, "SELECT kind FROM workspace_items WHERE source=? AND id=?", source, id).Scan(&kind); err != nil || kind != "report" {
				return item, errors.New("dashboard contains an unavailable report")
			}
		}
		for _, filter := range item.Filters {
			if _, err := filter.ParsedValue(); err != nil {
				return item, err
			}
		}
	case "quality":
		if item.Quality == nil {
			return item, errors.New("configure a quality check")
		}
		if _, err := s.validateQuality(ctx, input.Snapshot, *item.Quality); err != nil {
			return item, err
		}
	case "metric":
		if err := s.validateMetric(ctx, input.Snapshot, &item); err != nil {
			return item, err
		}
	case "term", "rule":
		item.Kind = strings.ToLower(strings.TrimSpace(item.Kind))
		item.Definition = strings.TrimSpace(item.Definition)
		if item.Definition == "" || len([]rune(item.Definition)) > 1200 {
			return item, errors.New("enter a definition of up to 1,200 characters")
		}
		item.Owner = strings.TrimSpace(item.Owner)
		if len([]rune(item.Owner)) > 80 {
			return item, errors.New("owner names can be up to 80 characters")
		}
		switch strings.ToLower(strings.TrimSpace(item.Approval)) {
		case "", "draft", "pending", "approved", "rejected":
			item.Approval = strings.ToLower(strings.TrimSpace(item.Approval))
			if item.Approval == "" {
				item.Approval = "draft"
			}
		default:
			return item, errors.New("choose draft, pending, approved, or rejected")
		}
		if item.Owner == "" {
			item.Owner = currentWorkspace(ctx).user
		}
	default:
		return item, errors.New("choose a supported workspace item")
	}
	if item.ID == "" {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return item, err
		}
		item.ID = hex.EncodeToString(id[:])
	} else {
		var kind string
		if err := s.db.QueryRowContext(ctx, "SELECT kind FROM workspace_items WHERE source=? AND id=?", source, item.ID).Scan(&kind); err != nil || kind != item.Kind {
			return item, errors.New("saved item is unavailable")
		}
	}
	if item.Kind == "term" || item.Kind == "metric" {
		var used int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace_items AS w,json_each(w.payload,'$.reports') AS reports
			WHERE w.source=? AND w.kind='dashboard' AND reports.value=?`, source, item.ID).Scan(&used)
		if item.Kind == "metric" {
			_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace_items WHERE source=? AND kind='report'
				AND instr(lower(payload), lower(?)) > 0`, source, item.Label).Scan(&used)
		}
		item.UsedBy = used
	}
	raw, err := json.Marshal(item)
	if err != nil {
		return item, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO workspace_items(source,id,kind,label,payload) VALUES(?,?,?,?,?)
		ON CONFLICT(source,id) DO UPDATE SET label=excluded.label,payload=excluded.payload`, source, item.ID, item.Kind, item.Label, raw)
	return item, err
}

func (s *appState) relevantGlossary(ctx context.Context, snapshot, question string) []workspaceItem {
	items, err := s.workspaceItems(ctx, snapshot)
	if err != nil {
		return nil
	}
	qWords := words(question)
	text := " " + strings.Join(qWords, " ") + " "
	type scoredTerm struct {
		item  workspaceItem
		score int
	}
	ranked := []scoredTerm{}
	for _, item := range items {
		if item.Kind != "term" && item.Kind != "metric" && item.Kind != "rule" {
			continue
		}
		labelWords := words(item.Label)
		phrase := strings.Join(labelWords, " ")
		if phrase == "" {
			continue
		}
		score := 0
		if strings.Contains(text, " "+phrase+" ") {
			score += 5
		}
		for _, word := range labelWords {
			if strings.Contains(text, " "+word+" ") {
				score++
			}
		}
		// Soft-match business rules / metrics against definition tokens for NL+RAG grounding.
		if item.Kind == "rule" || item.Kind == "metric" {
			for _, word := range words(item.Definition) {
				if len(word) < 4 {
					continue
				}
				if strings.Contains(text, " "+word+" ") {
					score++
				}
			}
		}
		if score == 0 {
			continue
		}
		ranked = append(ranked, scoredTerm{
			item:  workspaceItem{Label: item.Label, Definition: item.Definition, Plan: item.Plan, Kind: item.Kind, Approval: item.Approval, Owner: item.Owner},
			score: score,
		})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score == ranked[j].score {
			return ranked[i].item.Label < ranked[j].item.Label
		}
		return ranked[i].score > ranked[j].score
	})
	matches := []workspaceItem{}
	for _, item := range ranked {
		matches = append(matches, item.item)
		if len(matches) == 5 {
			break
		}
	}
	return matches
}

func glossarySearch(text string, terms []workspaceItem) string {
	for _, term := range terms {
		text += " " + term.Definition
		if term.Plan != nil {
			text += " " + term.Plan.Table + " " + term.Plan.Measure
		}
	}
	return text
}

type schemaVersion struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}

func (s *appState) schemaVersions(ctx context.Context, id string) ([]schemaVersion, error) {
	source, err := s.workspaceSource(ctx, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT snapshot,created FROM source_versions WHERE source=? ORDER BY created DESC,rowid DESC LIMIT 50", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := []schemaVersion{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		versions = append(versions, schemaVersion{ID: id, At: time.UnixMilli(at)})
	}
	return versions, rows.Err()
}

type schemaChange struct {
	Object string `json:"object"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

func schemaDiff(before, after catalog) []schemaChange {
	index := func(c catalog) map[string]object {
		items := map[string]object{}
		for _, obj := range c.Objects {
			name := obj.Name
			if obj.Namespace != "" {
				name = obj.Namespace + "." + obj.Name
			}
			items[name] = obj
		}
		return items
	}
	old, next := index(before), index(after)
	changes := []schemaChange{}
	for name, obj := range old {
		later, ok := next[name]
		if !ok {
			changes = append(changes, schemaChange{name, "Removed", obj.Kind})
			continue
		}
		if obj.Kind != later.Kind {
			changes = append(changes, schemaChange{name, "Changed kind", obj.Kind + " → " + later.Kind})
		}
		fields := map[string]record{}
		for _, field := range later.Fields {
			fields[recordString(field, "name")] = field
		}
		for _, field := range obj.Fields {
			column := recordString(field, "name")
			switch replacement, exists := fields[column]; {
			case !exists:
				changes = append(changes, schemaChange{name, "Removed column", column})
			case recordString(field, "type") != recordString(replacement, "type"):
				changes = append(changes, schemaChange{name, "Changed column type", column + ": " + recordString(field, "type") + " → " + recordString(replacement, "type")})
			default:
				if !sameJSON(field, replacement) {
					changes = append(changes, schemaChange{name, "Changed column metadata", column})
				}
			}
			delete(fields, column)
		}
		for column := range fields {
			changes = append(changes, schemaChange{name, "Added column", column})
		}
		for _, pair := range []struct {
			label       string
			left, right any
		}{
			{"Foreign keys", obj.References, later.References}, {"Indexes", obj.Indexes, later.Indexes},
			{"Constraints", obj.Constraints, later.Constraints}, {"Validator", obj.Validator, later.Validator},
		} {
			if !sameJSON(pair.left, pair.right) {
				changes = append(changes, schemaChange{name, "Changed " + pair.label, "Compare the two snapshots for details."})
			}
		}
	}
	for name, obj := range next {
		if _, ok := old[name]; !ok {
			changes = append(changes, schemaChange{name, "Added", obj.Kind})
		}
	}
	return changes
}

func sameJSON(a, b any) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return string(left) == string(right)
}

func (s *appState) compareSchemas(ctx context.Context, values url.Values) (record, error) {
	before, err := s.loadCatalog(ctx, values.Get("from"))
	if err != nil {
		return nil, err
	}
	after, err := s.loadCatalog(ctx, values.Get("to"))
	if err != nil {
		return nil, err
	}
	if before.SourceID == "" || before.SourceID != after.SourceID {
		return nil, errors.New("choose snapshots from the same source")
	}
	changes := schemaDiff(before, after)
	edits := make([]domain.SchemaEdit, len(changes))
	for i, change := range changes {
		edits[i] = domain.SchemaEdit{Object: change.Object, Kind: change.Kind, Detail: change.Detail}
	}
	impacts, err := s.schemaImpacts(ctx, after, edits)
	if err != nil {
		return nil, err
	}
	sort.Slice(changes, func(i, j int) bool {
		a, b := changes[i], changes[j]
		if a.Object != b.Object {
			return a.Object < b.Object
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Detail < b.Detail
	})
	result := record{"total": len(changes), "changes": changes[:min(len(changes), 1000)]}
	if len(impacts) > 0 {
		result["impacts"] = impacts
	}
	return result, nil
}
