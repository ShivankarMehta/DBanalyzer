# First run (about five minutes)

1. Install [Go](https://go.dev/dl/) **1.27.4+** (or set `GOTOOLCHAIN=auto` so the module can download the toolchain named in `go.mod`).
2. From the project root: `go run ./cmd/database-analyzer`
3. Open [http://127.0.0.1:8765](http://127.0.0.1:8765).
4. On **Home**, use **Try the store demo** (or wait for the built-in SQLite demo to load). The fixture includes 10k+ orders, named accounts, regions/segments, channels, promotions, and seasonal holiday volume.
5. Open **Ask AI** or the home demo and ask: *Which enterprise customers drove the most revenue by region?* or *Which customers placed the most orders?*
6. Expand **Answer trust** / **Data evidence** on the reply. Prefab reports also cover channel revenue, category units, inventory velocity, MRR by plan, and event funnels. See [DEMO_DATA.md](DEMO_DATA.md).

Optional: install [Ollama](https://ollama.com/download) and accept the first-visit local AI prompt for natural-language answers.

Deeper setup (hosted auth, connectors, vectors): see [README.md](../README.md).
