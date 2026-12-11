package analyzer

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

func mariaDocumentTable(dimensions int) (string, error) {
	if dimensions < 1 || dimensions > 16000 {
		return "", errors.New("unsupported embedding dimension")
	}
	return fmt.Sprintf("`dbanalyzer_document_chunks_%d`", dimensions), nil
}

func indexMariaDocument(ctx context.Context, cfg connection, model string, chunks []documentChunk) (string, error) {
	if len(chunks) == 0 {
		return "", errors.New("no document text to index")
	}
	db, err := openRelational(inspection{Engine: "mysql", ConnectorID: "mariadb", Config: cfg})
	if err != nil {
		return "", err
	}
	defer db.Close()
	embed := func(batch []documentChunk) ([][]float32, error) {
		texts := make([]string, len(batch))
		for i, chunk := range batch {
			texts[i] = chunk.Text
		}
		return embedDocumentText(ctx, model, texts)
	}
	const batchSize = 16
	first, err := embed(chunks[:min(batchSize, len(chunks))])
	if err != nil {
		return "", err
	}
	dimensions := len(first[0])
	table, err := mariaDocumentTable(dimensions)
	if err != nil {
		return "", err
	}
	// MariaDB commits DDL implicitly. Provision the empty store before the document transaction.
	_, err = db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		scope VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		document_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
		ordinal INT NOT NULL, model VARCHAR(150) CHARACTER SET ascii COLLATE ascii_bin NOT NULL, page INT NOT NULL,
		content MEDIUMTEXT NOT NULL, embedding VECTOR(%d) NOT NULL,
		PRIMARY KEY(scope,document_id,ordinal)) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`, table, dimensions))
	if err != nil {
		return "", errors.New("MariaDB 11.7+ and permission to create the native vector document table are required")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id := rand.Text()
	for start := 0; start < len(chunks); start += batchSize {
		batch := chunks[start:min(start+batchSize, len(chunks))]
		vectors := first
		if start != 0 {
			vectors, err = embed(batch)
			if err != nil {
				return "", err
			}
		}
		for i, vector := range vectors {
			if len(vector) != dimensions {
				return "", errors.New("embedding dimensions changed during indexing")
			}
			encoded, err := json.Marshal(vector)
			if err != nil {
				return "", err
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO "+table+
				" (scope,document_id,ordinal,model,page,content,embedding) VALUES(?,?,?,?,?,?,VEC_FromText(?))",
				agentDataScope(ctx), id, start+i, model, batch[i].Page, batch[i].Text, string(encoded)); err != nil {
				return "", errors.New("could not write the MariaDB vector document")
			}
		}
	}
	return id, tx.Commit()
}

func searchMariaDocument(ctx context.Context, input documentQuestion, question string) ([]documentChunk, error) {
	db, err := openRelational(inspection{Engine: "mysql", ConnectorID: "mariadb", Config: input.Config})
	if err != nil {
		return nil, err
	}
	defer db.Close()
	vectors, err := embedDocumentText(ctx, input.Model, []string{question})
	if err != nil {
		return nil, err
	}
	table, err := mariaDocumentTable(len(vectors[0]))
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(vectors[0])
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "SELECT page,content FROM "+table+
		" WHERE scope=? AND document_id=? AND model=? ORDER BY VEC_DISTANCE_COSINE(embedding,VEC_FromText(?)),ordinal LIMIT 4",
		agentDataScope(ctx), input.ID, input.Model, string(encoded))
	if err != nil {
		return nil, errors.New("could not search MariaDB; check the document ID, embedding model, and permissions")
	}
	return readDocumentExcerpts(rows)
}
