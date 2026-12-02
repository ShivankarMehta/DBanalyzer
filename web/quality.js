const qualityForm = document.getElementById("quality-form");
let qualityRun = 0;

function setQualitySource(ready) {
  qualityForm.reset();
  qualityForm.hidden = !ready || !reportObjects.length;
  populateOptions(qualityForm.elements.table, reportObjects.map((item) => ({ value: item.name, label: item.name })));
  get("run-quality").disabled = !reportSource;
  fillQualityFields();
  clearQualityResults();
}

function renderQualityOptions(options) {
  populateOptions(qualityForm.elements.saved, options, "New check");
}

function fillQualityFields(selected = []) {
  const controls = qualityForm.elements;
  const table = reportObjects.find((item) => item.name === controls.table.value);
  const fields = table ? reportFields(table).filter(({ type = "" }) => !type.endsWith("[]") && !/^(binary|geometry|geography)/i.test(type)) : [];
  const duplicate = controls.rule.value === "duplicate";
  controls.fields.multiple = duplicate;
  if (duplicate) controls.fields.size = 5;
  else controls.fields.removeAttribute("size");
  get("quality-fields-label").firstChild.textContent = duplicate ? "Key fields (up to eight) " : "Field ";
  get("quality-days").hidden = controls.rule.value !== "stale";
  get("quality-allowed").hidden = controls.rule.value !== "unexpected";
  populateOptions(controls.fields, fields.map((field) => ({ value: field.name, label: field.name })));
  if (selected.length) {
    for (const option of controls.fields.options) option.selected = selected.includes(option.value);
  } else if (!controls.fields.selectedOptions.length && controls.fields.options.length) {
    controls.fields.selectedIndex = 0;
  }
}

function clearQualityResults() {
  qualityRun++;
  get("quality-results").replaceChildren();
  get("run-quality").disabled = !reportSource;
  delete get("quality-status").dataset.state;
  get("quality-status").textContent = reportSource ? "Run a check to see failing records and a sample." : "Connect a source to run quality checks.";
}

function readQualityCheck() {
  const controls = qualityForm.elements;
  return { table: controls.table.value, rule: controls.rule.value,
    fields: [...controls.fields.selectedOptions].map((item) => item.value),
    days: controls.rule.value === "stale" ? Number(controls.days.value) : undefined,
    allowed: controls.rule.value === "unexpected" ? controls.allowed.value.split(/\r?\n/).map((value) => value.trim()).filter(Boolean) : undefined,
    value_type: controls.rule.value === "unexpected" ? controls.value_type.value : undefined,
  };
}

function fillSavedQuality() {
  const controls = qualityForm.elements;
  const item = workspaceItem(controls.saved.value);
  controls.label.value = item?.label ?? "";
  controls.table.value = item?.quality.table ?? controls.table.options[0]?.value ?? "";
  controls.rule.value = item?.quality.rule ?? "missing";
  controls.days.value = item?.quality.days ?? 30;
  controls.value_type.value = item?.quality.value_type ?? "text";
  controls.allowed.value = item?.quality.allowed?.join("\n") ?? "";
  fillQualityFields(item?.quality.fields);
}

qualityForm.elements.saved.addEventListener("change", fillSavedQuality);
for (const control of [qualityForm.elements.table, qualityForm.elements.rule]) {
  control.addEventListener("change", () => fillQualityFields());
}
qualityForm.addEventListener("input", clearQualityResults);
qualityForm.addEventListener("change", clearQualityResults);
qualityForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  if (!reportSource) return;
  const run = ++qualityRun;
  const status = get("quality-status");
  const button = get("run-quality");
  button.disabled = true;
  get("quality-results").replaceChildren();
  delete status.dataset.state;
  status.textContent = "Running read-only check…";
  try {
    const result = await post("/quality-check", { ...reportSource, snapshot_id: workspaceCatalog.snapshot_id, check: readQualityCheck() });
    if (run !== qualityRun) return;
    status.dataset.state = result.failing ? "warning" : "success";
    const recordLabel = result.failing === 1 ? " failing record." : " failing records.";
    const count = result.failing ? result.failing.toLocaleString() + recordLabel : "No failing records.";
    const sample = result.rows.length < result.failing ? " Showing " + result.rows.length + "." : "";
    status.textContent = count + sample + (result.cutoff ? " Cutoff " + result.cutoff + " (UTC)." : "");
    if (result.rows.length) get("quality-results").append(reportResultTable(result));
  } catch (error) {
    if (run === qualityRun) status.textContent = error.message;
  } finally {
    if (run === qualityRun) button.disabled = false;
  }
});

document.getElementById("save-quality").addEventListener("click", async () => {
  if (!qualityForm.reportValidity()) return;
  const controls = qualityForm.elements;
  const catalog = workspaceCatalog;
  try {
    const item = await updateWorkspace({ id: controls.saved.value, label: controls.label.value, kind: "quality", quality: readQualityCheck() });
    if (!item) return;
    controls.saved.value = item.id;
    get("quality-status").textContent = "Check saved.";
  } catch (error) { if (catalog === workspaceCatalog) get("quality-status").textContent = error.message; }
});
document.getElementById("delete-quality").addEventListener("click", async () => {
  const item = workspaceItem(qualityForm.elements.saved.value);
  if (!item || !window.confirm('Delete "' + item.label + '"?')) return;
  const catalog = workspaceCatalog;
  try {
    if (!await updateWorkspace(item, true)) return;
    fillSavedQuality();
    clearQualityResults();
    get("quality-status").textContent = "Check deleted.";
  } catch (error) { if (catalog === workspaceCatalog) get("quality-status").textContent = error.message; }
});
