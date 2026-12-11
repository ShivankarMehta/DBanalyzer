package analyzer

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
)

const schemaPromptBytes = 18000

func words(text string) []string {
	var split strings.Builder
	var previous rune
	for _, r := range text {
		if unicode.IsLower(previous) && unicode.IsUpper(r) {
			split.WriteByte(' ')
		}
		split.WriteRune(unicode.ToLower(r))
		previous = r
	}
	return strings.FieldsFunc(split.String(), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}

func searchWords(text string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, word := range words(text) {
		switch word {
		case "the", "a", "an", "is", "are", "of", "to", "by", "and", "for", "from", "show", "list", "with", "what", "how", "please", "this", "that", "table", "column":
			continue
		}
		if !seen[word] && len(word) > 1 && len(word) <= 128 {
			seen[word] = true
			out = append(out, word)
		}
		if plural := strings.TrimSuffix(word, "s"); len(plural) > 2 && !seen[plural] {
			seen[plural] = true
			out = append(out, plural)
		}
		if len(out) >= 64 {
			break
		}
	}
	return out
}

func objectTerms(obj object) map[string]int {
	weights := map[string]int{}
	add := func(text string, weight int) {
		for _, word := range searchWords(text) {
			weights[word] = max(weights[word], weight)
		}
	}
	add(obj.Name, 12)
	add(obj.Namespace, 2)
	add(obj.Description, 2)
	for _, field := range obj.Fields {
		name, _ := field["name"].(string)
		description, _ := field["description"].(string)
		add(name, 5)
		add(description, 2)
	}
	return weights
}

func (s *appState) saveCatalog(ctx context.Context, c catalog) (catalog, error) {
	c.SnapshotID = ""
	data, err := json.Marshal(c)
	if err != nil {
		return c, err
	}
	hash := sha256.Sum256(data)
	c.SnapshotID = hex.EncodeToString(hash[:])
	meta := c
	meta.Objects = nil
	payload, err := json.Marshal(meta)
	if err != nil {
		return c, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	inserted, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO snapshots(id,meta) VALUES(?,?)", c.SnapshotID, payload)
	if err != nil {
		return c, err
	}
	if c.SourceID != "" {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO source_versions(source,snapshot,created) VALUES(?,?,?)",
			c.SourceID, c.SnapshotID, time.Now().UnixMilli()); err != nil {
			return c, err
		}
	}
	if n, err := inserted.RowsAffected(); err != nil {
		return c, err
	} else if n == 0 {
		return c, tx.Commit()
	}
	saveObject, err := tx.PrepareContext(ctx, "INSERT INTO catalog_objects(snapshot,pos,name,payload) VALUES(?,?,?,?)")
	if err != nil {
		return c, err
	}
	defer saveObject.Close()
	saveTerm, err := tx.PrepareContext(ctx, "INSERT INTO catalog_terms(snapshot,term,pos,weight) VALUES(?,?,?,?)")
	if err != nil {
		return c, err
	}
	defer saveTerm.Close()
	saveEdge, err := tx.PrepareContext(ctx, "INSERT OR IGNORE INTO catalog_edges(snapshot,source,target) VALUES(?,?,?)")
	if err != nil {
		return c, err
	}
	defer saveEdge.Close()
	positions := map[[2]string]int{}
	for i, obj := range c.Objects {
		positions[[2]string{obj.Namespace, obj.Name}] = i
	}
	for i, obj := range c.Objects {
		payload, err := json.Marshal(obj)
		if err != nil {
			return c, err
		}
		if _, err = saveObject.ExecContext(ctx, c.SnapshotID, i, obj.Name, payload); err != nil {
			return c, err
		}
		for term, weight := range objectTerms(obj) {
			if _, err = saveTerm.ExecContext(ctx, c.SnapshotID, term, i, weight); err != nil {
				return c, err
			}
		}
		for _, ref := range obj.References {
			target, _ := ref["target_table"].(string)
			namespace, _ := ref["target_schema"].(string)
			if namespace == "" || c.Engine == "mysql" && namespace == c.Database {
				namespace = obj.Namespace
			}
			if position, ok := positions[[2]string{namespace, target}]; ok && position != i {
				if _, err = saveEdge.ExecContext(ctx, c.SnapshotID, i, position); err != nil {
					return c, err
				}
				if _, err = saveEdge.ExecContext(ctx, c.SnapshotID, position, i); err != nil {
					return c, err
				}
			}
		}
	}
	return c, tx.Commit()
}

func (s *appState) catalogMeta(ctx context.Context, id string) (catalog, error) {
	var c catalog
	var data []byte
	err := s.db.QueryRowContext(ctx, "SELECT meta FROM snapshots WHERE id=?", id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return c, errors.New("schema snapshot is unavailable; inspect the database again")
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, err
	}
	if scope, ok := ctx.Value(workspaceScopeKey{}).(workspaceScope); ok && c.WorkspaceID != scope.id {
		return catalog{}, errors.New("schema snapshot is unavailable in this workspace")
	}
	return c, nil
}

func (s *appState) loadCatalog(ctx context.Context, id string) (catalog, error) {
	c, err := s.catalogMeta(ctx, id)
	if err != nil {
		return c, err
	}
	c.Objects = []object{}
	rows, err := s.db.QueryContext(ctx, "SELECT payload FROM catalog_objects WHERE snapshot=? ORDER BY pos", id)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var obj object
		if err := rows.Scan(&raw); err != nil {
			return c, err
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return c, err
		}
		c.Objects = append(c.Objects, obj)
	}
	return c, rows.Err()
}

func (s *appState) reportCatalog(ctx context.Context, id, table string, neighbors bool) (catalog, error) {
	c, err := s.catalogMeta(ctx, id)
	if err != nil {
		return c, err
	}
	query := "SELECT payload FROM catalog_objects WHERE snapshot=? AND name=?"
	args := []any{id, table}
	if neighbors {
		query = `SELECT payload FROM catalog_objects WHERE snapshot=? AND (name=? OR pos IN
			(SELECT e.target FROM catalog_edges e JOIN catalog_objects b ON b.snapshot=e.snapshot AND b.pos=e.source
			 WHERE e.snapshot=? AND b.name=?)) ORDER BY pos`
		args = append(args, id, table)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var obj object
		if err := rows.Scan(&raw); err != nil {
			return c, err
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return c, err
		}
		c.Objects = append(c.Objects, obj)
	}
	return c, rows.Err()
}

func (s *appState) retrieveCatalog(ctx context.Context, id, question, table string) (catalog, []string, error) {
	return s.retrieveCatalogWithin(ctx, id, question, table, schemaPromptBytes)
}

func (s *appState) retrieveCatalogWithin(ctx context.Context, id, question, table string, budget int) (catalog, []string, error) {
	c, err := s.catalogMeta(ctx, id)
	if err != nil {
		return c, nil, err
	}
	terms := searchWords(question)
	positions := []int{}
	if table != "" {
		var pos int
		err := s.db.QueryRowContext(ctx, "SELECT pos FROM catalog_objects WHERE snapshot=? AND name=?", id, table).Scan(&pos)
		if errors.Is(err, sql.ErrNoRows) {
			return c, nil, errors.New("selected table is outside the snapshot")
		}
		if err != nil {
			return c, nil, err
		}
		positions = append(positions, pos)
	} else if len(terms) > 0 {
		args := []any{id}
		for _, term := range terms {
			args = append(args, term)
		}
		q := "SELECT pos FROM catalog_terms WHERE snapshot=? AND term IN (" +
			strings.TrimSuffix(strings.Repeat("?,", len(terms)), ",") + ") GROUP BY pos ORDER BY SUM(weight) DESC,pos LIMIT 10"
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return c, nil, err
		}
		for rows.Next() {
			var pos int
			if err := rows.Scan(&pos); err != nil {
				rows.Close()
				return c, nil, err
			}
			positions = append(positions, pos)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return c, nil, err
		}
	}
	if len(positions) == 0 && table == "" {
		var count int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM (SELECT 1 FROM catalog_objects WHERE snapshot=? LIMIT 9)", id).Scan(&count); err != nil {
			return c, nil, err
		}
		if count <= 8 {
			for i := 0; i < count; i++ {
				positions = append(positions, i)
			}
		}
	}
	seen := map[int]bool{}
	order := []int{}
	add := func(pos int) {
		if !seen[pos] {
			seen[pos] = true
			order = append(order, pos)
		}
	}
	for _, pos := range positions[:min(3, len(positions))] {
		add(pos)
	}
	if table == "" {
		for _, pos := range positions[:min(3, len(positions))] {
			rows, err := s.db.QueryContext(ctx, "SELECT target FROM catalog_edges WHERE snapshot=? AND source=? ORDER BY target LIMIT 4", id, pos)
			if err != nil {
				return c, nil, err
			}
			for rows.Next() {
				var neighbor int
				if err := rows.Scan(&neighbor); err != nil {
					rows.Close()
					return c, nil, err
				}
				add(neighbor)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return c, nil, err
			}
		}
	}
	for _, pos := range positions {
		add(pos)
	}
	names := []string{}
	c.Objects = []object{}
	if budget < schemaPromptBytes {
		c.Demo = nil
	}
	base, err := json.Marshal(c)
	if err != nil {
		return c, nil, err
	}
	remaining := budget - len(base)
	for _, pos := range order {
		var raw []byte
		var obj object
		if err := s.db.QueryRowContext(ctx, "SELECT payload FROM catalog_objects WHERE snapshot=? AND pos=?", id, pos).Scan(&raw); err != nil {
			return c, nil, err
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			return c, nil, err
		}
		if len(raw)+1 > remaining {
			obj = compactObject(obj, terms)
			raw, err = json.Marshal(obj)
			if err != nil {
				return c, nil, err
			}
		}
		if len(raw)+1 > remaining {
			continue
		}
		remaining -= len(raw) + 1
		c.Objects = append(c.Objects, obj)
		name := obj.Name
		if obj.Namespace != "" {
			name = fmt.Sprintf("%s.%s", obj.Namespace, name)
		}
		names = append(names, name)
	}
	return c, names, nil
}

func compactObject(obj object, terms []string) object {
	obj.Partial = true
	obj.Indexes, obj.Constraints, obj.Validator = nil, nil, nil
	obj.Description = ""
	obj.References = obj.References[:min(12, len(obj.References))]
	fields := make([]record, 0, len(obj.Fields))
	score := func(field record) int {
		name, _ := field["name"].(string)
		n := 0
		for _, word := range searchWords(name) {
			for _, term := range terms {
				if word == term {
					n++
				}
			}
		}
		return n
	}
	for _, field := range obj.Fields {
		fields = append(fields, record{"name": field["name"], "type": field["type"], "source": field["source"]})
	}
	sort.SliceStable(fields, func(i, j int) bool { return score(fields[i]) > score(fields[j]) })
	obj.Fields = fields[:min(24, len(fields))]
	return obj
}
