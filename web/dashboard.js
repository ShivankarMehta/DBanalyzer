const dashboardWidgets = [];
const dashboardChartThemes = new Map();

function refreshDashboardChartThemes() {
  for (const [chart, report] of dashboardChartThemes) chart.setOption(dashboardChartOptions(report));
}
let dashboardAssets;

function loadDashboardAsset(tag, address) {
  return new Promise((resolve, reject) => {
    const asset = document.createElement(tag);
    if (tag === "link") {
      asset.rel = "stylesheet";
      asset.href = address;
    } else {
      asset.src = address;
    }
    asset.onload = resolve;
    asset.onerror = () => { asset.remove(); reject(new Error("Could not load a dashboard library.")); };
    document.head.append(asset);
  });
}

function loadDashboardLibraries() {
  dashboardAssets ??= Promise.all([
    globalThis.echarts || loadDashboardAsset("script", "/vendor/echarts.min.js"),
    globalThis.Tabulator || loadDashboardAsset("script", "/vendor/tabulator.min.js"),
    loadDashboardAsset("link", "/vendor/tabulator_midnight.min.css"),
  ]).then(() => Boolean(globalThis.echarts && globalThis.Tabulator))
    .catch(() => { dashboardAssets = undefined; return false; });
  return dashboardAssets;
}

function clearDashboardWidgets() {
  for (const dispose of dashboardWidgets.splice(0)) dispose();
  get("dashboard-results").replaceChildren();
}

function dashboardChartOptions(report) {
  const rows = report.rows.slice(0, report.chart_rows);
  const labels = rows.map((row) => String(row[0] ?? "(null)"));
  const values = rows.map((row) => row[1] == null ? null : Number(row[1]));
  const theme = chartTheme();
  const options = {
    backgroundColor: "transparent", color: theme.colors, aria: { enabled: true },
    textStyle: { color: theme.label },
    animationDuration: 180, tooltip: { renderMode: "richText", confine: true,
      backgroundColor: theme.surface, borderColor: theme.grid, textStyle: { color: theme.label } },
  };
  if (report.chart === "pie" || report.chart === "doughnut") {
    return {
      ...options, legend: { type: "scroll", bottom: 0, textStyle: { color: theme.label } },
      series: [{
        type: "pie", name: report.headers[1],
        radius: report.chart === "doughnut" ? ["35%", "63%"] : "63%",
        center: ["50%", "43%"], label: { show: false },
        data: labels.map((name, i) => ({ name, value: values[i] })),
      }],
    };
  }
  const horizontal = report.chart === "bar";
  const stepped = report.chart === "step";
  const dot = report.chart === "dot";
  const line = report.chart === "line" || report.chart === "area" || stepped;
  const category = { type: "category", data: labels, axisLabel: { color: theme.label, overflow: "truncate", width: horizontal ? 110 : 82 },
    axisLine: { lineStyle: { color: theme.grid } } };
  const numeric = { type: "value", axisLabel: { color: theme.label }, splitLine: { lineStyle: { color: theme.grid } } };
  const zoomAxis = horizontal ? { yAxisIndex: 0 } : { xAxisIndex: 0 };
  const zoom = labels.length > 14 ? [
    { type: "inside", ...zoomAxis, endValue: 13, zoomOnMouseWheel: "ctrl" },
    { type: "slider", ...zoomAxis, orient: horizontal ? "vertical" : "horizontal", endValue: 13, showDetail: false },
  ] : undefined;
  return {
    ...options, tooltip: { ...options.tooltip, trigger: "axis" },
    grid: { containLabel: true, top: 20, left: 8, right: horizontal && zoom ? 50 : 24, bottom: !horizontal && zoom ? 48 : 15 },
    xAxis: horizontal ? numeric : category, yAxis: horizontal ? { ...category, inverse: true } : numeric, dataZoom: zoom,
    series: [{
      type: dot ? "scatter" : line ? "line" : "bar", name: report.headers[1],
      data: dot ? values.map((value, index) => [index, value]) : values,
      step: stepped ? "end" : undefined,
      areaStyle: report.chart === "area" ? { opacity: 0.24 } : undefined,
      showSymbol: true, barMaxWidth: 38,
    }],
  };
}

function renderDashboardChart(report, host, label, drill) {
  if (!report.chart_rows) return;
  if (report.chart === "lollipop") {
    const canvas = node("canvas");
    canvas.setAttribute("role", "img");
    canvas.setAttribute("aria-label", label);
    const legend = node("div", undefined, "report-legend");
    host.append(canvas, legend);
    drawReportChart(report, canvas, legend, drill);
    return;
  }
  const container = node("div", undefined, "dashboard-chart");
  container.setAttribute("role", "img");
  container.setAttribute("aria-label", label);
  host.append(container);
  const chart = globalThis.echarts.init(container);
  dashboardChartThemes.set(chart, report);
  chart.setOption(dashboardChartOptions(report));
  if (drill) chart.on("click", { componentType: "series" }, (event) => drill(event.dataIndex));
  const resize = new ResizeObserver(() => {
    if (container.clientWidth > 0) chart.resize();
  });
  resize.observe(container);
  dashboardWidgets.push(() => { resize.disconnect(); dashboardChartThemes.delete(chart); chart.dispose(); });
}

function renderDashboardTable(report, host) {
  const tableHost = node("div", undefined, "dashboard-table");
  host.append(tableHost);
  const columns = report.headers.map((label, index) => ({
    title: `Column ${index + 1}`, titleFormatter: () => node("span", label), field: `c${index}`,
    sorter: report.rows.every((row) => row[index] == null || typeof row[index] === "number") ? "number" : "string",
    headerFilter: "input", headerFilterPlaceholder: "Filter",
    formatter: (cell) => node("span", cell.getValue() ?? "—"), minWidth: 115,
  }));
  const data = report.rows.map((row) => Object.fromEntries(row.map((value, index) => [`c${index}`, value])));
  const table = new globalThis.Tabulator(tableHost, {
    data, columns, layout: "fitDataStretch",
    pagination: data.length > 15, paginationMode: "local", paginationSize: 15,
    paginationSizeSelector: [15, 30, 50], placeholder: "No rows returned",
  });
  dashboardWidgets.push(() => table.destroy());
}

function addDashboardDrill(panel, widget, report, input) {
  const controls = node("div", undefined, "report-actions dashboard-drill-actions");
  const label = node("label", "Chart category");
  const select = node("select");
  populateOptions(select, report.categories.map((category, index) => ({
    value: String(index), label: String(report.rows[index][0] ?? "(null)"),
  })).filter(({ value }) => report.categories[Number(value)] != null), "Choose a category");
  label.append(select);
  const open = node("button", "View contributing records");
  open.type = "button";
  const status = node("p");
  status.setAttribute("role", "status");
  const results = node("div", undefined, "table-wrap");
  const drill = async (index) => {
    if (!Number.isInteger(index) || index < 0 || index >= report.categories.length || report.categories[index] == null) return;
    const run = ++drillRun;
    select.value = String(index);
    status.textContent = "Loading contributing records…";
    results.replaceChildren();
    try {
      const detail = await post("/dashboard-drill", { ...input, category: report.categories[index] });
      if (run !== drillRun || !widget.isConnected) return;
      const count = detail.rows.length;
      status.textContent = detail.size_limited ? count + " records shown within the preview size limit." : detail.limited ? "Showing the first 500 contributing records." :
        count + (count === 1 ? " contributing record." : " contributing records.");
      results.append(reportResultTable(detail));
    } catch (error) {
      if (run === drillRun && widget.isConnected) status.textContent = error.message;
    }
  };
  let drillRun = 0;
  open.addEventListener("click", () => drill(select.value === "" ? -1 : Number(select.value)));
  controls.append(label, open);
  panel.append(controls, status, results);
  return drill;
}

function renderDashboardReport(widget, report, label, enhanced, input) {
  const summary = report.size_limited ? `${report.rows.length} rows shown within the preview size limit` : report.limited ? "First 500 result rows" : `${report.rows.length} result rows`;
  const span = report.chart_rows && report.chart_rows < report.rows.length
    ? ` · Chart shows ${report.chart_rows} categories` : "";
  widget.append(node("p", summary + span, "dashboard-row-count"));
  const drillPanel = node("div", undefined, "dashboard-drill");
  const drill = input && report.categories?.some((category) => category != null) ? addDashboardDrill(drillPanel, widget, report, input) : undefined;
  if (enhanced) {
    renderDashboardChart(report, widget, label, drill);
    if (drill) widget.append(drillPanel);
    renderDashboardTable(report, widget);
  } else {
    const canvas = node("canvas");
    canvas.setAttribute("role", "img");
    canvas.setAttribute("aria-label", label);
    const legend = node("div", undefined, "report-legend");
    const table = node("div", undefined, "table-wrap");
    table.append(reportResultTable(report));
    widget.append(canvas, legend);
    if (drill) widget.append(drillPanel);
    widget.append(table);
    drawReportChart(report, canvas, legend, drill);
  }
  const query = report.sql ?? report.mongosh;
  if (!query) return;
  const details = node("div", undefined, "dashboard-command");
  details.append(node("h4", report.sql ? "Source SQL" : "Source mongosh command"));
  details.append(node("pre", query + (report.parameters?.length
    ? `\n\nParameters in order\n${JSON.stringify(report.parameters)}` : "")));
  widget.append(details);
}
