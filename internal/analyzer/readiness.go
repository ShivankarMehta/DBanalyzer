package analyzer

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type readinessStep struct {
	Label  string `json:"label"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func connectionReadiness(ctx context.Context, input inspection) record {
	steps := []readinessStep{}
	add := func(label, status, detail string) {
		steps = append(steps, readinessStep{label, status, detail})
	}
	ready := false
	if input.Engine == "mysql" || input.Engine == "postgresql" {
		db, err := openRelational(input)
		if err != nil {
			add("Connection settings", "failed", "Check the host, port, database name, and user.")
			return record{"ready": ready, "steps": steps}
		}
		defer db.Close()
		port := input.Config.Port
		if port == "" {
			port = "3306"
			if input.Engine == "postgresql" {
				port = "5432"
			}
		}
		dialer := net.Dialer{Timeout: 4 * time.Second}
		socket, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(input.Config.Host, port))
		if err != nil {
			add("Reach server", "failed", "Check the host, port, database listener, and network access.")
			add("Authenticate", "not checked", "The server could not be reached.")
			add("Read metadata", "not checked", "A database session is required.")
			return record{"ready": ready, "steps": steps}
		}
		socket.Close()
		add("Reach server", "passed", "The TCP listener responded.")
		login, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = db.PingContext(login)
		cancel()
		if err != nil {
			add("Authenticate", "failed", "Could not establish a database session. Check credentials, database name, TLS trust, and login permissions.")
			add("Read metadata", "not checked", "A database session is required.")
			return record{"ready": ready, "steps": steps}
		}
		add("Authenticate", "passed", "The driver established a database session.")
	} else if address, ok := readinessDialAddress(input); ok {
		dialer := net.Dialer{Timeout: 4 * time.Second}
		socket, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			add("Reach server", "failed", "Check the host, port, listener, and network access.")
			add("Read metadata", "not checked", "The server could not be reached.")
			return record{"ready": ready, "steps": steps}
		}
		socket.Close()
		add("Reach server", "passed", "The TCP listener responded.")
	}
	label := "Read metadata"
	if len(steps) == 0 {
		label = "Open source and read metadata"
	}
	catalog, err := inspect(ctx, input)
	if err != nil {
		add(label, "failed", "Check the selected source, connection settings, and metadata read permissions.")
	} else {
		ready = true
		detail := "The connector can read the catalog."
		if len(catalog.Objects) == 0 {
			detail = "The catalog was readable. No objects were visible in the selected database or schema."
		}
		add(label, "passed", detail)
	}
	return record{"ready": ready, "steps": steps}
}

func readinessDialAddress(input inspection) (string, bool) {
	switch input.Engine {
	case "sqlite", "duckdb", "db2", "dynamodb", "bigquery", "firestore", "pinecone",
		"demo", "demo-mysql", "demo-postgresql", "demo-mongodb":
		return "", false
	}
	if strings.HasPrefix(input.Engine, "scale-") {
		return "", false
	}
	host := strings.TrimSpace(input.Config.Host)
	port := strings.TrimSpace(input.Config.Port)
	if host != "" && port != "" && !strings.ContainsAny(host, "/?#@ \t\r\n") {
		number, err := strconv.ParseUint(port, 10, 16)
		if err == nil && number > 0 {
			return net.JoinHostPort(host, port), true
		}
	}
	if input.Engine != "mongodb" || input.Config.URI == "" {
		return "", false
	}
	parsed, err := url.Parse(input.Config.URI)
	if err != nil || parsed.Hostname() == "" || strings.Contains(parsed.Host, ",") || strings.HasPrefix(parsed.Scheme, "mongodb+srv") {
		return "", false
	}
	mongoPort := parsed.Port()
	if mongoPort == "" {
		mongoPort = "27017"
	}
	return net.JoinHostPort(parsed.Hostname(), mongoPort), true
}
