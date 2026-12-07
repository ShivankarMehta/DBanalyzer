document.addEventListener("DOMContentLoaded", () => {
  const store = { engine: "demo", config: {} };
  const subscriptions = { engine: "demo-postgresql", config: {} };
  const inventory = { engine: "demo-mysql", config: {} };
  const reportPlan = { table: "customer_order_counts", group: "customer_name", measure: "order_count", operation: "sum", chart: "bar", order: "value" };
  const paymentPlan = { table: "invoices", group: "billing_month", measure: "amount_cents", operation: "sum", chart: "step", order: "category", unit: "cents" };

  const table = (title, headers, rows) => demoPreviewTable(title, headers, rows);
  const sample = (title, result) => table(title, result.headers, result.rows.slice(0, 8));

  async function readiness(run, source = store) {
    const result = await run("/connection-readiness", source);
    if (!result.ready) throw new Error("The synthetic source was not ready.");
    return [table("Connection readiness", ["Step", "Status", "Detail"], result.steps.map(step => [step.label, step.status, step.detail]))];
  }

  async function catalogSummary(run, source = store) {
    const catalog = await run("/inspect", source);
    return [table(catalog.demo.label, ["Schema objects", "Columns", "Declared foreign keys"], [[
      catalog.objects.length, catalog.objects.reduce((count, object) => count + object.fields.length, 0),
      catalog.objects.reduce((count, object) => count + (object.references?.length ?? 0), 0),
    ]])];
  }

  async function records(run, tableName = "orders", source = store) {
    const catalog = await run("/inspect", source);
    const page = await run("/table-page", { ...source, snapshot_id: catalog.snapshot_id, table: tableName, offset: 0, size: 25 });
    return [node("p", `${page.rows.length} rows fetched. Showing ${Math.min(8, page.rows.length)}${page.more ? " with more available" : ""}.`), sample(tableName, page)];
  }

  async function chart(run, plan = reportPlan, source = store, drill = false) {
    const catalog = await run("/inspect", source);
    const input = { ...source, snapshot_id: catalog.snapshot_id, ...plan };
    const report = await run("/report", input);
    const visible = Math.min(8, report.chart_rows);
    const output = [node("p", `${report.rows.length} result rows${report.limited ? " in the bounded preview" : ""}.${report.cache_hit ? " The report was served from cache." : ""}`),
      demoChartFigure({ ...report, label: report.headers[1], chart_rows: visible, total_categories: report.rows.length }),
      sample("Report results", report)];
    if (drill && report.categories[0] != null) {
      const details = await run("/dashboard-drill", { ...input, category: report.categories[0] });
      output.push(sample(`Records behind ${report.rows[0][0]}`, details));
    }
    return output;
  }

  async function command(run, explain = false) {
    const catalog = await run("/inspect", store);
    const input = { ...store, snapshot_id: catalog.snapshot_id, ...reportPlan };
    const result = await run(explain ? "/report-explain" : "/report-command", input);
    const output = [node("pre", explain ? result.plan : result.sql)];
    if (result.notes?.length) output.push(node("p", result.notes.join(" ")));
    return output;
  }

  async function health(run) {
    const result = await run("/health", store);
    return [node("p", `Source status: ${result.status}. Source latency: ${Math.round(result.latency_ms)} ms.`),
      table("Largest demo objects", ["Object", "Kind", "Rows"], result.demo_objects.slice(0, 8).map(object => [object.name, object.kind, object.rows]))];
  }

  async function quality(run) {
    const catalog = await run("/inspect", store);
    const result = await run("/quality-check", { ...store, snapshot_id: catalog.snapshot_id,
      check: { table: "customer_contacts", rule: "duplicate", fields: ["email"] } });
    return [node("p", `${result.failing} records have duplicate emails.`), sample("Duplicate records", result)];
  }

  async function sql(run) {
    const account = await getJSON("/account-profile");
    if (account.mode === "demo") return command(run);
    const result = await run("/database-runner", { action: "query", sql: "SELECT COUNT(*) AS order_count FROM orders",
      targets: [{ ...store, label: "Store orders" }] });
    const outcome = result.outcomes[0];
    if (!outcome.rows?.length) throw new Error(outcome.status || "The synthetic query returned no rows.");
    return [table("Read-only SQL result", outcome.headers, outcome.rows)];
  }

  const checks = {
    home: ["Open the Store orders catalog", catalogSummary],
    "local-workspaces": ["Inspect the synthetic catalog in this workspace", catalogSummary],
    connection: ["Verify the built-in connection can read metadata", readiness],
    schema: ["Read a page of synthetic order records", records],
    runner: ["Check a read-only order count or inspect its SQL command in hosted demo mode", sql],
    transfer: ["Read the Inventory source catalog before a transfer. A full transfer requires two MySQL connections.", run => catalogSummary(run, inventory)],
    developer: ["Read the execution plan for a synthetic report query", run => command(run, true)],
    reports: ["Generate an orders-by-customer report and chart", chart],
    dashboards: ["Generate a dashboard chart and retrieve the records behind its first category", run => chart(run, reportPlan, store, true)],
    financial: ["Calculate monthly billed amounts from demo invoices", run => chart(run, paymentPlan, subscriptions)],
    glossary: ["Recompute the sample Orders by Customer metric", chart],
    sharing: ["Build a preview of shareable synthetic records", records],
    analysis: ["Measure the synthetic source and count its records", health],
    operations: ["Review the read-only report plan before a change", run => command(run, true)],
    scale: ["Measure a fresh synthetic query and drill-down for comparison with the recorded benchmarks", run => chart(run, reportPlan, store, true)],
    quality: ["Find intentional duplicate emails in the synthetic data", quality],
    chat: ["Retrieve database evidence for ‘Who placed the most orders?’", chart],
    advisor: ["Collect source size and schema evidence for a database recommendation", health],
    documents: ["Preview structured records that could be used as source evidence. Document indexing requires a PDF and vector connection.", run => records(run, "invoices", subscriptions)],
    settings: ["Generate a validated query as an example of the data available to an AI workflow", command],
  };

  for (const [name, [description, execute]] of Object.entries(checks)) {
    const panel = get(`panel-${name}`);
    const existing = panel.querySelector("[data-demo-preview]");
    const card = existing ?? node("section", undefined, "workspace-card demo-preview menu-demo-check");
    const status = node("p", undefined, "demo-preview-source");
    status.setAttribute("role", "status");
    const results = node("div", undefined, "menu-demo-results");
    const button = node("button", "Run demo check");
    button.type = "button";
    card.append(node("h3", "Demo performance"), node("p", description), button, status, results);
    if (!existing) panel.append(card);
    card.setAttribute("aria-label", "Demo performance");

    button.addEventListener("click", async () => {
      const started = performance.now();
      const timings = [];
      button.disabled = true;
      status.textContent = "Running against the built-in synthetic database…";
      results.replaceChildren();
      const run = async (path, input) => {
        const time = performance.now();
        const result = await post(path, input);
        timings.push([path, `${Math.round(performance.now() - time)} ms`]);
        return result;
      };
      try {
        const output = await execute(run);
        const elapsed = Math.round(performance.now() - started);
        status.textContent = `Completed in ${elapsed} ms · Browser elapsed time · ${new Date().toLocaleTimeString()}`;
        results.append(...output, table("Request timings", ["Request", "Elapsed"], timings));
      } catch (error) {
        status.textContent = `Demo check failed: ${error.message}`;
        if (timings.length) results.append(table("Completed requests", ["Request", "Elapsed"], timings));
      } finally {
        button.disabled = false;
      }
    });
  }
});
