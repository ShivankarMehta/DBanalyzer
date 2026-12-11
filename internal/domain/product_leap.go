package domain

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// ReadLimit clamps a capped read to the range the product will store.
func ReadLimit(n int) int {
	if n < 1 {
		return 10
	}
	if n > 20 {
		return 20
	}
	return n
}

// BoundedCommand is the capped read for one inspected object, in that engine's language.
func BoundedCommand(engine, object string, limit int) (language, command string) {
	limit = ReadLimit(limit)
	name := strings.TrimSpace(object)
	if name == "" {
		name = "object"
	}
	quoted := strconv.Quote(name)
	sqlName := quoteReadIdent(engine, name)
	switch engine {
	case "mongodb", "demo-mongodb":
		return "mongosh", fmt.Sprintf("db.getCollection(%s).find({}).limit(%d)", quoted, limit)
	case "couchdb", "couchbase":
		return "HTTP", fmt.Sprintf("GET /%s/_all_docs?limit=%d", name, limit)
	case "dynamodb":
		return "AWS CLI", fmt.Sprintf("aws dynamodb scan --table-name %s --limit %d", quoted, limit)
	case "firestore":
		return "Firestore", "projects/{project}/databases/{database}/documents/" + name
	case "cassandra", "scylladb":
		return "CQL", fmt.Sprintf("SELECT * FROM %s LIMIT %d;", sqlName, limit)
	case "hbase":
		return "HBase shell", fmt.Sprintf("scan %s, {LIMIT => %d}", quoted, limit)
	case "neo4j":
		label := "`" + strings.ReplaceAll(name, "`", "``") + "`"
		return "Cypher", fmt.Sprintf("MATCH (n:%s) RETURN n LIMIT %d", label, limit)
	case "arangodb":
		return "AQL", fmt.Sprintf("FOR doc IN %s LIMIT %d RETURN doc", sqlName, limit)
	case "prometheus":
		return "PromQL", name
	case "influxdb":
		return "Flux", fmt.Sprintf("from(bucket: %s)\n  |> range(start: -1h)\n  |> limit(n: %d)", quoted, limit)
	case "qdrant":
		return "Qdrant", fmt.Sprintf("POST /collections/%s/points/scroll\n{\"limit\": %d, \"with_payload\": true}", name, limit)
	case "weaviate":
		return "Weaviate GraphQL", fmt.Sprintf("{ Get { %s(limit: %d) { _additional { id } } } }", name, limit)
	case "chroma":
		return "Chroma", fmt.Sprintf("POST /api/v2/tenants/{tenant}/databases/{database}/collections/%s/get\n{\"limit\": %d}", name, limit)
	case "milvus":
		return "Milvus", fmt.Sprintf("{\"collectionName\": %s, \"limit\": %d}", quoted, limit)
	case "pinecone":
		return "Pinecone", fmt.Sprintf("POST /query\n{\"topK\": %d, \"includeMetadata\": true}", limit)
	case "turbopuffer":
		return "Turbopuffer", fmt.Sprintf("POST /v1/namespaces/%s/query\n{\"top_k\": %d}", name, limit)
	case "elasticsearch", "opensearch":
		return "Query DSL", fmt.Sprintf("POST /%s/_search\n{\"size\": %d, \"query\": {\"match_all\": {}}}", name, limit)
	case "redis", "valkey":
		return "Redis", fmt.Sprintf("SCAN 0 MATCH * COUNT %d", limit)
	default:
		return "SQL", fmt.Sprintf("SELECT *\nFROM %s\nLIMIT %d", sqlName, limit)
	}
}

func quoteReadIdent(engine, name string) string {
	mark := `"`
	if engine == "mysql" || engine == "mariadb" || engine == "tidb" {
		mark = "`"
	}
	return mark + strings.ReplaceAll(name, mark, mark+mark) + mark
}

// SchemaEdit is one difference between two inspected catalogs.
type SchemaEdit struct {
	Object string
	Kind   string
	Detail string
}

// SavedWork is a report or question that names schema objects.
type SavedWork struct {
	Kind  string
	Label string
	Body  string
}

// WorkImpact is a saved report or question touched by a breaking schema edit.
type WorkImpact struct {
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Object string `json:"object"`
	Change string `json:"change"`
	Reason string `json:"reason"`
}

// ImpactedWork reports saved work that names a removed object or a removed or retyped column.
func ImpactedWork(edits []SchemaEdit, work []SavedWork) []WorkImpact {
	var impacts []WorkImpact
	seen := map[string]bool{}
	for _, edit := range edits {
		if !breakingEdit(edit.Kind) {
			continue
		}
		column := editColumn(edit)
		for _, item := range work {
			haystack := strings.ToLower(item.Label + " " + item.Body)
			matched := containsIdent(haystack, strings.ToLower(edit.Object))
			reason := "Names " + edit.Object
			if !matched && column != "" && containsIdent(haystack, strings.ToLower(column)) {
				matched = true
				reason = "Names column " + column
			}
			if !matched {
				continue
			}
			key := item.Kind + "\x00" + item.Label + "\x00" + edit.Object + "\x00" + edit.Kind
			if seen[key] {
				continue
			}
			seen[key] = true
			impacts = append(impacts, WorkImpact{
				Kind: item.Kind, Label: item.Label, Object: edit.Object, Change: edit.Kind, Reason: reason,
			})
		}
	}
	return impacts
}

func breakingEdit(kind string) bool {
	switch kind {
	case "Removed", "Removed column", "Changed column type", "Changed kind":
		return true
	default:
		return false
	}
}

func editColumn(edit SchemaEdit) string {
	if edit.Kind != "Removed column" && edit.Kind != "Changed column type" {
		return ""
	}
	column, _, _ := strings.Cut(edit.Detail, ":")
	return strings.TrimSpace(column)
}

func containsIdent(haystack, token string) bool {
	if token == "" {
		return false
	}
	for start := 0; start < len(haystack); {
		index := strings.Index(haystack[start:], token)
		if index < 0 {
			return false
		}
		index += start
		before := index == 0 || !identRune(rune(haystack[index-1]))
		end := index + len(token)
		after := end >= len(haystack) || !identRune(rune(haystack[end]))
		if before && after {
			return true
		}
		start = index + 1
	}
	return false
}

func identRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// SourceCandidate is one inspected database that might answer a question.
type SourceCandidate struct {
	Snapshot string
	Engine   string
	Database string
	Object   string
	Body     string
	Score    int
}

// RankSources keeps the candidates whose catalog text shares a question keyword.
func RankSources(keywords []string, items []SourceCandidate) []SourceCandidate {
	words := map[string]bool{}
	for _, word := range keywords {
		word = strings.ToLower(strings.TrimSpace(word))
		if len(word) >= 3 {
			words[word] = true
		}
	}
	ranked := []SourceCandidate{}
	for _, item := range items {
		body := strings.ToLower(item.Body + " " + item.Object + " " + item.Database)
		score := 0
		for word := range words {
			if containsIdent(body, word) {
				score++
			}
		}
		if score == 0 {
			continue
		}
		item.Score = score
		ranked = append(ranked, item)
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		return ranked[i].Score > ranked[j].Score
	})
	if len(ranked) > 3 {
		ranked = ranked[:3]
	}
	return ranked
}
