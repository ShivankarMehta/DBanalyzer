package analyzer

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
)

func TestKeyspaceScanAndHealth(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveKeyspaceFixture(conn)
		}
	}()
	host, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	tls := false
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	for _, engine := range []string{"redis", "valkey"} {
		source := inspection{Engine: engine, Config: connection{Host: host, Port: port, TLS: &tls}}
		catalog, err := inspect(t.Context(), source)
		if err != nil || len(catalog.Objects) != 1 || catalog.Objects[0].Kind != "keyspace" {
			t.Fatalf("%s inspect: %+v %v", engine, catalog, err)
		}
		catalog.SourceID = sourceIdentity(source)
		catalog, err = state.saveCatalog(t.Context(), catalog)
		if err != nil {
			t.Fatal(err)
		}
		page, err := state.scanKeyspace(t.Context(), keyScanRequest{inspection: source, Snapshot: catalog.SnapshotID, Pattern: "cache:*", Cursor: "0"})
		if err != nil || page.Cursor != "0" || len(page.Rows) != 1 || page.Rows[0][0] != "cache:one" ||
			page.Rows[0][1] != "string" || page.Rows[0][2] != int64(17) {
			t.Fatalf("%s scan: %+v %v", engine, page, err)
		}
		sample, err := checkHealth(t.Context(), source)
		if err != nil || sample.Status != "reachable" || sample.Stats["keys"] != 1 || sample.Stats["used_memory"] != 1024 {
			t.Fatalf("%s health: %+v %v", engine, sample, err)
		}
		request := keyspaceReportRequest{inspection: source, Snapshot: catalog.SnapshotID, Pattern: "mixed:*", Type: "string", Limit: 1, Preview: true}
		preview, err := state.runKeyspaceReport(t.Context(), request)
		if err != nil || preview.Native.Status != "ready" || len(preview.Rows) != 0 {
			t.Fatalf("%s preview: %+v %v", engine, preview, err)
		}
		request.Preview = false
		report, err := state.runKeyspaceReport(t.Context(), request)
		if err != nil || report.Native.Status != "complete" || len(report.Rows) != 1 || report.Rows[0][0] != "string:one" || report.Rows[0][3] != "" {
			t.Fatalf("%s filtered sample: %+v %v", engine, report, err)
		}
		request.IncludeValues = true
		report, err = state.runKeyspaceReport(t.Context(), request)
		if err != nil || len(report.Rows) != 1 || report.Rows[0][3] != "hello" {
			t.Fatalf("%s value sample: %+v %v", engine, report, err)
		}
	}
}

func serveKeyspaceFixture(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil || !strings.HasPrefix(line, "*") {
			return
		}
		count, err := strconv.Atoi(strings.TrimSpace(line[1:]))
		if err != nil || count < 1 || count > 16 {
			return
		}
		args := make([]string, count)
		for i := range args {
			line, err := reader.ReadString('\n')
			if err != nil || !strings.HasPrefix(line, "$") {
				return
			}
			size, err := strconv.Atoi(strings.TrimSpace(line[1:]))
			if err != nil || size < 0 || size > 2048 {
				return
			}
			raw := make([]byte, size+2)
			if _, err := io.ReadFull(reader, raw); err != nil {
				return
			}
			args[i] = string(raw[:size])
		}
		var reply string
		switch strings.ToLower(args[0]) {
		case "hello":
			reply = "-ERR unknown command HELLO\r\n"
		case "ping":
			reply = "+PONG\r\n"
		case "scan":
			reply = "*2\r\n$1\r\n0\r\n*1\r\n$9\r\ncache:one\r\n"
			if strings.Contains(strings.Join(args, " "), "mixed:*") {
				reply = "*2\r\n$1\r\n0\r\n*3\r\n$8\r\nhash:one\r\n$10\r\nstring:one\r\n$10\r\nstring:one\r\n"
			}
		case "type":
			reply = "+string\r\n"
			if args[1] == "hash:one" {
				reply = "+hash\r\n"
			}
		case "getrange":
			if len(args) == 4 && args[2] == "0" && args[3] == "79" {
				reply = "$5\r\nhello\r\n"
			} else {
				reply = "-ERR unexpected range\r\n"
			}
		case "ttl":
			reply = ":17\r\n"
		case "dbsize":
			reply = ":1\r\n"
		case "info":
			value := "used_memory:1024\r\nconnected_clients:1\r\n"
			reply = fmt.Sprintf("$%d\r\n%s\r\n", len(value), value)
		default:
			reply = "-ERR unsupported fixture command\r\n"
		}
		if _, err := io.WriteString(conn, reply); err != nil {
			return
		}
	}
}
