const financialForm = document.getElementById("financial-draft-form");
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
  financialForm.reset();
  financialForm.querySelector("button").disabled = false;
  get("financial-draft-review").replaceChildren();
  get("financial-draft-status").textContent = "";
  get("save-financial-dashboard").hidden = true;
  resetFinancialAnalysis();
}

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
    if (run === financialDraftRun) button.disabled = false;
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
    status.textContent = "Dashboard saved. Select Refresh dashboard to run the reports.";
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
    status.textContent = `Analyzed ${result.evidence.length} reports. Figures above are calculated from the returned results.`;
  } catch (error) {
    if (run === financialRun) status.textContent = error.message;
  } finally {
    if (run === financialRun) button.disabled = false;
  }
});
