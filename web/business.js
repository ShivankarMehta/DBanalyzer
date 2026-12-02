const metricForm = document.getElementById("metric-form");

async function addRelationshipExplorer(host, object) {
  const explorer = node("div", undefined, "relationship-explorer");
  const result = node("div");
  explorer.append(node("h3", "Relationships"), result);
  host.append(explorer);
  const snapshot = schema.snapshot_id;
  if (!snapshot) {
    result.textContent = "Inspect the source to load relationships.";
    return;
  }
  result.textContent = "Loading relationships…";
  try {
    const joins = await getJSON("/report-joins?" + new URLSearchParams({ snapshot_id: snapshot, table: object.name }));
    if (!explorer.isConnected) return;
    result.replaceChildren();
    if (!joins.length) result.textContent = "This table has no declared relationships in the inspected schema.";
    for (const join of joins) {
      const row = node("div", undefined, "relationship-row");
      const target = schema.objects.find((item) => item.name === join.table);
      const name = node("button", join.table);
      name.type = "button";
      name.disabled = !target;
      name.addEventListener("click", () => showObject(target));
      const columns = join.pairs.map((pair) => object.name + "." + pair.from + " = " + join.table + "." + pair.to);
      const open = node("button", "Open report with join");
      open.type = "button";
      open.disabled = !reportSource;
      open.addEventListener("click", async () => {
        const status = get("report-status");
        if (schema.snapshot_id !== snapshot) return;
        selectWorkspaceTab(get("tab-reports"));
        try {
          const available = reportFields(object).map((field) => field.name);
          const keyColumns = join.pairs.map((pair) => pair.from).filter((name) => available.includes(name));
          const targetFields = target ? reportFields(target).map((field) => field.name) : [];
          const targetKeys = join.pairs.map((pair) => pair.to).filter((name) => targetFields.includes(name));
          const columns = [...new Set([...keyColumns, ...targetKeys.map((name) => "join:" + name), available[0]].filter(Boolean))].slice(0, 8);
          await applyReportPlan({ table: object.name, operation: "detail", chart: "table", join: join.id, columns });
          if (schema.snapshot_id === snapshot) {
            get("saved-report-select").value = "";
            get("saved-report-name").value = "";
            status.textContent = "Join loaded. Choose columns or run the report.";
          }
        } catch (error) {
          if (schema.snapshot_id === snapshot) status.textContent = error.message;
        }
      });
      const relationship = node("div", undefined, "relationship-detail");
      const title = node("div", undefined, "relationship-title");
      title.append(name, node("span", join.cardinality, "relationship-type"));
      relationship.append(title, node("code", columns.join(" and ")));
      row.append(relationship, open);
      result.append(row);
    }
  } catch (error) {
    result.textContent = error.message;
  }
}

function setBusinessSource(ready) {
  metricForm.reset();
  metricForm.hidden = !ready || !reportObjects.length;
  get("report-metric-panel").hidden = !ready || !reportSource;
  get("metric-status").textContent = "";
  populateOptions(metricForm.elements.table, reportObjects.map((item) => ({ value: item.name, label: item.name })));
  fillMetricFields();
}

function renderBusinessOptions(options) {
  populateOptions(metricForm.elements.saved, options, "New metric");
  populateOptions(get("report-metric"), options, "Choose a metric");
  get("report-metric-panel").hidden = !reportSource || options.length === 0;
}

function metricFields() {
  const table = reportObjects.find((item) => item.name === metricForm.elements.table.value);
  return table ? reportFields(table) : [];
}

function fillMetricFields() {
  const controls = metricForm.elements;
  populateOptions(controls.measure, numericReportFields(metricFields()).map((item) => ({ value: item.name, label: item.name })));
  get("metric-measure").hidden = controls.operation.value === "count";
  controls.measure.required = !get("metric-measure").hidden;
  get("metric-filters").replaceChildren();
}

function fillSavedMetric() {
  const controls = metricForm.elements;
  const item = workspaceItem(controls.saved.value);
  controls.label.value = item?.label ?? "";
  controls.definition.value = item?.definition ?? "";
  controls.table.value = item?.plan.table ?? controls.table.options[0]?.value ?? "";
  controls.operation.value = item?.plan.operation ?? "count";
  controls.unit.value = item?.plan.unit ?? "";
  fillMetricFields();
  if (item?.plan.measure) controls.measure.value = item.plan.measure;
  for (const filter of item?.plan.filters ?? []) addFilterRow(get("metric-filters"), metricFields(), filter);
}

metricForm.elements.saved.addEventListener("change", fillSavedMetric);
metricForm.elements.table.addEventListener("change", fillMetricFields);
metricForm.elements.operation.addEventListener("change", () => {
  get("metric-measure").hidden = metricForm.elements.operation.value === "count";
  metricForm.elements.measure.required = !get("metric-measure").hidden;
});
document.getElementById("add-metric-filter").addEventListener("click", () => {
  addFilterRow(get("metric-filters"), metricFields());
});
metricForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const controls = metricForm.elements;
  const status = get("metric-status");
  const catalog = workspaceCatalog;
  try {
    const metric = await updateWorkspace({
      id: controls.saved.value, kind: "metric", label: controls.label.value, definition: controls.definition.value,
      plan: { table: controls.table.value, operation: controls.operation.value, measure: controls.measure.value,
        unit: controls.unit.value, filters: readFilterRows(get("metric-filters")) },
    });
    if (!metric) return;
    controls.saved.value = metric.id;
    status.textContent = "Metric saved. Apply it in Reports or name it in an AI report request.";
  } catch (error) { if (catalog === workspaceCatalog) status.textContent = error.message; }
});
document.getElementById("delete-metric").addEventListener("click", async () => {
  const item = workspaceItem(metricForm.elements.saved.value);
  if (!item || !window.confirm('Delete "' + item.label + '"?')) return;
  const catalog = workspaceCatalog;
  try {
    if (!await updateWorkspace(item, true)) return;
    fillSavedMetric();
    get("metric-status").textContent = "Metric deleted.";
  } catch (error) { if (catalog === workspaceCatalog) get("metric-status").textContent = error.message; }
});

document.getElementById("use-report-metric").addEventListener("click", async () => {
  const item = workspaceItem(get("report-metric").value);
  if (!item) return;
  const catalog = reportCatalog;
  try {
    await applyReportPlan({ ...item.plan, chart: "table" });
    if (catalog !== reportCatalog) return;
    get("saved-report-select").value = "";
    get("saved-report-name").value = "";
    get("report-status").textContent = item.label + " applied. Choose a category and run the report.";
  } catch (error) { if (catalog === reportCatalog) get("report-status").textContent = error.message; }
});
