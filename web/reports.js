const reportForm = document.getElementById("report-builder");
const reportControls = reportForm.elements;
const reportDraftForm = document.getElementById("report-draft-form");
let reportSource;
let reportCatalog;
let reportObjects = [];
let latestReport;
let reportRun = 0;
let commandRun = 0;
let exportJob;
let reportJoins = [];
let joinRun = 0;
let reportUnit = "";
let reviewedReport;
const recentReportRuns = new Map();
const reportReview = document.getElementById("report-review");

function setReportSource(catalog, source) {
  reportSource = source;
  invalidateReportReview();
  renderReportHistory(catalog.source_id);
  reportUnit = "";
  reportCatalog = catalog;
  reportObjects = catalog.objects.filter((object) => reportFields(object).length);
  reportRun++;
  commandRun++;
  latestReport = undefined;
  get("download-report").disabled = true;
  get("report-preview").hidden = true;
  get("report-query-panel").hidden = true;
  get("report-plan-panel").hidden = true;
  get("report-filters").replaceChildren();
  reportControls.date_group.value = "";
  get("report-draft-status").textContent = "";
  reportDraftForm.hidden = reportObjects.length === 0;
  reportDraftForm.querySelector("button").textContent = catalog.engine === "mongodb" ? "Draft report" : "Draft report and SQL";
  renderDemoReports(catalog.demo?.reports ?? []);
  renderDemoChartPreviews(catalog.demo_id);
  reportForm.querySelector("fieldset").disabled = reportObjects.length === 0 || !source;
  reportControls.table.replaceChildren(...reportObjects.map((object, index) => {
    const option = node("option", object.name);
    option.value = String(index);
    return option;
  }));
  get("report-status").textContent = !source ? "Reconnect the source to run data reports." : reportObjects.length ? "" : catalog.engine === "mongodb"
    ? "Inspect a collection with a validator or enable field inference to choose columns."
    : "The inspected catalog has no selectable columns.";
  loadReportJoins().catch((error) => { get("report-status").textContent = error.message; });
}

function reportFields(object) {
  if (object.kind === "keyspace") return [];
  return object.fields.filter((field) => !field.name.includes("[]") &&
    !/^(array|object|jsonb?|blob|bytea)\b/i.test(field.type));
}

function reportSelectableFields() {
  const object = reportObjects[Number(reportControls.table.value)];
  const fields = object ? reportFields(object) : [];
  const join = reportJoins.find((item) => item.id === reportControls.join.value);
  const target = join && reportObjects.find((item) => item.name === join.table);
  return [...fields, ...(target ? reportFields(target).map((field) => ({
    ...field, name: "join:" + field.name, label: target.name + "." + field.name,
  })) : [])];
}

function numericReportFields(fields) {
  return fields.filter(({ type = "" }) => !type.endsWith("[]") &&
    ((!type && reportCatalog?.engine === "sqlite") ||
      /^(tinyint|smallint|mediumint|int|integer|bigint|smallserial|serial|bigserial|numeric|decimal|real|float|double|long|number)\b/i.test(type)));
}

function updateReportFields() {
  const fields = reportSelectableFields();
  const numeric = numericReportFields(fields);
  for (const control of [reportControls.group, reportControls.measure, reportControls.columns]) {
    const options = control === reportControls.measure ? numeric : fields;
    control.replaceChildren(...options.map((field) => {
      const option = node("option", field.label ?? field.name);
      option.value = field.name;
      return option;
    }));
  }
  const join = reportJoins.find((item) => item.id === reportControls.join.value);
  const path = get("report-join-path");
  path.hidden = !join;
  const object = reportObjects[Number(reportControls.table.value)];
  path.textContent = join ? join.pairs.map((pair) => `${object.name}.${pair.from} = ${join.table}.${pair.to}`).join(" AND ") : "";
  get("report-fanout").hidden = !join?.fanout;
}

async function loadReportJoins(selected = "") {
  const run = ++joinRun;
  const table = reportObjects[Number(reportControls.table.value)];
  reportJoins = [];
  reportControls.join.replaceChildren();
  reportControls.allow_fanout.checked = false;
  get("report-join-label").hidden = true;
  updateReportFields();
  if (!table || reportCatalog?.engine === "mongodb" || !reportCatalog?.snapshot_id) return;
  const joins = await getJSON(`/report-joins?snapshot_id=${encodeURIComponent(reportCatalog.snapshot_id)}&table=${encodeURIComponent(table.name)}`);
  if (run !== joinRun) return;
  reportJoins = joins;
  populateOptions(reportControls.join, joins.map((item) => ({
    value: item.id, label: `${item.table} (${item.pairs.map((pair) => pair.from).join(", ")})${item.cardinality ? " · " + item.cardinality : ""}`,
  })), "No join");
  get("report-join-label").hidden = !joins.length;
  if (selected && !joins.some((item) => item.id === selected)) throw new Error("The saved join is no longer available in this schema.");
  reportControls.join.value = selected;
  updateReportFields();
}

function updateReportMode() {
  const operation = reportControls.operation.value;
  const detail = operation === "detail";
  for (const id of ["report-group", "report-order", "report-chart", "report-date-group"]) get(id).hidden = detail;
  get("report-columns").hidden = !detail;
  get("report-measure").hidden = detail || operation === "count";
}

reportControls.table.addEventListener("change", () => {
  get("report-filters").replaceChildren();
  loadReportJoins().catch((error) => { get("report-status").textContent = error.message; });
});
reportControls.join.addEventListener("change", () => {
  reportControls.allow_fanout.checked = false;
  get("report-filters").replaceChildren();
  updateReportFields();
});
reportControls.operation.addEventListener("change", updateReportMode);
reportForm.addEventListener("change", (event) => {
  if ([reportControls.operation, reportControls.table, reportControls.measure, reportControls.join].includes(event.target)) reportUnit = "";
  invalidateReportReview();
  commandRun++;
  get("report-plan-panel").hidden = true;
  if (get("report-query-panel").dataset.preview === "true") get("report-query-panel").hidden = true;
  markDemoReport();
});

async function applyReportPlan(plan) {
  const catalog = reportCatalog;
  invalidateReportReview();
  reportRun++;
  commandRun++;
  latestReport = undefined;
  get("report-preview").hidden = true;
  get("report-query-panel").hidden = true;
  get("report-plan-panel").hidden = true;
  get("download-report").disabled = true;
  const index = reportObjects.findIndex((object) => object.name === plan.table);
  if (index < 0) throw new Error("The draft selected a table outside the report builder.");
  reportControls.table.value = String(index);
  reportControls.operation.value = plan.operation;
  reportControls.chart.value = plan.chart;
  reportControls.order.value = plan.order || "category";
  await loadReportJoins(plan.join ?? "");
  if (catalog !== reportCatalog || reportControls.table.value !== String(index)) return;
  reportUnit = plan.unit ?? "";
  reportControls.allow_fanout.checked = Boolean(plan.allow_fanout);
  reportControls.date_group.value = plan.date_group ?? "";
  updateReportMode();
  if (plan.group) reportControls.group.value = plan.group;
  if (plan.measure) reportControls.measure.value = plan.measure;
  for (const option of reportControls.columns.options) {
    option.selected = (plan.columns ?? []).includes(option.value);
  }
  const filterHost = get("report-filters");
  filterHost.replaceChildren();
  for (const filter of plan.filters ?? []) addFilterRow(filterHost, reportSelectableFields(), filter, 8);
}

function markDemoReport(active) {
  for (const button of get("demo-report-options").children) {
    button.setAttribute("aria-pressed", String(button === active));
  }
}

function renderDemoChartPreviews(demoID) {
  const key = Object.hasOwn(demoChartPreviews, demoID) ? demoID : "demo";
  const source = get("report-example-source");
  const labels = {
    demo: "Store orders",
    "demo-mysql": "Inventory",
    "demo-postgresql": "Subscriptions",
    "demo-mongodb": "Product events",
  };
  source.textContent = labels[key] + " demo · Synthetic data";
  get("report-example-charts").replaceChildren(...demoChartPreviews[key].map(demoChartFigure));
  get("home-example-source").textContent = source.textContent;
  get("home-example-charts").replaceChildren(...demoChartPreviews[key].map(demoChartFigure));
  renderWorkspaceExamples(key, source.textContent);
}

function demoChartFigure(preview) {
  const figure = node("figure", undefined, "report-example-chart");
  const title = node("figcaption", preview.label);
  const canvas = node("canvas");
  canvas.setAttribute("role", "img");
  canvas.setAttribute("aria-label", preview.label + " chart");
  const legend = node("div", undefined, "report-legend");
  figure.append(title, canvas, legend);
  if (preview.chart_rows < preview.total_categories) {
    figure.append(node("small", "Showing " + preview.chart_rows + " of " + preview.total_categories + " categories."));
  }
  drawReportChart(preview, canvas, legend);
  return figure;
}

function renderWorkspaceExamples(key, sourceLabel) {
  const [table, headers, rows] = demoRecordPreviews[key];
  const charts = demoChartPreviews[key];
  const [group, measure] = charts[0].headers;
  const [category, value] = charts[0].rows[0];
  const formattedValue = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(value);
  const summary = `In the example report, ${group} “${category}” has a result of ${formattedValue} (${measure}).`;
  const records = () => demoPreviewTable(table, headers, rows);
  const examples = {
    connection: ["Example database and report", records(), demoChartFigure(charts[0])],
    schema: ["Example table rows", records()],
    reports: ["Example report rows", demoPreviewTable(charts[0].label, charts[0].headers, charts[0].rows.slice(0, 3))],
    dashboards: ["Example dashboard", ...charts.map(demoChartFigure)],
    sharing: ["Example shared data", node("p", "A row preview as a recipient would see it after opening a share link."), records()],
    glossary: ["Example business metric", demoPreviewTable(charts[0].label, ["Calculation", "Grouped by", "Example result"], [[measure, group, formattedValue]])],
    chat: ["Example answer", node("p", "Question · What does the first category in the “" + charts[0].label + "” report show?"), node("p", summary)],
    quality: ["Example quality result", node("p", `Missing values in ${table}.${headers[0]} · ${rows.filter(row => row[0] == null).length} of ${rows.length} sampled rows flagged.`), records()],
    analysis: ["Example analysis finding", node("p", `Grouping by ${group} lets you compare ${measure.toLowerCase()} across categories. ${summary}`), demoPreviewTable(charts[0].label, [group, measure], [[category, value]])],
    settings: ["Example AI task", node("p", `A report draft can group by ${group} and calculate ${measure.toLowerCase()}.`), demoPreviewTable(charts[0].label, [group, measure], [[category, value]])],
  };
  for (const host of document.querySelectorAll("[data-demo-preview]")) {
    const [heading, ...content] = examples[host.dataset.demoPreview];
    const title = node("h3", heading);
    const label = node("p", sourceLabel, "demo-preview-source");
    const body = node("div", undefined, "report-example-charts");
    body.append(...content);
    host.replaceChildren(title, label, body);
  }
}

function demoPreviewTable(title, headers, rows) {
  const wrap = node("div", undefined, "table-wrap");
  const table = reportResultTable({ headers, rows });
  table.createCaption().textContent = title;
  wrap.append(table);
  return wrap;
}

function renderDemoReports(examples) {
  const gallery = get("demo-report-gallery");
  const options = get("demo-report-options");
  gallery.hidden = examples.length === 0;
  options.replaceChildren();
  for (const { label, plan } of examples) {
    const button = node("button", label);
    button.type = "button";
    button.setAttribute("aria-pressed", "false");
    const format = plan.chart === "table" ? "Detail table" : `${plan.chart[0].toUpperCase()}${plan.chart.slice(1)} chart`;
    button.append(node("small", format));
    button.addEventListener("click", async () => {
      try {
        await applyReportPlan(plan);
        markDemoReport(button);
        showReportCommand({}, false);
        reportForm.requestSubmit();
      } catch (error) { get("report-status").textContent = error.message; }
    });
    options.append(button);
  }
}

reportDraftForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const catalog = reportCatalog;
  if (!catalog) return;
  const button = reportDraftForm.querySelector("button");
  const status = get("report-draft-status");
  const selected = reportObjects[Number(reportControls.table.value)];
  button.disabled = true;
  status.textContent = "Drafting the report from schema metadata…";
  try {
    const result = await post("/report-draft", {
      description: reportDraftForm.elements.description.value,
      snapshot_id: catalog.snapshot_id,
      selected_table: reportDraftForm.elements.selected_table.checked ? selected?.name : undefined,
    });
    if (catalog !== reportCatalog) return;
    if (!result.plan) {
      status.textContent = result.clarification;
      if (result.used_objects?.length) status.append(node("small", `Schema consulted: ${result.used_objects.join(", ")}`, "schema-used"));
      return;
    }
    const plan = result.plan;
    await applyReportPlan(plan);
    if (catalog !== reportCatalog) return;
    markDemoReport();
    if (!reportControls.measure.value && !["count", "detail"].includes(plan.operation)) {
      throw new Error("The draft did not select a numeric measure. Select one before running the report.");
    }
    commandRun++;
    showReportCommand(result, true);
    status.textContent = "AI draft ready. Review its fields and select Review report to see the estimated plan.";
    if (result.used_objects?.length) status.append(node("small", `Schema consulted: ${result.used_objects.join(", ")}`, "schema-used"));
  } catch (error) {
    if (catalog === reportCatalog) status.textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

function showReportCommand(command, preview) {
  const panel = get("report-query-panel");
  const text = command.sql ?? command.mongosh ?? "";
  const language = command.mongosh ? "mongosh command" : "SQL";
  get("report-query").textContent = text + (command.parameters?.length
    ? `\n\nParameters in order\n${JSON.stringify(command.parameters)}` : "");
  get("report-query-title").textContent = preview ? `Preview ${language}` : `${language} for this report`;
  panel.dataset.preview = String(preview);
  panel.hidden = !text;
}

function currentReportPlan() {
  const table = reportObjects[Number(reportControls.table.value)];
  if (!table) return;
  const operation = reportControls.operation.value;
  if (operation !== "count" && operation !== "detail" && !reportControls.measure.value) {
    get("report-status").textContent = "This table has no selectable numeric columns. Choose a count or detail report.";
    return;
  }
  return {
    table: table.name, operation, unit: operation === "detail" ? "" : reportUnit,
    chart: operation === "detail" ? "table" : reportControls.chart.value,
    group: reportControls.group.value, measure: reportControls.measure.value,
    order: reportControls.order.value,
    columns: [...reportControls.columns.selectedOptions].map((option) => option.value),
    date_group: operation === "detail" ? "" : reportControls.date_group.value,
    join: reportControls.join.value,
    allow_fanout: reportControls.allow_fanout.checked,
    filters: readFilterRows(get("report-filters")),
  };
}

function reportRequest(plan) {
  return { ...reportSource, ...plan, snapshot_id: reportCatalog?.snapshot_id };
}

document.getElementById("preview-report-command").addEventListener("click", async () => {
  const source = reportSource;
  const plan = currentReportPlan();
  if (!source || !plan) return;
  const run = ++commandRun;
  try {
    const command = await post("/report-command", reportRequest(plan));
    if (run === commandRun) showReportCommand(command, true);
  } catch (error) {
    if (run === commandRun) get("report-status").textContent = error.message;
  }
});

document.getElementById("copy-report-command").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText(get("report-query").textContent);
    get("report-status").textContent = "Command copied.";
  } catch {
    get("report-status").textContent = "Clipboard unavailable. Select the command text to copy it.";
  }
});

function invalidateReportReview() {
  reviewedReport = undefined;
  reportReview.hidden = true;
  get("report-review-status").textContent = "";
}

document.getElementById("close-report-review").addEventListener("click", () => {
  invalidateReportReview();
  reportForm.querySelector('button[type="submit"]').focus();
});

function renderReportHistory(source = reportCatalog?.source_id) {
  const entries = recentReportRuns.get(source) ?? [];
  get("report-run-history").replaceChildren(...entries.map(({ table, rows, at }) =>
    node("li", new Date(at).toLocaleTimeString() + " · " + table + " · " + rows + " rows")));
  get("report-history-panel").hidden = !entries.length;
}

reportForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const source = reportSource;
  const plan = currentReportPlan();
  if (!source || !plan) return;
  invalidateReportReview();
  const sequence = ++commandRun;
  const input = reportRequest(plan);
  const status = get("report-status");
  status.textContent = "Preparing the command and estimated plan…";
  try {
    const [command, estimate] = await Promise.all([post("/report-command", input), post("/report-explain", input)]);
    if (sequence !== commandRun || JSON.stringify(input) !== JSON.stringify(reportRequest(currentReportPlan()))) return;
    reviewedReport = input;
    get("review-command-title").textContent = command.mongosh ? "MongoDB command" : "SQL command";
    get("review-command").textContent = (command.sql ?? command.mongosh ?? "") +
      (command.parameters?.length ? "\n\nParameters in order\n" + JSON.stringify(command.parameters) : "");
    get("review-plan").textContent = estimate.plan;
    get("review-plan-notes").replaceChildren(...(estimate.notes ?? []).map((note) => node("li", note)));
    get("report-review-status").textContent = "Read-only · 500-row preview · 15-second timeout";
    get("execute-reviewed-report").disabled = false;
    status.textContent = "";
    reportReview.hidden = false;
    reportReview.focus();
  } catch (error) {
    if (sequence === commandRun) status.textContent = error.message;
  }
});

document.getElementById("execute-reviewed-report").addEventListener("click", async () => {
  const input = reviewedReport;
  if (!input || JSON.stringify(input) !== JSON.stringify(reportRequest(currentReportPlan()))) {
    invalidateReportReview();
    get("report-status").textContent = "The report changed. Review the new command before running.";
    return;
  }
  const source = reportCatalog?.source_id;
  const run = ++reportRun;
  const button = get("execute-reviewed-report");
  button.disabled = true;
  get("report-review-status").textContent = "Running read-only report…";
  try {
    const result = await post("/report", input);
    if (run !== reportRun) return;
    latestReport = result;
    const previous = recentReportRuns.get(source) ?? [];
    recentReportRuns.set(source, [{ table: input.table, rows: result.rows.length, at: Date.now() }, ...previous].slice(0, 12));
    renderReportHistory(source);
    invalidateReportReview();
    showReport(result);
    get("report-title").focus();
    showReportCommand(result, false);
    get("download-report").disabled = false;
    const rowMessage = result.size_limited ? `Showing ${result.rows.length} rows within the preview size limit.` : result.limited ? "Showing the first 500 result rows." : `${result.rows.length} result rows.`;
    get("report-status").textContent = rowMessage + (result.chart_rows && result.chart_rows < result.rows.length
      ? ` The chart uses the first ${result.chart_rows}.` : "");
  } catch (error) {
    if (run === reportRun) {
      get(reportReview.hidden ? "report-status" : "report-review-status").textContent = error.message;
    }
  } finally {
    button.disabled = false;
  }
});

let resultPage = 0;
const resultCollator = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

function showReport(report) {
  get("report-preview").hidden = false;
  get("report-title").textContent = report.title;
  get("report-result-filter").value = "";
  resultPage = 0;
  const choices = report.headers.flatMap((title, index) => [
    new Option(title + " · ascending", index + ":asc"),
    new Option(title + " · descending", index + ":desc"),
  ]);
  get("report-result-sort").replaceChildren(new Option("Original order", ""), ...choices);
  renderFilteredReport();
  drawReportChart(report);
}

function renderFilteredReport() {
  if (!latestReport) return;
  const filter = get("report-result-filter").value.toLowerCase();
  const rows = latestReport.rows.filter((row) => row.some((value) => String(value ?? "").toLowerCase().includes(filter)));
  const [column, direction] = get("report-result-sort").value.split(":");
  if (direction) {
    rows.sort((a, b) => {
      const left = a[column], right = b[column];
      if (left == null || right == null) return Number(left == null) - Number(right == null);
      const order = typeof left === "number" && typeof right === "number" ?
        left - right : resultCollator.compare(String(left), String(right));
      return direction === "desc" ? -order : order;
    });
  }
  const size = Number(get("report-result-page-size").value);
  const start = resultPage * size;
  const visible = rows.slice(start, start + size);
  get("share-report-rows").disabled = visible.length === 0;
  get("share-report-rows").onclick = () => openReportShare(latestReport, visible);
  get("report-data").replaceChildren(visible.length ? reportResultTable({ ...latestReport, rows: visible }) :
    node("p", filter ? "No returned rows match your search." : "The report returned no rows."));
  const range = visible.length ? (start + 1) + "–" + (start + visible.length) : "0";
  get("report-visible-rows").textContent = range + " of " + rows.length + (filter ? " matching rows" : " returned rows");
  get("report-previous-page").disabled = resultPage === 0;
  get("report-next-page").disabled = start + size >= rows.length;
}

function resetResultPage() {
  resultPage = 0;
  renderFilteredReport();
}
document.getElementById("report-result-filter").addEventListener("input", resetResultPage);
document.getElementById("report-result-sort").addEventListener("change", resetResultPage);
document.getElementById("report-result-page-size").addEventListener("change", resetResultPage);
document.getElementById("report-previous-page").addEventListener("click", () => { resultPage--; renderFilteredReport(); });
document.getElementById("report-next-page").addEventListener("click", () => { resultPage++; renderFilteredReport(); });

for (const extension of ["csv", "json"]) {
  document.getElementById("export-report-" + extension).addEventListener("click", () => {
    if (!latestReport) return;
    const data = { headers: latestReport.headers, rows: latestReport.rows };
    const csvCell = (value) => {
      let cell = String(value ?? "");
      if (typeof value === "string" && /^[\t\r\n]|^\s*[=+@-]/.test(cell)) cell = "'" + cell;
      return '"' + cell.replaceAll('"', '""') + '"';
    };
    const contents = extension === "json" ? JSON.stringify(data, null, 2) :
      [data.headers, ...data.rows].map((row) => row.map(csvCell).join(",")).join("\r\n");
    const url = URL.createObjectURL(new Blob([contents], { type: extension === "json" ? "application/json" : "text/csv;charset=utf-8" }));
    const link = node("a");
    link.href = url;
    link.download = "database-report." + extension;
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  });
}

function reportResultTable(report) {
  const table = node("table");
  const header = table.createTHead().insertRow();
  for (const title of report.headers) {
    const cell = node("th", title);
    cell.scope = "col";
    header.append(cell);
  }
  const body = table.createTBody();
  for (const result of report.rows) {
    const row = body.insertRow();
    for (const value of result) row.insertCell().textContent = value ?? "—";
  }
  return table;
}

function chartTheme() {
  const style = getComputedStyle(document.documentElement);
  const value = (name) => style.getPropertyValue(name).trim();
  return { colors: value("--chart-colors").split(/\s*,\s*/), label: value("--muted"),
    grid: value("--border"), fill: value("--chart-fill"), surface: value("--inset") };
}

const canvasChartThemes = new WeakMap();
function refreshCanvasChart(canvas) {
  const redraw = canvasChartThemes.get(canvas);
  if (redraw) redraw();
}

function drawReportChart(report, canvas = get("report-canvas"), legend = get("report-legend")) {
  canvasChartThemes.set(canvas, () => drawReportChart(report, canvas, legend));
  const theme = chartTheme();
  const chartColors = theme.colors;
  legend.replaceChildren();
  canvas.hidden = report.chart_rows === 0;
  if (canvas.hidden) return;
  const rows = report.rows.slice(0, report.chart_rows);
  const values = rows.map((row) => row[1] === null ? null : Number(row[1]));
  const labels = rows.map((row) => String(row[0] ?? "(null)"));
  const isBar = report.chart === "bar";
  const width = 760;
  const height = isBar ? Math.max(240, 36 + rows.length * 24) : 315;
  canvas.width = width * 2;
  canvas.height = height * 2;
  const ctx = canvas.getContext("2d");
  ctx.scale(2, 2);
  ctx.font = "13px system-ui";
  ctx.fillStyle = theme.label;
  if (report.chart === "pie" || report.chart === "doughnut") {
    const total = values.reduce((sum, value) => sum + value, 0);
    let angle = -Math.PI / 2;
    rows.forEach((_, index) => {
      const next = angle + 2 * Math.PI * (values[index] / total);
      ctx.beginPath();
      if (report.chart === "pie") ctx.moveTo(width / 2, height / 2);
      ctx.arc(width / 2, height / 2, 130, angle, next);
      if (report.chart === "doughnut") ctx.arc(width / 2, height / 2, 72, next, angle, true);
      ctx.closePath();
      ctx.fillStyle = chartColors[index % chartColors.length];
      ctx.fill();
      angle = next;
      const item = node("span", `■ ${labels[index]} (${(100 * values[index] / total).toFixed(1)}%)`);
      item.style.color = chartColors[index % chartColors.length];
      legend.append(item);
    });
    return;
  }
  const min = Math.min(0, ...values.filter(Number.isFinite));
  const max = Math.max(0, ...values.filter(Number.isFinite));
  const scale = max - min || 1;
  const left = isBar ? 155 : 76;
  const right = width - 22;
  const top = 18;
  const bottom = height - (isBar ? 25 : 47);
  const x = (value) => left + (value - min) / scale * (right - left);
  const y = (value) => bottom - (value - min) / scale * (bottom - top);
  const labelValue = new Intl.NumberFormat(undefined, { notation: "compact", maximumFractionDigits: 2 });
  ctx.strokeStyle = theme.grid;
  for (let i = 0; i <= 4; i++) {
    const value = min + scale * i / 4;
    ctx.beginPath();
    ctx.fillStyle = theme.label;
    if (isBar) {
      ctx.moveTo(x(value), top);
      ctx.lineTo(x(value), bottom);
      ctx.fillText(labelValue.format(value), x(value) - 8, bottom + 17);
    } else {
      ctx.moveTo(left, y(value));
      ctx.lineTo(right, y(value));
      ctx.fillText(labelValue.format(value), 8, y(value) + 4);
    }
    ctx.stroke();
  }
  const step = (isBar ? bottom - top : right - left) / rows.length;
  const point = (index) => left + (index + 0.5) * step;
  const line = report.chart === "line" || report.chart === "area";
  let segment = [];
  const drawSegment = () => {
    if (!segment.length) return;
    ctx.beginPath();
    ctx.moveTo(segment[0][0], segment[0][1]);
    for (const [px, py] of segment.slice(1)) ctx.lineTo(px, py);
    ctx.strokeStyle = chartColors[0];
    ctx.lineWidth = 2;
    ctx.stroke();
    if (report.chart === "area") {
      ctx.lineTo(segment.at(-1)[0], y(0));
      ctx.lineTo(segment[0][0], y(0));
      ctx.fillStyle = theme.fill;
      ctx.fill();
    }
    ctx.fillStyle = chartColors[0];
    for (const [px, py] of segment) {
      ctx.beginPath();
      ctx.arc(px, py, 3, 0, Math.PI * 2);
      ctx.fill();
    }
    segment = [];
  };
  values.forEach((value, i) => {
    ctx.fillStyle = chartColors[0];
    if (line) {
      if (Number.isFinite(value)) segment.push([point(i), y(value)]);
      else drawSegment();
    } else if (Number.isFinite(value)) {
      if (isBar) ctx.fillRect(Math.min(x(0), x(value)), top + (i + 0.15) * step, Math.abs(x(value) - x(0)), step * 0.7);
      else ctx.fillRect(point(i) - step * 0.32, Math.min(y(0), y(value)), step * 0.64, Math.abs(y(value) - y(0)));
    }
    ctx.fillStyle = theme.label;
    if (isBar) ctx.fillText(labels[i].slice(0, 22), 8, top + (i + 0.6) * step, left - 16);
    else if (i % Math.ceil(rows.length / 10) === 0) {
      ctx.textAlign = "center";
      ctx.fillText(labels[i].slice(0, 14), point(i), bottom + 19, 76);
      ctx.textAlign = "left";
    }
  });
  drawSegment();
}

document.getElementById("download-report").addEventListener("click", async () => {
  if (!latestReport) return;
  try {
    const response = await fetch("/report-xlsx", {
      method: "POST",
      headers: { "Content-Type": "application/json", ...workspaceHeaders() },
      body: JSON.stringify(latestReport),
    });
    if (!response.ok) throw new Error((await response.json()).error);
    const url = URL.createObjectURL(await response.blob());
    const link = node("a");
    link.href = url;
    link.download = "database-report.xlsx";
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (error) {
    get("report-status").textContent = error.message;
  }
});

async function showExportJob(initial) {
  exportJob = initial.id;
  get("large-export").hidden = false;
  const status = get("large-export-status");
  const download = get("large-export-download");
  try {
    await watchJob(initial, (job) => {
      if (exportJob !== job.id) return false;
      const pending = job.status === "queued" || job.status === "running";
      get("queue-large-export").disabled = pending;
      get("cancel-large-export").hidden = !pending;
      download.hidden = job.status !== "done";
      if (job.status === "done") {
        const progress = job.progress;
        status.textContent = `Workbook ready with ${progress.completed ?? 0} rows.` +
          (progress.limited ? " The export reached the 10,000-row limit." : "");
        download.href = `/jobs/${encodeURIComponent(job.id)}/download`;
      } else if (job.status === "failed" || job.status === "canceled") {
        status.textContent = job.error || "Export canceled.";
      } else {
        status.textContent = job.progress.completed
          ? `Writing workbook… ${job.progress.completed} rows`
          : "Export queued or preparing data…";
      }
      return true;
    });
  } catch (error) {
    if (exportJob === initial.id) {
      status.textContent = error.message;
      get("queue-large-export").disabled = false;
      get("cancel-large-export").hidden = true;
    }
  }
}

async function restoreExport() {
  const id = localStorage.getItem(workspaceStorageKey("analyzer-export"));
  if (!id) return;
  try { showExportJob(await getJSON(`/jobs/${encodeURIComponent(id)}`)); }
  catch { localStorage.removeItem(workspaceStorageKey("analyzer-export")); }
}

document.getElementById("large-export-download").addEventListener("click", async event => {
  if (!activeLocalWorkspace) return;
  event.preventDefault();
  try {
    const response = await fetch(event.currentTarget.href, { headers: workspaceHeaders() });
    if (!response.ok) throw new Error("Could not download this workspace's workbook.");
    const url = URL.createObjectURL(await response.blob());
    const link = node("a");
    link.href = url;
    link.download = "database-report.xlsx";
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (error) {
    get("large-export-status").textContent = error.message;
  }
});

document.getElementById("queue-large-export").addEventListener("click", async () => {
  const source = reportSource;
  const plan = currentReportPlan();
  if (!source || !plan) return;
  get("queue-large-export").disabled = true;
  get("large-export").hidden = false;
  get("large-export-status").textContent = "Requesting workbook (10,000 rows, 16 MiB maximum)…";
  try {
    const job = await post("/export-jobs", reportRequest(plan));
    localStorage.setItem(workspaceStorageKey("analyzer-export"), job.id);
    showExportJob(job);
  } catch (error) {
    get("large-export-status").textContent = error.message;
    get("queue-large-export").disabled = false;
  }
});

document.getElementById("cancel-large-export").addEventListener("click", async () => {
  if (!exportJob) return;
  try { await post("/cancel-job", { id: exportJob }); }
  catch (error) { get("large-export-status").textContent = error.message; }
});

// Snapshots generated from the four built-in synthetic catalogs.
const demoRecordPreviews = {
  demo: ["orders", ["id", "customer_id", "placed_at"], [[1, 1, "2026-01-01"], [2, 2, "2026-01-02"], [3, 1, "2026-01-03"]]],
  "demo-mysql": ["inventory_movements", ["id", "sku", "warehouse_code", "direction", "quantity"], [[1, "A", "N", "in", 30], [2, "A", "N", "out", 12], [3, "B", "E", "in", 45]]],
  "demo-postgresql": ["invoices", ["id", "subscription_id", "billing_month", "amount_cents"], [[1, 1, "2026-01", 5900], [2, 1, "2026-02", 5900], [3, 2, "2026-02", 1900]]],
  "demo-mongodb": ["events", ["_id", "event_type", "duration_ms", "device.os"], [["evt-1", "view", 180, "Windows"], ["evt-2", "view", 230, "Android"], ["evt-3", "search", 470, "Android"]]],
};
const demoChartPreviews = {"demo":[{"chart_rows":12,"headers":["product_id","SUM of quantity"],"total_categories":35,"label":"Units sold by product","rows":[[2,2151],[30,2148],[22,2143],[32,2143],[25,2142],[3,2141],[19,2141],[33,2140],[15,2138],[8,2137],[11,2135],[35,2135]],"chart":"bar"},{"chart_rows":12,"headers":["customer_id","Count of rows"],"total_categories":253,"label":"Orders by customer","rows":[[1,41],[2,41],[12,41],[59,41],[106,41],[153,41],[171,41],[200,41],[218,41],[3,40],[4,40],[6,40]],"chart":"pie"}],"demo-mysql":[{"chart_rows":3,"headers":["warehouse_code","SUM of quantity"],"total_categories":3,"label":"Units moved by warehouse","rows":[["N",175932],["E",175651],["W",131638]],"chart":"column"},{"chart_rows":2,"headers":["direction","Count of rows"],"total_categories":2,"label":"Movements by direction","rows":[["out",6004],["in",4002]],"chart":"doughnut"}],"demo-postgresql":[{"chart_rows":12,"headers":["billing_month","SUM of amount_cents"],"total_categories":28,"label":"Monthly revenue","rows":[["2026-01",5900],["2026-02",7800],["2026-03",13700],["2026-04",1284800],["2026-05",1284800],["2026-06",1284600],["2026-07",1284800],["2026-08",1284800],["2026-09",1284600],["2026-10",1284800],["2026-11",1284800],["2026-12",1284600]],"chart":"line"},{"chart_rows":12,"headers":["billing_month","Count of rows"],"total_categories":28,"label":"Invoices by month","rows":[["2026-01",1],["2026-02",2],["2026-03",3],["2026-04",400],["2026-05",400],["2026-06",400],["2026-07",400],["2026-08",400],["2026-09",400],["2026-10",400],["2026-11",400],["2026-12",400]],"chart":"area"}],"demo-mongodb":[{"chart_rows":3,"headers":["event_type","Count of rows"],"total_categories":3,"label":"Events by type","rows":[["view",6181],["search",2502],["export",1324]],"chart":"doughnut"},{"chart_rows":3,"headers":["device.os","AVG of duration_ms"],"total_categories":3,"label":"Average duration by device","rows":[["Android",804.5617873651772],["iOS",789.5103235747304],["Windows",786.6894639556377]],"chart":"bar"}]};
