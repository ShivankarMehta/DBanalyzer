package analyzer

import (
	"strings"

	"database-analyzer/internal/domain"
)

// engineCapabilityFor resolves a connector label, then asks the domain for the policy.
func engineCapabilityFor(engine string) engineCapability {
	id := strings.ToLower(strings.TrimSpace(engine))
	if id == "" {
		id = "unknown"
	}
	label := id
	for _, c := range connectors {
		if c.ID == id {
			label = c.Label
			break
		}
		if c.Driver != "" && (c.ID == id || c.Driver == id) && label == id {
			label = c.Label
		}
	}
	return domain.Capability(id, label)
}

func allConnectorEngineIDs() []string {
	out := make([]string, 0, len(connectors))
	for _, c := range connectors {
		out = append(out, c.ID)
	}
	return out
}

func enrichConnectorAI(c connector) connector {
	cap := engineCapabilityFor(c.ID)
	// Mode already encodes inspect maturity; AI fields travel via separate API payloads.
	_ = cap
	return c
}
