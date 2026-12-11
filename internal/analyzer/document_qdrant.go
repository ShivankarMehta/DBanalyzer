package analyzer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

type qdrantPoint struct {
	ID      string    `json:"id"`
	Vector  []float32 `json:"vector"`
	Payload record    `json:"payload"`
}

func qdrantDocumentEndpoint(cfg connection, loopbackOnly bool) (url.URL, error) {
	if !vectorCloudName.MatchString(cfg.Database) {
		return url.URL{}, errors.New("enter a Qdrant collection name using letters, digits, underscores, or dashes")
	}
	ip := net.ParseIP(cfg.Host)
	loopback := ip != nil && ip.IsLoopback()
	if loopbackOnly && (!loopback || (cfg.Port != "" && cfg.Port != "6333")) {
		return url.URL{}, errors.New("this workspace can index documents only on a local Qdrant service at port 6333")
	}
	if !cfg.UseTLS() && !loopback {
		return url.URL{}, errors.New("enable verified HTTPS for a remote Qdrant connection")
	}
	endpoint, err := metadataEndpoint(inspection{Engine: "qdrant", Config: cfg})
	endpoint.Path = "/collections/" + cfg.Database
	return endpoint, err
}

func qdrantDocumentRequest(ctx context.Context, endpoint url.URL, key, method, suffix string, payload, result any) (int, error) {
	endpoint.Path += suffix
	if strings.HasSuffix(suffix, "/delete") || method == http.MethodPut && suffix == "/points" {
		endpoint.RawQuery = "wait=true"
	}
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return 0, err
	}
	if key != "" {
		req.Header.Set("api-key", key)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := metadataHTTPClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, errors.New("Qdrant rejected the document operation")
	}
	var envelope struct {
		Status string          `json:"status"`
		Result json.RawMessage `json:"result"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&envelope) != nil || envelope.Status != "ok" {
		return resp.StatusCode, errors.New("Qdrant returned an invalid response")
	}
	if result != nil {
		err = json.Unmarshal(envelope.Result, result)
	}
	return resp.StatusCode, err
}

func ensureQdrantCollection(ctx context.Context, endpoint url.URL, key string, size int) error {
	var collection struct {
		Config struct {
			Params struct {
				Vectors struct {
					Size     int
					Distance string
				}
			}
		}
	}
	status, err := qdrantDocumentRequest(ctx, endpoint, key, http.MethodGet, "", nil, &collection)
	if status == http.StatusNotFound {
		payload := record{"vectors": record{"size": size, "distance": "Cosine"}}
		if _, createErr := qdrantDocumentRequest(ctx, endpoint, key, http.MethodPut, "", payload, nil); createErr != nil {
			return errors.New("could not create the Qdrant collection; check permissions")
		}
		return nil
	}
	if err != nil {
		return errors.New("could not read the Qdrant collection; check connection settings and permissions")
	}
	if collection.Config.Params.Vectors.Size != size || !strings.EqualFold(collection.Config.Params.Vectors.Distance, "cosine") {
		return errors.New("choose a Qdrant collection with an unnamed cosine vector matching the embedding model dimension")
	}
	return nil
}

func qdrantDocumentFilter(ctx context.Context, id, model string) record {
	return record{"must": []record{
		{"key": "workspace", "match": record{"value": currentWorkspace(ctx).id}},
		{"key": "document_id", "match": record{"value": id}},
		{"key": "model", "match": record{"value": model}},
	}}
}

func indexQdrantDocument(ctx context.Context, cfg connection, model string, chunks []documentChunk, loopbackOnly bool) (id string, err error) {
	endpoint, err := qdrantDocumentEndpoint(cfg, loopbackOnly)
	if err != nil {
		return "", err
	}
	documentID := uuid.NewString()
	attemptedWrite := false
	defer func() {
		if err == nil || !attemptedWrite {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = qdrantDocumentRequest(cleanup, endpoint, cfg.Password, http.MethodPost, "/points/delete",
			record{"filter": qdrantDocumentFilter(ctx, documentID, model)}, nil)
	}()
	dimension := 0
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
		if dimension == 0 {
			dimension = len(vectors[0])
			if err := ensureQdrantCollection(ctx, endpoint, cfg.Password, dimension); err != nil {
				return "", err
			}
		}
		points := make([]qdrantPoint, len(batch))
		for i, chunk := range batch {
			if len(vectors[i]) != dimension {
				return "", errors.New("the embedding model returned inconsistent vector dimensions")
			}
			points[i] = qdrantPoint{ID: uuid.NewString(), Vector: vectors[i], Payload: record{
				"workspace": currentWorkspace(ctx).id, "document_id": documentID, "model": model,
				"page": chunk.Page, "text": chunk.Text,
			}}
		}
		attemptedWrite = true
		if _, err := qdrantDocumentRequest(ctx, endpoint, cfg.Password, http.MethodPut, "/points", record{"points": points}, nil); err != nil {
			return "", errors.New("could not index PDF chunks in Qdrant; check write permissions and connectivity")
		}
	}
	return documentID, nil
}

func searchQdrantDocument(ctx context.Context, input documentQuestion, question string) ([]documentChunk, error) {
	endpoint, err := qdrantDocumentEndpoint(input.Config, false)
	if err != nil {
		return nil, err
	}
	vectors, err := embedDocumentText(ctx, input.Model, []string{question})
	if err != nil {
		return nil, err
	}
	var result struct {
		Points []struct{ Payload documentChunk }
	}
	payload := record{
		"query": vectors[0], "filter": qdrantDocumentFilter(ctx, input.ID, input.Model),
		"limit": 4, "with_payload": []string{"page", "text"}, "with_vector": false,
	}
	if _, err := qdrantDocumentRequest(ctx, endpoint, input.Config.Password, http.MethodPost, "/points/query", payload, &result); err != nil {
		return nil, errors.New("could not search Qdrant; check the collection, embedding dimensions, and permissions")
	}
	chunks := make([]documentChunk, 0, 4)
	for _, point := range result.Points[:min(4, len(result.Points))] {
		if point.Payload.Page > 0 && strings.TrimSpace(point.Payload.Text) != "" {
			runes := []rune(point.Payload.Text)
			point.Payload.Text = string(runes[:min(1000, len(runes))])
			chunks = append(chunks, point.Payload)
		}
	}
	if len(chunks) == 0 {
		return nil, errors.New("no excerpts found for this document and embedding model")
	}
	return chunks, nil
}
