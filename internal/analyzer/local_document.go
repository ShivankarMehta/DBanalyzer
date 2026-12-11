package analyzer

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const localDocumentSchema = `
CREATE TABLE IF NOT EXISTS local_documents(
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, name TEXT NOT NULL, chunks INTEGER NOT NULL,
  created INTEGER NOT NULL DEFAULT (unixepoch()));
CREATE TABLE IF NOT EXISTS local_document_chunks(
  document_id TEXT NOT NULL REFERENCES local_documents(id) ON DELETE CASCADE,
  ordinal INTEGER NOT NULL, page INTEGER NOT NULL, content TEXT NOT NULL, embedding BLOB NOT NULL,
  PRIMARY KEY(document_id, ordinal));
CREATE INDEX IF NOT EXISTS local_documents_workspace ON local_documents(workspace, created DESC);
`

type localDocumentQuestion struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	Model    string `json:"model,omitempty"`
}

func localDocumentsEnabled() bool {
	return os.Getenv("ANALYZER_RENDER_DEMO") != "1"
}

func (s *appState) uploadLocalDocument(w http.ResponseWriter, r *http.Request) (record, error) {
	if !localDocumentsEnabled() {
		return nil, errors.New("local document upload is unavailable on the public demo")
	}
	if !documentIndexLock.TryLock() {
		return nil, errors.New("a document is already being indexed")
	}
	defer documentIndexLock.Unlock()
	r.Body = http.MaxBytesReader(w, r.Body, documentPDFLimit+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		return nil, errors.New("could not read the upload; choose a PDF up to 64 MiB")
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("pdf")
	if err != nil {
		return nil, errors.New("choose a PDF to upload")
	}
	defer file.Close()
	if header.Size < 5 || header.Size > documentPDFLimit {
		return nil, errors.New("choose a PDF up to 64 MiB")
	}
	model := strings.TrimSpace(r.FormValue("model"))
	if model == "" {
		model = "nomic-embed-text"
	}
	if !documentEmbeddingModel(model) {
		return nil, errors.New("choose a local embedding model ID")
	}
	chunks, err := pdfDocumentChunks(r.Context(), file, header.Size)
	if err != nil {
		return nil, err
	}
	id, err := s.indexLocalDocument(r.Context(), header.Filename, model, chunks)
	if err != nil {
		return nil, err
	}
	return record{"id": id, "chunks": len(chunks), "storage": "local"}, nil
}

func (s *appState) indexLocalDocument(ctx context.Context, name, model string, chunks []documentChunk) (string, error) {
	workspace := currentWorkspace(ctx).id
	id := rand.Text()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", errors.New("could not start local document indexing")
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT INTO local_documents(id,workspace,name,chunks) VALUES(?,?,?,?)",
		id, workspace, filepath.Base(name), len(chunks)); err != nil {
		return "", errors.New("could not save the local document")
	}
	for start := 0; start < len(chunks); start += 16 {
		batch := chunks[start:min(start+16, len(chunks))]
		texts := make([]string, len(batch))
		for i, chunk := range batch {
			texts[i] = chunk.Text
		}
		vectors, err := embedDocumentText(ctx, model, texts)
		if err != nil {
			return "", err
		}
		for i, vector := range vectors {
			blob, err := encodeFloat32Blob(vector)
			if err != nil {
				return "", err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO local_document_chunks(document_id,ordinal,page,content,embedding)
				VALUES(?,?,?,?,?)`, id, start+i, batch[i].Page, batch[i].Text, blob); err != nil {
				return "", errors.New("could not write local document chunks")
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return "", errors.New("could not commit the local document index")
	}
	return id, nil
}

func encodeFloat32Blob(values []float32) ([]byte, error) {
	buf := make([]byte, 4*len(values))
	for i, value := range values {
		if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
			return nil, errors.New("the embedding model returned a non-finite vector")
		}
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(value))
	}
	return buf, nil
}

func decodeFloat32Blob(data []byte) ([]float32, error) {
	if len(data)%4 != 0 || len(data) == 0 {
		return nil, errors.New("invalid stored embedding")
	}
	values := make([]float32, len(data)/4)
	for i := range values {
		values[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
	}
	return values, nil
}

func cosineSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return -1
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return -1
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

func (s *appState) askLocalDocument(ctx context.Context, input localDocumentQuestion) (record, error) {
	if !localDocumentsEnabled() {
		return nil, errors.New("local documents are unavailable on the public demo")
	}
	workspace := currentWorkspace(ctx).id
	var name string
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT name,chunks FROM local_documents WHERE id=? AND workspace=?", input.ID, workspace).Scan(&name, &count)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("document not found in this workspace")
	}
	if err != nil {
		return nil, errors.New("could not load the local document")
	}
	model := strings.TrimSpace(input.Model)
	if model == "" {
		model = "nomic-embed-text"
	}
	vectors, err := embedDocumentText(ctx, model, []string{input.Question})
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT page,content,embedding FROM local_document_chunks WHERE document_id=? ORDER BY ordinal", input.ID)
	if err != nil {
		return nil, errors.New("could not read local document chunks")
	}
	defer rows.Close()
	type hit struct {
		Page  int
		Text  string
		Score float64
	}
	hits := []hit{}
	for rows.Next() {
		var page int
		var text string
		var blob []byte
		if rows.Scan(&page, &text, &blob) != nil {
			return nil, errors.New("could not decode local document chunks")
		}
		vector, err := decodeFloat32Blob(blob)
		if err != nil {
			continue
		}
		hits = append(hits, hit{Page: page, Text: text, Score: cosineSimilarity(vectors[0], vector)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := 0; i < len(hits); i++ {
		for j := i + 1; j < len(hits); j++ {
			if hits[j].Score > hits[i].Score {
				hits[i], hits[j] = hits[j], hits[i]
			}
		}
	}
	if len(hits) > 4 {
		hits = hits[:4]
	}
	excerpts := make([]record, 0, len(hits))
	var contextBuilder strings.Builder
	for _, item := range hits {
		excerpts = append(excerpts, record{"page": item.Page, "text": item.Text, "score": item.Score})
		contextBuilder.WriteString(item.Text)
		contextBuilder.WriteString("\n\n")
	}
	answer := "No matching excerpts were found in the local document index."
	if len(hits) > 0 {
		narrative, genErr := answerFromDocumentContext(ctx, input.Question, contextBuilder.String())
		if genErr != nil {
			answer = "Retrieved local excerpts are shown below. Start Ollama to generate a narrative answer."
		} else {
			answer = narrative
		}
	}
	return record{
		"answer": answer, "excerpts": excerpts, "document": name, "chunks": count,
		"storage": "local", "trust": record{
			"source": "local state-dir vectors", "masked": false, "truncated": count > len(hits),
		},
	}, nil
}

func answerFromDocumentContext(ctx context.Context, question, contextText string) (string, error) {
	config, key, err := selectedCredentialsFor(ctx)
	if err != nil {
		return "", err
	}
	messages := []message{
		{Role: "system", Content: "Answer using only the provided document excerpts. Cite page numbers when present. If the excerpts are insufficient, say so."},
		{Role: "user", Content: "Question:\n" + question + "\n\nExcerpts:\n" + contextText},
	}
	return generateWith(ctx, analysisAIConfig(config), key, messages)
}
