package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"time"
)

type qualityGateThresholds struct {
	MaxFailing int64 `json:"max_failing"`
}

type qualityGateRequest struct {
	inspection
	Snapshot   string                 `json:"snapshot_id"`
	Checks     []qualityCheck         `json:"checks"`
	PackID     string                 `json:"pack_id,omitempty"`
	Thresholds qualityGateThresholds  `json:"thresholds"`
	Format     string                 `json:"format,omitempty"`
}

type qualityGateCase struct {
	Name    string `json:"name"`
	Table   string `json:"table"`
	Rule    string `json:"rule"`
	Failing int64  `json:"failing"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type qualityGateResult struct {
	Passed   bool              `json:"passed"`
	RanAt    string            `json:"ran_at"`
	Cases    []qualityGateCase `json:"cases"`
	Failures int               `json:"failures"`
	JUnit    string            `json:"junit,omitempty"`
}

type junitSuites struct {
	XMLName xml.Name    `xml:"testsuites"`
	Suites  []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    int         `xml:"tests,attr"`
	Failures int         `xml:"failures,attr"`
	Cases    []junitCase `xml:"testcase"`
}

type junitCase struct {
	Name      string         `xml:"name,attr"`
	Classname string         `xml:"classname,attr"`
	Failure   *junitFailure  `xml:"failure,omitempty"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Body    string `xml:",chardata"`
}

func (s *appState) runQualityGate(ctx context.Context, input qualityGateRequest) (qualityGateResult, error) {
	result := qualityGateResult{RanAt: time.Now().UTC().Format(time.RFC3339), Cases: []qualityGateCase{}}
	checks := input.Checks
	if input.PackID != "" {
		items, err := s.workspaceItems(ctx, input.Snapshot)
		if err != nil {
			return result, err
		}
		checks = nil
		for _, item := range items {
			if item.Kind == "quality" && (item.ID == input.PackID || input.PackID == "*") && item.Quality != nil {
				checks = append(checks, *item.Quality)
			}
		}
		if len(checks) == 0 {
			return result, errors.New("no saved quality checks matched the pack")
		}
	}
	if len(checks) == 0 || len(checks) > 40 {
		return result, errors.New("provide 1 to 40 quality checks or a saved pack")
	}
	if input.Thresholds.MaxFailing < 0 {
		input.Thresholds.MaxFailing = 0
	}
	for i, check := range checks {
		name := fmt.Sprintf("%s/%s", check.Rule, check.Table)
		if len(check.Fields) > 0 {
			name += "/" + strings.Join(check.Fields, "+")
		}
		entry := qualityGateCase{Name: name, Table: check.Table, Rule: check.Rule}
		out, err := s.runQuality(ctx, input.inspection, input.Snapshot, check)
		if err != nil {
			entry.Status = "error"
			entry.Message = err.Error()
			result.Failures++
		} else {
			entry.Failing = out.Failing
			if out.Failing > input.Thresholds.MaxFailing {
				entry.Status = "failed"
				entry.Message = fmt.Sprintf("%d failing rows exceeds threshold %d", out.Failing, input.Thresholds.MaxFailing)
				result.Failures++
			} else {
				entry.Status = "passed"
			}
		}
		result.Cases = append(result.Cases, entry)
		if i == 39 {
			break
		}
	}
	result.Passed = result.Failures == 0
	if input.Format == "junit" || input.Format == "both" || input.Format == "" {
		suite := junitSuite{Name: "database-analyzer-quality", Tests: len(result.Cases), Failures: result.Failures}
		for _, item := range result.Cases {
			c := junitCase{Name: item.Name, Classname: "quality." + item.Rule}
			if item.Status != "passed" {
				c.Failure = &junitFailure{Message: item.Status, Body: item.Message}
			}
			suite.Cases = append(suite.Cases, c)
		}
		data, err := xml.MarshalIndent(junitSuites{Suites: []junitSuite{suite}}, "", "  ")
		if err == nil {
			result.JUnit = xml.Header + string(data)
		}
	}
	return result, nil
}

func qualityGateJSON(result qualityGateResult) ([]byte, error) {
	return json.MarshalIndent(result, "", "  ")
}
