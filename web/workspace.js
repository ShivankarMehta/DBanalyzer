let workspaceCatalog;
let workspaceItems = [];
let dashboardResults = [];
let dashboardRun = 0;

function populateOptions(select, options, placeholder) {
  const previous = select.value;
  select.replaceChildren();
  if (placeholder !== undefined) {
    const option = node("option", placeholder);
    option.value = "";
    select.append(option);
  }
  for (const { value, label } of options) {
    const option = node("option", label);
    option.value = value;
    select.append(option);
  }
  if ([...select.options].some((option) => option.value === previous)) select.value = previous;
}

function addFilterRow(host, fields, filter = {}, limit = 8) {
  if (host.children.length >= limit || !fields.length) return;
  const row = node("div", undefined, "filter-row");
  const select = (label, name, options, current) => {
    const input = node("select");
    input.dataset.filter = name;
    populateOptions(input, options);
    if (current !== undefined) {
      if (![...input.options].some((option) => option.value === current)) {
        input.add(new Option(current + " (unavailable)", current));
      }
      input.value = current;
    }
    const wrapper = node("label", label);
    wrapper.append(input);
    row.append(wrapper);
  };
  select("Field", "field", fields.map(({ name, label }) => ({ value: name, label: label ?? name })), filter.field);
  select("Condition", "operator", [
    ["eq", "Equals"], ["ne", "Does not equal"], ["gte", "At least"], ["gt", "Greater than"],
    ["lte", "At most"], ["lt", "Less than"],
  ].map(([value, label]) => ({ value, label })), filter.operator);
  select("Value type", "type", [
    { value: "text", label: "Text" }, { value: "number", label: "Number" }, { value: "date", label: "Date (YYYY-MM-DD)" },
  ], filter.type);
  const value = node("input");
  value.dataset.filter = "value";
  value.maxLength = 1000;
  value.value = filter.value ?? "";
  const wrapper = node("label", "Value");
  wrapper.append(value);
  const remove = node("button", "Remove filter");
  remove.type = "button";
  remove.addEventListener("click", () => row.remove());
  row.append(wrapper, remove);
  host.append(row);
}

function readFilterRows(host) {
  return [...host.children].map((row) => Object.fromEntries(
    [...row.querySelectorAll("[data-filter]")].map((input) => [input.dataset.filter, input.value]),
  ));
}

function setWorkspaceSource(catalog) {
  workspaceCatalog = catalog;
  setFinancialSource(catalog);
  workspaceItems = [];
  dashboardRun++;
  get("run-dashboard").disabled = false;
  dashboardResults = [];
  clearDashboardWidgets();
  get("download-dashboard").disabled = true;
  get("saved-report-name").value = "";
  get("dashboard-form").reset();
  get("dashboard-filters").replaceChildren();
  get("glossary-form").reset();
  const ready = Boolean(catalog.source_id);
  for (const id of ["saved-reports", "dashboard-form", "glossary-form"]) get(id).hidden = !ready;
  get("dashboard-status").textContent = ready ? "Select saved reports for a dashboard." : "Inspect the source again to enable dashboards.";
  get("glossary-status").textContent = ready ? "" : "Inspect the source again to add definitions.";
  get("saved-report-status").textContent = "";
  setBusinessSource(ready);
  setQualitySource(ready);
  renderWorkspace();
  loadSchemaVersions(catalog);
  if (ready) {
    refreshWorkspace(catalog).catch((error) => {
      if (workspaceCatalog === catalog) get("saved-report-status").textContent = error.message;
    });
  }
}

async function refreshWorkspace(catalog = workspaceCatalog) {
  const items = await getJSON(`/workspace?snapshot_id=${encodeURIComponent(catalog.snapshot_id)}`);
  if (workspaceCatalog !== catalog) return;
  workspaceItems = items;
  renderWorkspace();
}

function renderWorkspace() {
  const options = (kind) => workspaceItems.filter((item) => item.kind === kind)
    .map((item) => ({ value: item.id, label: item.label }));
  populateOptions(get("saved-report-select"), options("report"), "New report");
  const dashboards = get("dashboard-form").elements;
  const selected = [...dashboards.reports.selectedOptions].map((option) => option.value);
  populateOptions(dashboards.saved, options("dashboard"), "New dashboard");
  populateOptions(dashboards.reports, options("report"));
  for (const option of dashboards.reports.options) option.selected = selected.includes(option.value);
  populateOptions(
    get("glossary-form").elements.saved,
    [
      ...options("term"),
      ...workspaceItems.filter((item) => item.kind === "rule")
        .map((item) => ({ value: item.id, label: `${item.label} (rule)` })),
    ],
    "New glossary / rule",
  );
  renderBusinessOptions(options("metric"));
  renderQualityOptions(options("quality"));
}

function workspaceItem(id) {
  return workspaceItems.find((item) => item.id === id);
}

async function updateWorkspace(item, remove = false) {
  const catalog = workspaceCatalog;
  const result = await post("/workspace", { snapshot_id: catalog.snapshot_id, item, delete: remove });
  await refreshWorkspace(catalog);
  return workspaceCatalog === catalog ? result : undefined;
}

async function loadSchemaVersions(catalog) {
  const form = get("schema-compare");
  form.querySelector("button").disabled = true;
  get("schema-changes").replaceChildren();
  const status = get("schema-compare-status");
  if (!catalog.source_id) {
    status.textContent = "Inspect the source again to start recording schema versions.";
    return;
  }
  try {
    const versions = await getJSON(`/schema-versions?snapshot_id=${encodeURIComponent(catalog.snapshot_id)}`);
    if (workspaceCatalog !== catalog) return;
    const values = versions.map((item) => ({ value: item.id, label: new Date(item.at).toLocaleString() + " · " + item.id.slice(0, 8) }));
    populateOptions(form.elements.before, values);
    populateOptions(form.elements.after, values);
    form.elements.after.value = catalog.snapshot_id;
    if (versions.length > 1) form.elements.before.value = versions.find((item) => item.id !== catalog.snapshot_id).id;
    form.querySelector("button").disabled = versions.length < 2;
    status.textContent = versions.length < 2
      ? "Reinspect the source after a schema change to record a second version."
      : `${versions.length} saved versions available.`;
  } catch (error) { if (workspaceCatalog === catalog) status.textContent = error.message; }
}

document.getElementById("schema-compare").addEventListener("submit", async (event) => {
  event.preventDefault();
  const catalog = workspaceCatalog;
  const form = event.currentTarget;
  const status = get("schema-compare-status");
  try {
    const params = new URLSearchParams({ from: form.elements.before.value, to: form.elements.after.value });
    const result = await getJSON("/schema-diff?" + params);
    if (workspaceCatalog !== catalog) return;
    status.textContent = result.total > result.changes.length
      ? `${result.total} changes. Showing the first ${result.changes.length}.` : `${result.total} changes.`;
    get("schema-changes").replaceChildren(healthTable(["Object", "Change", "Detail"],
      result.changes.map((item) => [item.object, item.kind, item.detail])));
    if (result.impacts?.length) {
      get("schema-changes").append(node("h3", "Saved work this change would break"));
      get("schema-changes").append(healthTable(["Kind", "Saved work", "Reason"],
        result.impacts.map((item) => [item.kind, item.label, item.reason])));
    }
  } catch (error) { if (workspaceCatalog === catalog) status.textContent = error.message; }
});

document.getElementById("saved-report-select").addEventListener("change", (event) => {
  get("saved-report-name").value = workspaceItem(event.target.value)?.label ?? "";
});

document.getElementById("open-saved-report").addEventListener("click", async () => {
  const item = workspaceItem(get("saved-report-select").value);
  if (!item) return;
  try {
    await applyReportPlan(item.plan);
    get("saved-report-status").textContent = "Report loaded. Edit the selections or run it with current data.";
  } catch (error) { get("saved-report-status").textContent = error.message; }
});

document.getElementById("save-report").addEventListener("click", async () => {
  const plan = currentReportPlan();
  if (!plan) return;
  try {
    const item = await updateWorkspace({ id: get("saved-report-select").value, kind: "report", label: get("saved-report-name").value, plan });
    if (!item) return;
    get("saved-report-select").value = item.id;
    get("saved-report-status").textContent = "Report saved.";
  } catch (error) { get("saved-report-status").textContent = error.message; }
});

document.getElementById("delete-saved-report").addEventListener("click", async () => {
  const item = workspaceItem(get("saved-report-select").value);
  if (!item || !window.confirm(`Delete "${item.label}"?`)) return;
  try {
    if (!await updateWorkspace(item, true)) return;
    get("saved-report-name").value = "";
    get("saved-report-status").textContent = "Report deleted.";
  } catch (error) { get("saved-report-status").textContent = error.message; }
});

document.getElementById("add-report-filter").addEventListener("click", () => {
  addFilterRow(get("report-filters"), reportSelectableFields());
});

document.getElementById("preview-query-plan").addEventListener("click", async () => {
  const plan = currentReportPlan();
  if (!plan || !reportSource) return;
  const sequence = ++commandRun;
  try {
    const result = await post("/report-explain", reportRequest(plan));
    if (sequence !== commandRun) return;
    showEstimatedReportPlan(result);
  } catch (error) { if (sequence === commandRun) get("report-status").textContent = error.message; }
});

function showEstimatedReportPlan(result) {
  const panel = get("report-plan-panel");
  get("report-plan-notes").replaceChildren(...(result.notes ?? []).map((note) => node("li", note)));
  get("report-plan-text").textContent = result.plan;
  panel.hidden = false;
}

const dashboardForm = document.getElementById("dashboard-form");
const glossaryForm = document.getElementById("glossary-form");

function dashboardSelection() {
  return [...dashboardForm.elements.reports.selectedOptions].map((option) => option.value);
}

function commonDashboardFields() {
  const selected = dashboardSelection();
  const tables = selected.map((id) => reportObjects.find((obj) => obj.name === workspaceItem(id)?.plan?.table));
  if (!tables.length || tables.some((obj) => !obj)) return [];
  return reportFields(tables[0]).filter((field) => tables.every((obj) =>
    reportFields(obj).some((candidate) => candidate.name === field.name)));
}

function fillDashboard() {
  const item = workspaceItem(dashboardForm.elements.saved.value);
  dashboardForm.elements.label.value = item?.label ?? "";
  for (const option of dashboardForm.elements.reports.options) option.selected = (item?.reports ?? []).includes(option.value);
  const filters = get("dashboard-filters");
  filters.replaceChildren();
  for (const filter of item?.filters ?? []) addFilterRow(filters, commonDashboardFields(), filter, 4);
}

dashboardForm.elements.saved.addEventListener("change", fillDashboard);
dashboardForm.addEventListener("change", () => {
  dashboardRun++;
  get("run-dashboard").disabled = false;
  dashboardResults = [];
  clearDashboardWidgets();
  get("download-dashboard").disabled = true;
  resetFinancialAnalysis();
});
document.getElementById("add-dashboard-filter").addEventListener("click", () => {
  const common = commonDashboardFields();
  if (!common.length) {
    get("dashboard-status").textContent = "Choose reports that share a column name to add a shared filter.";
    return;
  }
  addFilterRow(get("dashboard-filters"), common, {}, 4);
});

dashboardForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  try {
    const item = await updateWorkspace({
      id: dashboardForm.elements.saved.value, kind: "dashboard", label: dashboardForm.elements.label.value,
      reports: dashboardSelection(), filters: readFilterRows(get("dashboard-filters")),
    });
    if (!item) return;
    dashboardForm.elements.saved.value = item.id;
    get("dashboard-status").textContent = "Dashboard saved.";
  } catch (error) { get("dashboard-status").textContent = error.message; }
});

document.getElementById("delete-dashboard").addEventListener("click", async () => {
  const item = workspaceItem(dashboardForm.elements.saved.value);
  if (!item || !window.confirm(`Delete "${item.label}"?`)) return;
  try {
    if (!await updateWorkspace(item, true)) return;
    fillDashboard();
    get("dashboard-status").textContent = "Dashboard deleted.";
  } catch (error) { get("dashboard-status").textContent = error.message; }
});

document.getElementById("run-dashboard").addEventListener("click", async () => {
  const run = ++dashboardRun;
  const status = get("dashboard-status");
  const results = get("dashboard-results");
  const download = get("download-dashboard");
  const selected = dashboardSelection();
  const filters = readFilterRows(get("dashboard-filters"));
  const fields = commonDashboardFields();
  if (!reportSource) { status.textContent = "Reconnect the source to refresh the dashboard."; return; }
  if (!selected.length || selected.length > 8) { status.textContent = "Choose one to eight reports."; return; }
  if (filters.some((filter) => !fields.some((field) => field.name === filter.field))) {
    status.textContent = "Every shared filter needs a column available in all selected reports.";
    return;
  }
  const requests = selected.map((id) => {
    const item = workspaceItem(id);
    return { label: item.label, input: reportRequest({ ...item.plan, shared_filters: filters }) };
  });
  clearDashboardWidgets();
  resetFinancialAnalysis();
  get("run-dashboard").disabled = true;
  dashboardResults = [];
  download.disabled = true;
  status.textContent = "Loading dashboard components…";
  const enhanced = await loadDashboardLibraries();
  if (run !== dashboardRun) return;
  let failed = 0;
  for (const { label, input } of requests) {
    status.textContent = `Refreshing ${label}…`;
    const widget = node("div", undefined, "dashboard-widget");
    widget.append(node("h3", label));
    results.append(widget);
    try {
      const report = await post("/report", input);
      if (run !== dashboardRun) return;
      renderDashboardReport(widget, report, label, enhanced, input);
      dashboardResults.push({ ...report, title: label });
    } catch (error) {
      if (run !== dashboardRun) return;
      failed++;
      widget.append(node("p", error.message));
    }
  }
  status.textContent = `Refreshed ${dashboardResults.length} of ${selected.length} reports.` +
    (enhanced ? "" : " Using basic charts and tables because the interactive libraries could not load.");
  get("run-dashboard").disabled = false;
  download.disabled = failed > 0 || dashboardResults.length === 0;
  resetFinancialAnalysis(failed === 0 && dashboardResults.length > 0);
});

document.getElementById("download-dashboard").addEventListener("click", async () => {
  if (!dashboardResults.length) return;
  try {
    const response = await fetch("/dashboard-xlsx", {
      method: "POST", headers: { "Content-Type": "application/json", ...workspaceHeaders() },
      body: JSON.stringify({ reports: dashboardResults }),
    });
    if (!response.ok) throw new Error((await response.json()).error);
    const url = URL.createObjectURL(await response.blob());
    const link = node("a");
    link.href = url;
    link.download = "database-dashboard.xlsx";
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (error) { get("dashboard-status").textContent = error.message; }
});

glossaryForm.elements.saved.addEventListener("change", () => {
  const item = workspaceItem(glossaryForm.elements.saved.value);
  glossaryForm.elements.label.value = item?.label ?? "";
  glossaryForm.elements.definition.value = item?.definition ?? "";
  if (glossaryForm.elements.item_kind) glossaryForm.elements.item_kind.value = item?.kind === "rule" ? "rule" : "term";
  if (glossaryForm.elements.owner) glossaryForm.elements.owner.value = item?.owner ?? "";
  if (glossaryForm.elements.approval) glossaryForm.elements.approval.value = item?.approval ?? "draft";
  get("glossary-status").textContent = item?.used_by
    ? `Used by about ${item.used_by} related workspace items.`
    : "";
});

glossaryForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  try {
    const kind = glossaryForm.elements.item_kind?.value === "rule" ? "rule" : "term";
    const item = await updateWorkspace({
      id: glossaryForm.elements.saved.value, kind, label: glossaryForm.elements.label.value,
      definition: glossaryForm.elements.definition.value,
      owner: glossaryForm.elements.owner?.value || "",
      approval: glossaryForm.elements.approval?.value || "draft",
    });
    if (!item) return;
    glossaryForm.elements.saved.value = item.id;
    get("glossary-status").textContent = item.approval === "approved"
      ? `Approved ${item.kind === "rule" ? "business rule" : "definition"} saved for NL→SQL RAG.`
      : `${item.kind === "rule" ? "Business rule" : "Definition"} saved (${item.approval || "draft"}).`;
  } catch (error) { get("glossary-status").textContent = error.message; }
});

document.getElementById("delete-term").addEventListener("click", async () => {
  const item = workspaceItem(glossaryForm.elements.saved.value);
  if (!item || !window.confirm(`Delete "${item.label}"?`)) return;
  try {
    if (!await updateWorkspace(item, true)) return;
    glossaryForm.reset();
    get("glossary-status").textContent = "Definition deleted.";
  } catch (error) { get("glossary-status").textContent = error.message; }
});
