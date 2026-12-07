# First run (about five minutes)

1. Install [Go](https://go.dev/dl/) **1.27.4+** (or set `GOTOOLCHAIN=auto` so the module can download the toolchain named in `go.mod`).
2. From the project root: `go run .`
3. Open [http://127.0.0.1:8765](http://127.0.0.1:8765).
4. On **Home**, use **Try the store demo** (or wait for the built-in SQLite demo to load).
5. Open **Ask AI** or the home demo and ask: *Which customers placed the most orders?*
6. Expand **Data evidence** / **Answer trust** on the reply to see the rows and query that backed the answer.

Optional: install [Ollama](https://ollama.com/download) and accept the first-visit local AI prompt for natural-language answers.

Deeper setup (hosted auth, connectors, vectors): see [README.md](../README.md).
