const financialForm = document.getElementById("financial-draft-form");
const financialComponents = document.getElementById("financial-component-form");
const financialTemplates = {
  overview: [["Total amount", "sum", "lollipop"], ["Average amount", "avg", "dot"], ["Transaction count", "count", "column"]],
  trend: [["Total amount over time", "sum", "step"], ["Transaction count over time", "count", "line"]],
  range: [["Minimum amount", "min", "dot"], ["Average amount", "avg", "column"], ["Maximum amount", "max", "lollipop"]],
  cashflow: [["Cash inflows", "sum", "column", "gt"], ["Cash outflows (negative)", "sum", "column", "lt"], ["Net cash movement", "sum", "step"]],
};
let financialDraft;
let financialSource;
let financialRun = 0;
let financialDraftRun = 0;

function resetFinancialAnalysis(ready = false) {
  financialRun++;
  get("financial-result-panel").hidden = !ready;
  get("explain-financial-dashboard").disabled = false;
  get("financial-explanation-status").textContent = "";
  get("financial-explanation").hidden = true;
  get("financial-explanation").textContent = "";
  get("financial-evidence").replaceChildren();
}

function setFinancialSource(catalog) {
  financialSource = catalog;
  financialDraftRun++;
  financialDraft = undefined;
  get("financial-dashboard-builder").hidden = !catalog.source_id || catalog.objects.length === 0;
  get("financial-source-status").textContent = "";
  financialForm.reset();
  financialForm.querySelector("button").disabled = false;
  financialComponents.reset();
  get("financial-cashflow-hint").hidden = true;
  populateOptions(financialComponents.elements.table, catalog.objects.filter(object => numericReportFields(reportFields(object)).length)
    .map(object => ({ value: object.name, label: object.name })), "Choose a table");
  updateFinancialFields();
  get("financial-draft-review").replaceChildren();
  get("financial-draft-status").textContent = "";
  get("save-financial-dashboard").hidden = true;
  resetFinancialAnalysis();
}

function updateFinancialFields() {
  const form = financialComponents.elements;
  const object = financialSource?.objects.find(item => item.name === form.table.value);
  const fields = object ? reportFields(object) : [];
  const options = items => items.map(({ name }) => ({ value: name, label: name }));
  populateOptions(form.group, options(fields), "Choose a group or period");
  populateOptions(form.measure, options(numericReportFields(fields)), "Choose an amount column");
  financialComponents.querySelector("button").disabled = !fields.length;
}

financialComponents.elements.table.addEventListener("change", updateFinancialFields);
financialComponents.elements.template.addEventListener("change", event => {
  get("financial-cashflow-hint").hidden = event.target.value !== "cashflow";
});

financialComponents.addEventListener("submit", async event => {
  event.preventDefault();
  const source = reportSource;
  const catalog = financialSource;
  const form = financialComponents.elements;
  const template = financialTemplates[form.template.value];
  if (!source || !catalog?.snapshot_id || !template) return;
  const run = ++financialDraftRun;
  const button = financialComponents.querySelector("button");
  const status = get("financial-draft-status");
  const review = get("financial-draft-review");
  const save = get("save-financial-dashboard");
  const title = form.title.value.trim();
  if (!title) { status.textContent = "Enter a dashboard name."; return; }
  financialDraft = undefined;
  save.hidden = true;
  review.replaceChildren();
  button.disabled = true;
  status.textContent = "Generating components from the selected columns…";
  const timeSeries = ["trend", "cashflow"].includes(form.template.value);
  const widgets = template.map(([label, operation, chart, operator]) => ({ label, plan: {
    table: form.table.value, group: form.group.value, operation, chart,
    order: timeSeries ? "category" : "value",
    ...(operation === "count" ? {} : { measure: form.measure.value, unit: form.unit.value.trim() }),
    ...(operator ? { filters: [{ field: form.measure.value, type: "number", operator, value: "0" }] } : {}),
  } }));
  try {
    const reports = await Promise.all(widgets.map(({ plan }) => post("/report", { ...source, snapshot_id: catalog.snapshot_id, ...plan })));
    if (run !== financialDraftRun) return;
    const grid = node("div", undefined, "dashboard-grid");
    reports.forEach((report, index) => {
      const { label, plan } = widgets[index];
      const card = node("article", undefined, "dashboard-widget");
      card.append(node("h4", label));
      renderDashboardReport(card, report, label, false, { ...source, snapshot_id: catalog.snapshot_id, ...plan });
      grid.append(card);
    });
    review.append(node("h4", title), grid);
    financialDraft = { title, widgets };
    save.hidden = false;
    status.textContent = `Generated ${widgets.length} components. Review the source queries and units before saving.`;
  } catch (error) {
    if (run === financialDraftRun) status.textContent = error.message;
  } finally {
    if (financialSource === catalog) button.disabled = !form.table.value;
  }
});

document.getElementById("open-financial-demo").addEventListener("click", async event => {
  const button = event.currentTarget;
  button.disabled = true;
  try {
    const source = { engine: "demo-postgresql", config: {} };
    const catalog = await post("/inspect", source);
    applySchema(catalog, source);
    const form = financialComponents.elements;
    form.table.value = "invoices";
    updateFinancialFields();
    form.group.value = "billing_month";
    form.measure.value = "amount_cents";
    form.unit.value = "cents";
    form.template.value = "trend";
    form.title.value = "Demo invoice trends";
    financialComponents.requestSubmit();
    form.title.focus();
  } catch (error) {
    get("financial-source-status").textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

financialForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const catalog = financialSource;
  if (!catalog?.snapshot_id) return;
  const run = ++financialDraftRun;
  const button = financialForm.querySelector("button");
  const status = get("financial-draft-status");
  const review = get("financial-draft-review");
  financialDraft = undefined;
  review.replaceChildren();
  get("save-financial-dashboard").hidden = true;
  button.disabled = true;
  status.textContent = "Drafting financial reports from schema metadata…";
  try {
    const result = await post("/financial-dashboard-draft", {
      snapshot_id: catalog.snapshot_id,
      goal: financialForm.elements.goal.value,
    });
    if (run !== financialDraftRun) return;
    if (result.clarification) {
      status.textContent = result.clarification;
      return;
    }
    financialDraft = result;
    review.append(node("h3", result.title));
    for (const widget of result.widgets) {
      const command = node("div", undefined, "feature-block");
      command.append(node("h4", widget.label));
      command.append(node("pre", (widget.sql ?? widget.mongosh) + (widget.parameters?.length
        ? `\n\nParameters in order\n${JSON.stringify(widget.parameters)}` : "")));
      review.append(command);
    }
    get("save-financial-dashboard").hidden = false;
    status.textContent = `Review ${result.widgets.length} proposed reports, their source fields, and units before saving.`;
    if (result.used_objects?.length) {
      status.append(node("small", `Schema consulted: ${result.used_objects.join(", ")}`, "schema-used"));
    }
  } catch (error) {
    if (run === financialDraftRun) status.textContent = error.message;
  } finally {
    if (financialSource === catalog) button.disabled = false;
  }
});

document.getElementById("save-financial-dashboard").addEventListener("click", async (event) => {
  const catalog = financialSource;
  const draft = financialDraft;
  const button = event.currentTarget;
  if (!catalog?.snapshot_id || !draft) return;
  const run = financialDraftRun;
  const status = get("financial-draft-status");
  button.disabled = true;
  try {
    const saved = await post("/financial-dashboard-save", { snapshot_id: catalog.snapshot_id, draft });
    await refreshWorkspace(catalog);
    if (run !== financialDraftRun) return;
    const select = get("dashboard-form").elements.saved;
    select.value = saved.id;
    select.dispatchEvent(new Event("change", { bubbles: true }));
    financialDraft = undefined;
    button.hidden = true;
    status.textContent = "Dashboard saved.";
    selectWorkspaceTab(get("tab-dashboards"));
    get("dashboard-status").textContent = "Dashboard saved. Select Refresh dashboard to run the reports.";
  } catch (error) {
    if (run === financialDraftRun) status.textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

document.getElementById("explain-financial-dashboard").addEventListener("click", async (event) => {
  const button = event.currentTarget;
  const run = ++financialRun;
  const status = get("financial-explanation-status");
  const output = get("financial-explanation");
  button.disabled = true;
  status.textContent = "Summarizing the refreshed dashboard…";
  try {
    const result = await post("/financial-dashboard-explain", {
      reports: dashboardResults,
      include_labels: get("financial-include-labels").checked,
    });
    if (run !== financialRun) return;
    get("financial-evidence").replaceChildren(healthTable(
      ["Report", "Rows", "Total of returned buckets", "Lowest bucket", "Highest bucket", "Coverage"],
      result.evidence.map((item) => [item.report, item.returned_rows, item.total_of_returned_buckets ?? "—",
        item.min_bucket ?? "—", item.max_bucket ?? "—", item.results_truncated ? "Limited results" : "Returned results"]),
    ));
    output.textContent = result.answer;
    output.hidden = false;
    if (window.AnalyzerUI?.attachTrust) {
      const trustHost = node("div");
      window.AnalyzerUI.attachTrust(node, trustHost, {
        evidence: { limited: result.evidence.some((item) => item.results_truncated) },
        lines: [
          `Analyzed ${result.evidence.length} refreshed dashboard reports.`,
          "Figures in the evidence table are calculated from returned buckets; prose below is model-generated.",
        ],
        open: true,
      });
      output.before(trustHost);
    }
    status.textContent = `Analyzed ${result.evidence.length} reports. Figures above are calculated from the returned results.`;
  } catch (error) {
    if (run === financialRun) status.textContent = error.message;
  } finally {
    if (run === financialRun) button.disabled = false;
  }
});
