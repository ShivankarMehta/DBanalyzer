package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var metadataPorts = map[string]string{
	"couchdb": "5984", "couchbase": "18091", "elasticsearch": "9200", "opensearch": "9200",
	"qdrant": "6333", "weaviate": "8080", "prometheus": "9090",
	"chroma": "8000", "turbopuffer": "443",
}

func httpMetadataConnector(id, label, category string) connector {
	secret := "Password or bearer token"
	switch id {
	case "elasticsearch":
		secret = "Password or encoded Elasticsearch API key"
	case "qdrant":
		secret = "Qdrant API key"
	case "chroma":
		secret = "Chroma API token"
	case "turbopuffer":
		secret = "Turbopuffer API key"
	}
	fields := []connectionField{
		{Name: "host", Label: "Host", Required: true},
		{Name: "port", Label: "HTTP API port", Type: "number", Default: metadataPorts[id], Required: true},
		{Name: "tls", Label: "Use verified HTTPS", Type: "checkbox", Default: "on"},
	}
	switch id {
	case "chroma":
		fields = append(fields,
			connectionField{Name: "namespace", Label: "Tenant", Default: "default_tenant", Required: true},
			connectionField{Name: "database", Label: "Database", Default: "default_database", Required: true})
	case "turbopuffer":
		fields = append(fields, connectionField{Name: "database", Label: "Project label for this workspace", Required: true})
	case "qdrant":
	default:
		fields = append(fields, connectionField{Name: "user", Label: "Basic authentication user (optional)"})
	}
	required := id == "turbopuffer"
	if !required {
		secret += " (optional)"
	}
	fields = append(fields, connectionField{Name: "password", Label: secret, Type: "password", Required: required})
	return connector{ID: id, Label: label, Mode: "metadata", Category: category, Fields: fields, inspect: inspectHTTPMetadata}
}

var metadataHTTPClient = http.Client{
	Timeout:       6 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func metadataEndpoint(input inspection) (url.URL, error) {
	config := input.Config
	port := config.Port
	if port == "" {
		port = metadataPorts[input.Engine]
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 || config.Host == "" || strings.ContainsAny(config.Host, "/?#@ \t\r\n") {
		return url.URL{}, errors.New("enter a valid API host and port")
	}
	address := net.JoinHostPort(config.Host, port)
	endpoint := url.URL{Scheme: "https", Host: address}
	if !config.UseTLS() {
		endpoint.Scheme = "http"
	}
	return endpoint, nil
}

func inspectHTTPMetadata(ctx context.Context, input inspection) (string, []object, error) {
	config := input.Config
	endpoint, err := metadataEndpoint(input)
	if err != nil {
		return "", nil, err
	}
	switch input.Engine {
	case "couchdb":
		endpoint.Path, endpoint.RawQuery = "/_all_dbs", "limit=501"
	case "couchbase":
		endpoint.Path = "/pools/default/buckets"
	case "elasticsearch", "opensearch":
		endpoint.Path, endpoint.RawQuery = "/_cat/indices", "format=json&h=index,health,status"
	case "qdrant":
		endpoint.Path = "/collections"
	case "weaviate":
		endpoint.Path = "/v1/schema"
	case "chroma":
		for _, part := range []string{config.Namespace, config.Database} {
			if strings.TrimSpace(part) == "" || part == "." || part == ".." || strings.ContainsAny(part, "/\\") {
				return "", nil, errors.New("enter a valid Chroma tenant and database")
			}
		}
		endpoint.Path = "/api/v2/tenants/" + config.Namespace + "/databases/" + config.Database + "/collections"
		endpoint.RawQuery = "limit=500"
	case "turbopuffer":
		if config.Password == "" || strings.TrimSpace(config.Database) == "" {
			return "", nil, errors.New("enter a Turbopuffer project label and API key")
		}
		endpoint.Path, endpoint.RawQuery = "/v1/namespaces", "page_size=500"
	case "prometheus":
		endpoint.Path, endpoint.RawQuery = "/api/v1/label/__name__/values", "limit=501"
	default:
		return "", nil, errors.New("unknown metadata connector")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return "", nil, err
	}
	request.Header.Set("Accept", "application/json")
	setMetadataAuth(request, input)
	response, err := metadataHTTPClient.Do(request)
	if err != nil {
		return "", nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", nil, errors.New("metadata endpoint rejected the request")
	}
	const maxResponse = 2 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return "", nil, errors.New("metadata response exceeded the preview limit")
	}
	objects, err := decodeHTTPMetadata(input.Engine, data)
	if input.Engine == "chroma" {
		return endpoint.Host + "/" + config.Namespace + "/" + config.Database, objects, err
	}
	if input.Engine == "turbopuffer" {
		return config.Database, objects, err
	}
	return endpoint.Host, objects, err
}

func setMetadataAuth(request *http.Request, input inspection) {
	config := input.Config
	if config.User != "" && input.Engine != "chroma" && input.Engine != "turbopuffer" {
		request.SetBasicAuth(config.User, config.Password)
	} else if config.Password != "" {
		switch input.Engine {
		case "elasticsearch":
			request.Header.Set("Authorization", "ApiKey "+config.Password)
		case "qdrant":
			request.Header.Set("api-key", config.Password)
		case "chroma":
			request.Header.Set("x-chroma-token", config.Password)
		default:
			request.Header.Set("Authorization", "Bearer "+config.Password)
		}
	}
}

func decodeHTTPMetadata(engine string, data []byte) ([]object, error) {
	var names []string
	kind := ""
	switch engine {
	case "couchdb":
		kind = "database"
		if err := json.Unmarshal(data, &names); err != nil {
			return nil, err
		}
	case "couchbase":
		kind = "bucket"
		var buckets []struct{ Name string }
		if err := json.Unmarshal(data, &buckets); err != nil {
			return nil, err
		}
		for _, bucket := range buckets {
			names = append(names, bucket.Name)
		}
	case "elasticsearch", "opensearch":
		var indexes []struct{ Index, Health, Status string }
		if err := json.Unmarshal(data, &indexes); err != nil {
			return nil, err
		}
		objects := make([]object, 0, min(len(indexes), 500))
		for _, index := range indexes {
			if index.Index == "" {
				continue
			}
			obj := newObject(index.Index, "search index")
			obj.Description = strings.TrimSpace(index.Health + " " + index.Status)
			objects = append(objects, obj)
			if len(objects) == 500 {
				break
			}
		}
		return objects, nil
	case "qdrant":
		kind = "vector collection"
		var payload struct {
			Result *struct{ Collections []struct{ Name string } }
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, err
		}
		if payload.Result == nil {
			return nil, errors.New("missing collection metadata")
		}
		for _, collection := range payload.Result.Collections {
			names = append(names, collection.Name)
		}
	case "weaviate":
		kind = "vector collection"
		var payload struct{ Classes []struct{ Class string } }
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, err
		}
		for _, collection := range payload.Classes {
			names = append(names, collection.Class)
		}
	case "chroma":
		kind = "vector collection"
		var collections []struct{ Name string }
		if err := json.Unmarshal(data, &collections); err != nil {
			return nil, err
		}
		for _, collection := range collections {
			names = append(names, collection.Name)
		}
	case "turbopuffer":
		kind = "vector namespace"
		var payload struct{ Namespaces []struct{ ID string } }
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, err
		}
		if payload.Namespaces == nil {
			return nil, errors.New("missing namespace metadata")
		}
		for _, namespace := range payload.Namespaces {
			names = append(names, namespace.ID)
		}
	case "prometheus":
		kind = "metric"
		var payload struct {
			Status string
			Data   []string
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, err
		}
		if payload.Status != "success" {
			return nil, errors.New("missing metric metadata")
		}
		names = payload.Data
	}
	objects := make([]object, 0, min(len(names), 500))
	for _, name := range names {
		if name == "" {
			continue
		}
		obj := newObject(name, kind)
		objects = append(objects, obj)
		if len(objects) == 500 {
			break
		}
	}
	return objects, nil
}
