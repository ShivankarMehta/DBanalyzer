// Command database-analyzer is the process entry.
// It wires arguments and standard streams into the service and does not own
// feature behavior. See docs/adr/0001-go-project-layout.md.
package main

import "database-analyzer/internal/analyzer"

func main() {
	analyzer.Run()
}
