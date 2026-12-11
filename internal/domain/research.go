package domain

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// QueryShape is the DIN-SQL query class for one question.
type QueryShape struct {
	Class  string
	Reason string
}

var (
	joinShapeCue   = regexp.MustCompile(`(?i)\b(join|joined|their|across|and then|compared? to|along with)\b`)
	nestedShapeCue = regexp.MustCompile(`(?i)(more than the|greater than the|less than the|higher than the|lower than the|not in|except those|without any|none of)`)
	aggShapeCue    = regexp.MustCompile(`(?i)\b(count|sum|average|avg|total|group|each)\b`)
)

// ClassifyQueryShape labels a question as easy, non-nested, nested, or join.
func ClassifyQueryShape(question string, tables, foreignKeys int) QueryShape {
	q := strings.TrimSpace(question)
	switch {
	case tables > 1 && (foreignKeys > 0 || joinShapeCue.MatchString(q)):
		return QueryShape{Class: "join", Reason: "The question uses more than one table and a relationship between them."}
	case nestedShapeCue.MatchString(q):
		return QueryShape{Class: "nested", Reason: "The question compares a value with another result or excludes a set."}
	case aggShapeCue.MatchString(q) || tables > 1:
		return QueryShape{Class: "non-nested", Reason: "The question aggregates, or it names several tables without a nested predicate."}
	default:
		return QueryShape{Class: "easy", Reason: "The question maps to one table, its columns, and filters."}
	}
}

// PredictedSkeleton is the SQL keyword pattern for a query shape.
func PredictedSkeleton(shape string) string {
	switch shape {
	case "join":
		return "SELECT <expr> FROM <table> JOIN <table> ON <condition> WHERE <filter>"
	case "nested":
		return "SELECT <expr> FROM <table> WHERE <expr> IN ( SELECT <expr> FROM <table> WHERE <filter> )"
	case "non-nested":
		return "SELECT <agg> FROM <table> WHERE <filter> GROUP BY <column>"
	default:
		return "SELECT <expr> FROM <table> WHERE <filter>"
	}
}

var sqlKeywords = map[string]bool{
	"select": true, "from": true, "where": true, "join": true, "inner": true, "left": true,
	"right": true, "full": true, "outer": true, "on": true, "group": true, "by": true,
	"order": true, "having": true, "limit": true, "union": true, "intersect": true,
	"except": true, "distinct": true, "count": true, "sum": true, "avg": true, "min": true,
	"max": true, "and": true, "or": true, "not": true, "in": true, "exists": true,
	"between": true, "like": true, "as": true, "case": true, "when": true, "then": true,
	"else": true, "end": true,
}

// SQLSkeleton keeps the SQL keywords in order and drops identifiers and literals.
func SQLSkeleton(sql string) string {
	parts := strings.FieldsFunc(strings.ToLower(sql), func(r rune) bool {
		return !unicode.IsLetter(r)
	})
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if sqlKeywords[part] {
			kept = append(kept, strings.ToUpper(part))
		}
	}
	return strings.Join(kept, " ")
}

// MaskIdentifiers replaces known table and column names with <id>.
func MaskIdentifiers(sql string, names []string) string {
	if strings.TrimSpace(sql) == "" {
		return ""
	}
	ordered := append([]string{}, names...)
	sort.Slice(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	out := sql
	for _, name := range ordered {
		name = strings.TrimSpace(name)
		if len(name) < 2 {
			continue
		}
		pattern := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(name) + `\b`)
		out = pattern.ReplaceAllString(out, "<id>")
	}
	return out
}

// SkeletonSimilarity is the token overlap of two SQL skeletons.
func SkeletonSimilarity(a, b string) float64 {
	left := tokenSet(a)
	right := tokenSet(b)
	if len(left) == 0 || len(right) == 0 {
		return 0
	}
	inter := 0
	for token := range left {
		if right[token] {
			inter++
		}
	}
	union := len(left) + len(right) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

// BlendExampleScore ranks a few-shot example by the question and the SQL skeleton.
func BlendExampleScore(questionOverlap, skeletonSimilarity float64) float64 {
	if skeletonSimilarity <= 0 {
		return questionOverlap
	}
	return 0.55*questionOverlap + 0.45*skeletonSimilarity
}

func tokenSet(text string) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Fields(strings.ToLower(text)) {
		if part != "" {
			out[part] = true
		}
	}
	return out
}

var keywordStops = map[string]bool{
	"the": true, "a": true, "an": true, "is": true, "are": true, "of": true, "to": true,
	"by": true, "and": true, "for": true, "from": true, "show": true, "list": true,
	"with": true, "what": true, "how": true, "please": true, "this": true, "that": true,
	"which": true, "who": true, "their": true, "into": true, "over": true, "than": true,
}

// ExtractKeywords returns the content words of a question.
func ExtractKeywords(question string) []string {
	parts := strings.FieldsFunc(strings.ToLower(question), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	seen := map[string]bool{}
	out := []string{}
	for _, part := range parts {
		if keywordStops[part] || len(part) < 2 || seen[part] {
			continue
		}
		seen[part] = true
		out = append(out, part)
		if len(out) >= 16 {
			break
		}
	}
	return out
}

// ScoredName is one schema object and its link score.
type ScoredName struct {
	Name  string
	Score float64
}

// SelectSchema keeps the highest-scoring names until most of the score is covered.
func SelectSchema(items []ScoredName, keep int) (selected, dropped []string) {
	if keep <= 0 {
		keep = 6
	}
	ordered := append([]ScoredName{}, items...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Score == ordered[j].Score {
			return ordered[i].Name < ordered[j].Name
		}
		return ordered[i].Score > ordered[j].Score
	})
	total := 0.0
	for _, item := range ordered {
		if item.Score > 0 {
			total += item.Score
		}
	}
	covered := 0.0
	for _, item := range ordered {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			continue
		}
		if len(selected) == 0 || (len(selected) < keep && (len(selected) < 2 || covered < total*0.8)) {
			selected = append(selected, name)
			if item.Score > 0 {
				covered += item.Score
			}
			continue
		}
		dropped = append(dropped, name)
	}
	return selected, dropped
}

// WorkloadProfile is the four-axis fingerprint used to match a past workload.
type WorkloadProfile struct {
	Read  float64
	Write float64
	Join  float64
	Scan  float64
}

// WorkloadDistance is 0 for the same profile and at most 1 for opposite profiles.
func WorkloadDistance(a, b WorkloadProfile) float64 {
	d := (a.Read-b.Read)*(a.Read-b.Read) +
		(a.Write-b.Write)*(a.Write-b.Write) +
		(a.Join-b.Join)*(a.Join-b.Join) +
		(a.Scan-b.Scan)*(a.Scan-b.Scan)
	return math.Sqrt(d) / 2
}

// ImportantKnobs names the settings that matter for this fingerprint and dialect.
func ImportantKnobs(dialect string, profile WorkloadProfile) []string {
	dialect = strings.ToLower(strings.TrimSpace(dialect))
	switch dialect {
	case "postgresql", "postgres":
		names := []string{}
		if profile.Read >= 0.6 {
			names = append(names, "shared_buffers", "effective_cache_size")
		}
		if profile.Join >= 0.3 {
			names = append(names, "work_mem", "random_page_cost")
		}
		if profile.Write >= 0.35 {
			names = append(names, "checkpoint_completion_target")
		}
		if len(names) == 0 {
			names = append(names, "max_parallel_workers_per_gather")
		}
		return names
	case "mysql":
		names := []string{"innodb_buffer_pool_size"}
		if profile.Join >= 0.25 {
			names = append(names, "join_buffer_size")
		}
		if profile.Write >= 0.35 {
			names = append(names, "innodb_flush_log_at_trx_commit")
		}
		return names
	case "sqlite":
		return []string{"cache_size", "temp_store"}
	case "sqlserver":
		return []string{"max server memory (MB)", "cost threshold for parallelism"}
	default:
		if profile.Scan >= 0.5 {
			return []string{"planner_seqscan_bias"}
		}
		return []string{"statement_timeout"}
	}
}

// OptimizerHint is one session or query hint. It is advice, not an applied change.
type OptimizerHint struct {
	Name   string
	SQL    string
	Reason string
}

// OptimizerHints returns a boolean hint set for dialects that can steer the existing optimizer.
func OptimizerHints(dialect string, joinHeavy, scanHeavy float64) []OptimizerHint {
	dialect = strings.ToLower(strings.TrimSpace(dialect))
	switch dialect {
	case "postgresql", "postgres":
		if joinHeavy >= 0.3 {
			return []OptimizerHint{{
				Name:   "hash-join",
				SQL:    "SET enable_nestloop = off;\nSET enable_hashjoin = on;",
				Reason: "Join-heavy fingerprint. These session settings steer PostgreSQL toward hash joins. They are not applied until you run them.",
			}}
		}
		if scanHeavy >= 0.45 {
			return []OptimizerHint{{
				Name:   "index-scan",
				SQL:    "SET enable_seqscan = off;",
				Reason: "Scan-heavy fingerprint. This session setting steers PostgreSQL away from sequential scans. It is not applied until you run it.",
			}}
		}
	case "mysql":
		if joinHeavy >= 0.25 || scanHeavy >= 0.45 {
			return []OptimizerHint{{
				Name:   "hash-join",
				SQL:    "SET SESSION optimizer_switch='block_nested_loop=off,hash_join=on';",
				Reason: "This session switch steers MySQL toward hash joins. It is not applied until you run it.",
			}}
		}
	case "sqlserver":
		if joinHeavy >= 0.3 {
			return []OptimizerHint{{
				Name:   "hash-join",
				SQL:    "OPTION (HASH JOIN)",
				Reason: "Append this query hint to steer SQL Server toward a hash join. It is not applied until you run the query with the hint.",
			}}
		}
	case "oracle":
		if joinHeavy >= 0.3 {
			return []OptimizerHint{{
				Name:   "use-hash",
				SQL:    "SELECT /*+ USE_HASH */ ...",
				Reason: "The USE_HASH hint steers Oracle toward a hash join. It is not applied until you place it on the query.",
			}}
		}
	case "clickhouse":
		if joinHeavy >= 0.3 {
			return []OptimizerHint{{
				Name:   "hash-join",
				SQL:    "SET join_algorithm = 'hash';",
				Reason: "This setting steers ClickHouse toward hash joins. It is not applied until you run it.",
			}}
		}
	}
	return nil
}
