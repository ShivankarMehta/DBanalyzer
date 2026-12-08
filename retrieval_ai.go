package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
)

const retrievalAISchema = `
CREATE TABLE IF NOT EXISTS managed_embedding_indexes(
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, name TEXT NOT NULL,
  model TEXT NOT NULL, chunks INTEGER NOT NULL, created INTEGER NOT NULL DEFAULT (unixepoch()));
CREATE INDEX IF NOT EXISTS managed_embedding_indexes_ws ON managed_embedding_indexes(workspace, created DESC);
CREATE TABLE IF NOT EXISTS managed_embedding_chunks(
  index_id TEXT NOT NULL REFERENCES managed_embedding_indexes(id) ON DELETE CASCADE,
  ordinal INTEGER NOT NULL, kind TEXT NOT NULL, source TEXT NOT NULL,
  content TEXT NOT NULL, embedding BLOB, attributes TEXT NOT NULL DEFAULT '{}',
  PRIMARY KEY(index_id, ordinal));
CREATE INDEX IF NOT EXISTS managed_embedding_chunks_text ON managed_embedding_chunks(index_id, content);
`

type retrievalAIRequest struct {
	Action    string            `json:"action"`
	Snapshot  string            `json:"snapshot_id,omitempty"`
	IndexID   string            `json:"index_id,omitempty"`
	Name      string            `json:"name,omitempty"`
	Model     string            `json:"model,omitempty"`
	Query     string            `json:"query,omitempty"`
	Keyword   string            `json:"keyword,omitempty"`
	Filter    map[string]string `json:"filter,omitempty"`
	Limit     int               `json:"limit,omitempty"`
	Documents []retrievalDoc    `json:"documents,omitempty"`
}

type retrievalDoc struct {
	Kind       string            `json:"kind"`
	Source     string            `json:"source"`
	Content    string            `json:"content"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

type retrievalHit struct {
	Source     string            `json:"source"`
	Kind       string            `json:"kind"`
	Content    string            `json:"content"`
	Score      float64           `json:"score"`
	Vector     float64           `json:"vector_score,omitempty"`
	Keyword    float64           `json:"keyword_score,omitempty"`
	FTS        float64           `json:"fts_score,omitempty"`
	SQL        float64           `json:"sql_score,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

type schemaGraphNode struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
}

type schemaGraphEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Label  string `json:"label,omitempty"`
}

type retrievalAIResult struct {
	IndexID     string            `json:"index_id,omitempty"`
	Name        string            `json:"name,omitempty"`
	Chunks      int               `json:"chunks,omitempty"`
	Hits        []retrievalHit    `json:"hits,omitempty"`
	Compressed  string            `json:"compressed_context,omitempty"`
	Nodes       []schemaGraphNode `json:"nodes,omitempty"`
	Edges       []schemaGraphEdge `json:"edges,omitempty"`
	Indexes     []record          `json:"indexes,omitempty"`
	Mode        string            `json:"mode,omitempty"`
	UsedObjects []string          `json:"used_objects,omitempty"`
	Engine      string            `json:"engine,omitempty"`
	Capability  *engineCapability `json:"engine_capability,omitempty"`
}

func (s *appState) runRetrievalAI(ctx context.Context, input retrievalAIRequest) (retrievalAIResult, error) {
	switch input.Action {
	case "", "search":
		return s.hybridRetrieve(ctx, input)
	case "index":
		return s.indexManagedEmbeddings(ctx, input)
	case "list":
		return s.listManagedEmbeddingIndexes(ctx)
	case "graph":
		return s.schemaGraphRetrieve(ctx, input)
	case "seed-schema":
		return s.seedSchemaEmbeddings(ctx, input)
	case "reindex":
		return s.reindexManagedEmbeddings(ctx, input)
	default:
		return retrievalAIResult{}, errors.New("choose search, index, list, graph, seed-schema, or reindex")
	}
}

func (s *appState) reindexManagedEmbeddings(ctx context.Context, input retrievalAIRequest) (retrievalAIResult, error) {
	workspace := currentWorkspace(ctx).id
	indexID := strings.TrimSpace(input.IndexID)
	name := strings.TrimSpace(input.Name)
	if indexID != "" {
		var existingName string
		err := s.db.QueryRowContext(ctx, `SELECT name FROM managed_embedding_indexes WHERE id=? AND workspace=?`, indexID, workspace).Scan(&existingName)
		if err != nil {
			return retrievalAIResult{}, errors.New("embedding index not found for reindex")
		}
		if name == "" {
			name = existingName
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM managed_embedding_chunks WHERE index_id=?`, indexID); err != nil {
			return retrievalAIResult{}, errors.New("could not clear embedding chunks for reindex")
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM managed_embedding_indexes WHERE id=? AND workspace=?`, indexID, workspace); err != nil {
			return retrievalAIResult{}, errors.New("could not remove embedding index for reindex")
		}
	}
	if input.Snapshot == "" {
		return retrievalAIResult{}, errors.New("inspect a source before reindexing schema embeddings")
	}
	result, err := s.seedSchemaEmbeddings(ctx, retrievalAIRequest{
		Snapshot: input.Snapshot, Name: name, Model: input.Model,
	})
	if err != nil {
		return result, err
	}
	result.Mode = "reindex"
	return result, nil
}

func (s *appState) listManagedEmbeddingIndexes(ctx context.Context) (retrievalAIResult, error) {
	workspace := currentWorkspace(ctx).id
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,model,chunks,created FROM managed_embedding_indexes
		WHERE workspace=? ORDER BY created DESC LIMIT 50`, workspace)
	if err != nil {
		return retrievalAIResult{}, errors.New("could not list embedding indexes")
	}
	defer rows.Close()
	items := []record{}
	for rows.Next() {
		var id, name, model string
		var chunks int
		var created int64
		if err := rows.Scan(&id, &name, &model, &chunks, &created); err != nil {
			return retrievalAIResult{}, err
		}
		items = append(items, record{"id": id, "name": name, "model": model, "chunks": chunks, "created": created})
	}
	return retrievalAIResult{Indexes: items, Mode: "list"}, rows.Err()
}

func (s *appState) indexManagedEmbeddings(ctx context.Context, input retrievalAIRequest) (retrievalAIResult, error) {
	workspace := currentWorkspace(ctx).id
	name := strings.TrimSpace(input.Name)
	if name == "" || len(name) > 120 {
		return retrievalAIResult{}, errors.New("enter an index name up to 120 characters")
	}
	if len(input.Documents) == 0 || len(input.Documents) > 200 {
		return retrievalAIResult{}, errors.New("provide 1–200 documents to embed")
	}
	model := strings.TrimSpace(input.Model)
	if model == "" {
		model = "nomic-embed-text"
	}
	id := rand.Text()
	texts := make([]string, len(input.Documents))
	for i, doc := range input.Documents {
		content := strings.TrimSpace(doc.Content)
		if content == "" || len(content) > 4000 {
			return retrievalAIResult{}, errors.New("each document needs non-empty content up to 4,000 characters")
		}
		texts[i] = content
	}
	var vectors [][]float32
	if documentEmbeddingModel(model) {
		if embedded, err := embedDocumentText(ctx, model, texts); err == nil {
			vectors = embedded
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return retrievalAIResult{}, errors.New("could not start embedding index write")
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO managed_embedding_indexes(id,workspace,name,model,chunks) VALUES(?,?,?,?,?)`,
		id, workspace, name, model, len(input.Documents)); err != nil {
		return retrievalAIResult{}, errors.New("could not create embedding index")
	}
	for i, doc := range input.Documents {
		attrs, _ := json.Marshal(doc.Attributes)
		var blob []byte
		if len(vectors) == len(input.Documents) {
			blob, err = encodeFloat32Blob(vectors[i])
			if err != nil {
				return retrievalAIResult{}, err
			}
		}
		kind := strings.TrimSpace(doc.Kind)
		if kind == "" {
			kind = "text"
		}
		source := strings.TrimSpace(doc.Source)
		if source == "" {
			source = name
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO managed_embedding_chunks(index_id,ordinal,kind,source,content,embedding,attributes)
			VALUES(?,?,?,?,?,?,?)`, id, i, kind, source, texts[i], blob, string(attrs)); err != nil {
			return retrievalAIResult{}, errors.New("could not write embedding chunk")
		}
	}
	if err := tx.Commit(); err != nil {
		return retrievalAIResult{}, errors.New("could not commit embedding index")
	}
	mode := "keyword-only"
	if len(vectors) == len(input.Documents) {
		mode = "vector+keyword"
	}
	return retrievalAIResult{IndexID: id, Name: name, Chunks: len(input.Documents), Mode: mode}, nil
}

func (s *appState) seedSchemaEmbeddings(ctx context.Context, input retrievalAIRequest) (retrievalAIResult, error) {
	if input.Snapshot == "" {
		return retrievalAIResult{}, errors.New("inspect a source before seeding schema embeddings")
	}
	c, err := s.loadCatalog(ctx, input.Snapshot)
	if err != nil {
		return retrievalAIResult{}, err
	}
	engineID := resolveEngineID(c, c.Engine)
	cap := engineCapabilityFor(engineID)
	docs := make([]retrievalDoc, 0, min(80, len(c.Objects)))
	for _, obj := range c.Objects[:min(80, len(c.Objects))] {
		fields := make([]string, 0, min(12, len(obj.Fields)))
		for _, field := range obj.Fields[:min(12, len(obj.Fields))] {
			fields = append(fields, recordString(field, "name"))
		}
		content := obj.Kind + " " + obj.Name + " columns: " + strings.Join(fields, ", ")
		if obj.Description != "" {
			content += ". " + obj.Description
		}
		docs = append(docs, retrievalDoc{
			Kind: "schema", Source: obj.Name, Content: content,
			Attributes: map[string]string{"engine": c.Engine, "object": obj.Name},
		})
	}
	glossary := s.relevantGlossary(ctx, input.Snapshot, "metric definition business rule")
	for _, term := range glossary {
		docs = append(docs, retrievalDoc{
			Kind: "glossary", Source: term.Label, Content: term.Label + ": " + term.Definition,
			Attributes: map[string]string{"approval": term.Approval, "owner": term.Owner},
		})
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = "schema-" + engineID
	}
	result, err := s.indexManagedEmbeddings(ctx, retrievalAIRequest{Name: name, Model: input.Model, Documents: docs})
	if err != nil {
		return result, err
	}
	result.Engine = engineID
	result.Capability = &cap
	result.Mode = cap.Retrieval
	return result, nil
}

func reciprocalRankFusion(vectorRanks, keywordRanks map[string]int, k float64) map[string]float64 {
	return reciprocalRankFusionLanes(k, vectorRanks, keywordRanks)
}

func reciprocalRankFusionLanes(k float64, lanes ...map[string]int) map[string]float64 {
	if k <= 0 {
		k = 60
	}
	scores := map[string]float64{}
	for _, lane := range lanes {
		for id, rank := range lane {
			if rank <= 0 {
				continue
			}
			scores[id] += 1.0 / (k + float64(rank))
		}
	}
	return scores
}

func ftsScore(content string, terms []string) float64 {
	if len(terms) == 0 {
		return 0
	}
	lower := strings.ToLower(content)
	words := searchWords(lower)
	if len(words) == 0 {
		return 0
	}
	freq := map[string]int{}
	for _, word := range words {
		freq[word]++
	}
	score := 0.0
	matched := 0
	for _, term := range terms {
		count := freq[term]
		if count == 0 && strings.Contains(lower, term) {
			count = 1
		}
		if count == 0 {
			continue
		}
		matched++
		// BM25-ish saturation without needing corpus DF.
		tf := float64(count)
		score += (tf * 2.2) / (tf + 1.2)
	}
	if matched == 0 {
		return 0
	}
	return (score / float64(len(terms))) * (float64(matched) / float64(len(terms)))
}

func sqlFilterScore(attrs map[string]string, kind, source string, filter map[string]string, queryTerms []string) float64 {
	if len(attrs) == 0 && kind == "" && source == "" {
		return 0
	}
	score := 0.0
	if len(filter) > 0 {
		hits := 0
		for key, want := range filter {
			got := attrs[key]
			if key == "kind" {
				got = kind
			}
			if key == "source" {
				got = source
			}
			if got == want {
				hits++
			}
		}
		score += float64(hits) / float64(len(filter))
	}
	if len(queryTerms) > 0 {
		blob := strings.ToLower(kind + " " + source)
		for _, value := range attrs {
			blob += " " + strings.ToLower(value)
		}
		matched := 0
		for _, term := range queryTerms {
			if strings.Contains(blob, term) {
				matched++
			}
		}
		score += 0.5 * (float64(matched) / float64(len(queryTerms)))
	}
	if score > 1 {
		return 1
	}
	return score
}

func compressRetrievalHits(hits []retrievalHit, budget int) string {
	if budget <= 0 {
		budget = 1800
	}
	parts := []string{}
	used := 0
	for _, hit := range hits {
		snippet := strings.TrimSpace(hit.Content)
		prefix := "[" + hit.Kind + ":" + hit.Source + "] "
		room := budget - used
		if room <= len(prefix)+8 {
			if len(parts) == 0 && room > len(prefix)+1 {
				cut := room - len(prefix) - 1
				if cut > len(snippet) {
					cut = len(snippet)
				}
				parts = append(parts, prefix+snippet[:cut]+"...")
			}
			break
		}
		maxSnippet := 320
		if avail := room - len(prefix) - 1; avail < maxSnippet {
			maxSnippet = avail
		}
		if len(snippet) > maxSnippet {
			snippet = snippet[:maxSnippet] + "..."
		}
		line := prefix + snippet
		parts = append(parts, line)
		used += len(line) + 1
	}
	return strings.Join(parts, "\n")
}

func (s *appState) hybridRetrieve(ctx context.Context, input retrievalAIRequest) (retrievalAIResult, error) {
	workspace := currentWorkspace(ctx).id
	query := strings.TrimSpace(input.Query)
	if query == "" || len(query) > 2000 {
		return retrievalAIResult{}, errors.New("enter a retrieval query up to 2,000 characters")
	}
	limit := input.Limit
	if limit <= 0 {
		limit = 8
	}
	if limit > 25 {
		limit = 25
	}
	indexID := strings.TrimSpace(input.IndexID)
	if indexID == "" {
		err := s.db.QueryRowContext(ctx, `SELECT id FROM managed_embedding_indexes WHERE workspace=? ORDER BY created DESC LIMIT 1`, workspace).Scan(&indexID)
		if errors.Is(err, sql.ErrNoRows) {
			return retrievalAIResult{}, errors.New("create or seed a managed embedding index first")
		}
		if err != nil {
			return retrievalAIResult{}, errors.New("could not select an embedding index")
		}
	}
	var model string
	err := s.db.QueryRowContext(ctx, `SELECT model FROM managed_embedding_indexes WHERE id=? AND workspace=?`, indexID, workspace).Scan(&model)
	if errors.Is(err, sql.ErrNoRows) {
		return retrievalAIResult{}, errors.New("embedding index not found")
	}
	if err != nil {
		return retrievalAIResult{}, errors.New("could not load embedding index")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ordinal,kind,source,content,embedding,attributes FROM managed_embedding_chunks
		WHERE index_id=? ORDER BY ordinal`, indexID)
	if err != nil {
		return retrievalAIResult{}, errors.New("could not read embedding chunks")
	}
	defer rows.Close()

	type chunk struct {
		ID         string
		Kind       string
		Source     string
		Content    string
		Embedding  []float32
		Attributes map[string]string
	}
	chunks := []chunk{}
	for rows.Next() {
		var ordinal int
		var kind, source, content, attrs string
		var blob []byte
		if err := rows.Scan(&ordinal, &kind, &source, &content, &blob, &attrs); err != nil {
			return retrievalAIResult{}, err
		}
		item := chunk{ID: indexID + ":" + strconv.Itoa(ordinal), Kind: kind, Source: source, Content: content}
		_ = json.Unmarshal([]byte(attrs), &item.Attributes)
		if item.Attributes == nil {
			item.Attributes = map[string]string{}
		}
		if len(blob) > 0 {
			if vector, err := decodeFloat32Blob(blob); err == nil {
				item.Embedding = vector
			}
		}
		if len(input.Filter) > 0 {
			ok := true
			for key, want := range input.Filter {
				if item.Attributes[key] != want && !(key == "kind" && item.Kind == want) && !(key == "source" && item.Source == want) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		chunks = append(chunks, item)
	}
	if err := rows.Err(); err != nil {
		return retrievalAIResult{}, err
	}

	keyword := strings.TrimSpace(input.Keyword)
	if keyword == "" {
		keyword = query
	}
	terms := searchWords(keyword)
	queryTerms := searchWords(query)
	type scored struct {
		chunk
		vector  float64
		keyword float64
		fts     float64
		sql     float64
	}
	scoredChunks := make([]scored, 0, len(chunks))
	for _, item := range chunks {
		kw := 0.0
		lower := strings.ToLower(item.Content)
		for _, term := range terms {
			if strings.Contains(lower, term) {
				kw += 1
			}
		}
		if len(terms) > 0 {
			kw = kw / float64(len(terms))
		}
		fts := ftsScore(item.Content, terms)
		sql := sqlFilterScore(item.Attributes, item.Kind, item.Source, input.Filter, queryTerms)
		scoredChunks = append(scoredChunks, scored{chunk: item, keyword: kw, fts: fts, sql: sql})
	}

	var queryVector []float32
	if documentEmbeddingModel(model) {
		if vectors, err := embedDocumentText(ctx, model, []string{query}); err == nil && len(vectors) > 0 {
			queryVector = vectors[0]
		}
	}
	for i := range scoredChunks {
		if len(queryVector) > 0 && len(scoredChunks[i].Embedding) > 0 {
			scoredChunks[i].vector = cosineSimilarity(queryVector, scoredChunks[i].Embedding)
		}
	}

	vectorOrder := append([]scored(nil), scoredChunks...)
	sort.SliceStable(vectorOrder, func(i, j int) bool { return vectorOrder[i].vector > vectorOrder[j].vector })
	ftsOrder := append([]scored(nil), scoredChunks...)
	sort.SliceStable(ftsOrder, func(i, j int) bool {
		if ftsOrder[i].fts == ftsOrder[j].fts {
			return ftsOrder[i].keyword > ftsOrder[j].keyword
		}
		return ftsOrder[i].fts > ftsOrder[j].fts
	})
	engineID := ""
	if input.Snapshot != "" {
		if cat, err := s.loadCatalog(ctx, input.Snapshot); err == nil {
			engineID = resolveEngineID(cat, cat.Engine)
		}
	}
	if engineID == "" && len(scoredChunks) > 0 {
		engineID = scoredChunks[0].Attributes["engine"]
	}
	cap := engineCapabilityFor(engineID)
	useSQLLane := engineID == "" || cap.HybridSQL || len(input.Filter) > 0
	sqlOrder := append([]scored(nil), scoredChunks...)
	sort.SliceStable(sqlOrder, func(i, j int) bool { return sqlOrder[i].sql > sqlOrder[j].sql })
	vectorRanks, ftsRanks, sqlRanks := map[string]int{}, map[string]int{}, map[string]int{}
	for i, item := range vectorOrder {
		if item.vector > 0 {
			vectorRanks[item.ID] = i + 1
		}
	}
	for i, item := range ftsOrder {
		if item.fts > 0 || item.keyword > 0 {
			ftsRanks[item.ID] = i + 1
		}
	}
	if useSQLLane {
		for i, item := range sqlOrder {
			if item.sql > 0 {
				sqlRanks[item.ID] = i + 1
			}
		}
	}
	fused := reciprocalRankFusionLanes(60, vectorRanks, ftsRanks, sqlRanks)
	// Keep keyword-only recall when FTS/SQL lanes are empty (e.g. no filters).
	if len(fused) == 0 {
		keywordRanks := map[string]int{}
		keywordOrder := append([]scored(nil), scoredChunks...)
		sort.SliceStable(keywordOrder, func(i, j int) bool { return keywordOrder[i].keyword > keywordOrder[j].keyword })
		for i, item := range keywordOrder {
			keywordRanks[item.ID] = i + 1
		}
		fused = reciprocalRankFusionLanes(60, vectorRanks, keywordRanks)
	}
	byID := map[string]scored{}
	for _, item := range scoredChunks {
		byID[item.ID] = item
	}
	type ranked struct {
		id    string
		score float64
	}
	order := make([]ranked, 0, len(fused))
	for id, score := range fused {
		order = append(order, ranked{id: id, score: score})
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].score > order[j].score })
	hits := make([]retrievalHit, 0, limit)
	used := []string{}
	seenUsed := map[string]bool{}
	for _, item := range order {
		if len(hits) >= limit {
			break
		}
		chunk := byID[item.id]
		if chunk.keyword <= 0 && chunk.vector <= 0 && chunk.fts <= 0 && chunk.sql <= 0 {
			continue
		}
		hits = append(hits, retrievalHit{
			Source: chunk.Source, Kind: chunk.Kind, Content: chunk.Content,
			Score: item.score, Vector: math.Max(0, chunk.vector), Keyword: chunk.keyword,
			FTS: chunk.fts, SQL: chunk.sql, Attributes: chunk.Attributes,
		})
		if chunk.Source != "" && !seenUsed[chunk.Source] {
			seenUsed[chunk.Source] = true
			used = append(used, chunk.Source)
		}
	}
	mode := "hybrid-rrf-vector-sql-fts"
	if !useSQLLane {
		mode = "hybrid-rrf-vector-fts"
		if len(queryVector) == 0 {
			mode = "fts+keyword"
		}
		if engineID != "" {
			mode += " · " + cap.MaturityLabel
		}
	} else if len(queryVector) == 0 {
		mode = "hybrid-rrf-sql-fts"
	}
	if useSQLLane && len(input.Filter) == 0 && len(sqlRanks) == 0 {
		if len(queryVector) == 0 {
			mode = "fts+keyword"
		} else {
			mode = "hybrid-rrf-vector-fts"
		}
	}
	result := retrievalAIResult{
		IndexID: indexID, Hits: hits, Compressed: compressRetrievalHits(hits, 1800), Mode: mode, UsedObjects: used,
	}
	if engineID != "" {
		result.Engine = engineID
		result.Capability = &cap
	}
	return result, nil
}

func (s *appState) schemaGraphRetrieve(ctx context.Context, input retrievalAIRequest) (retrievalAIResult, error) {
	if input.Snapshot == "" {
		return retrievalAIResult{}, errors.New("inspect a source before graph retrieval")
	}
	query := strings.TrimSpace(input.Query)
	if query == "" {
		query = "schema"
	}
	budget := 6000
	scoped, names, err := s.retrieveCatalogWithin(ctx, input.Snapshot, query, "", budget)
	if err != nil {
		return retrievalAIResult{}, err
	}
	nodes := make([]schemaGraphNode, 0, len(scoped.Objects))
	edges := []schemaGraphEdge{}
	seenNode := map[string]bool{}
	for _, obj := range scoped.Objects {
		id := obj.Name
		if !seenNode[id] {
			nodes = append(nodes, schemaGraphNode{ID: id, Label: obj.Name, Kind: obj.Kind})
			seenNode[id] = true
		}
		for _, ref := range obj.References {
			target := recordString(ref, "table")
			if target == "" {
				target = recordString(ref, "referenced_table")
			}
			if target == "" {
				continue
			}
			if !seenNode[target] {
				nodes = append(nodes, schemaGraphNode{ID: target, Label: target, Kind: "table"})
				seenNode[target] = true
			}
			label := recordString(ref, "column")
			edges = append(edges, schemaGraphEdge{Source: id, Target: target, Label: label})
		}
	}
	// Also pull neighbor edges from the catalog graph index for large schemas.
	rows, err := s.db.QueryContext(ctx, `SELECT o.name, t.name FROM catalog_edges e
		JOIN catalog_objects o ON o.snapshot=e.snapshot AND o.pos=e.source
		JOIN catalog_objects t ON t.snapshot=e.snapshot AND t.pos=e.target
		WHERE e.snapshot=? LIMIT 80`, input.Snapshot)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var source, target string
			if rows.Scan(&source, &target) != nil {
				break
			}
			if !seenNode[source] {
				nodes = append(nodes, schemaGraphNode{ID: source, Label: source, Kind: "table"})
				seenNode[source] = true
			}
			if !seenNode[target] {
				nodes = append(nodes, schemaGraphNode{ID: target, Label: target, Kind: "table"})
				seenNode[target] = true
			}
			edges = append(edges, schemaGraphEdge{Source: source, Target: target, Label: "catalog_edge"})
		}
	}
	hits := make([]retrievalHit, 0, len(nodes))
	for _, node := range nodes[:min(12, len(nodes))] {
		hits = append(hits, retrievalHit{Source: node.ID, Kind: "schema-graph", Content: node.Kind + " " + node.Label, Score: 1})
	}
	return retrievalAIResult{
		Nodes: nodes, Edges: edges, Hits: hits, Compressed: compressRetrievalHits(hits, 1200),
		UsedObjects: names, Mode: "schema-graph",
	}, nil
}
