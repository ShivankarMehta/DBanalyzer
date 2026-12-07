(() => {
  const call = input => post("/developer-workflows", input);
  const picker = get("developer-environment");
  const panel = get("panel-developer");
  const status = get("developer-status");
  const draft = get("developer-draft");
  const review = get("developer-review");
  const rowForm = get("developer-row");
  const applyMigration = get("developer-apply-migration");
  const migrationStatus = get("developer-migration-status");
  let manifest;
  let migration;
  let statusRequest = 0;

  const table = (id, headers, rows) => {
    get(id).replaceChildren(rows.length ? reportResultTable({ headers, rows }) : node("p", "No records."));
  };
  async function showEnvironment() {
    const id = picker.value;
    const sequence = ++statusRequest;
    get("developer-active").hidden = !id;
    if (!id) return;
    const result = await call({ action: "status", id });
    if (sequence !== statusRequest || picker.value !== id) return;
    get("developer-replication").textContent =
      `${result.spec.name} · schema v${result.version} · checkpoint ${result.checkpoint} · ${result.pending} pending · ${result.lag_seconds}s lag · ${result.mismatched_records} unmatched row versions`;
    get("developer-review-migration").hidden = result.version >= 2;
    get("developer-due").hidden = result.version < 2;
    rowForm.elements.due.disabled = result.version < 2;
    table("developer-rows", ["ID", "Group", "Title", "Status", "Due date"],
      result.tasks.map(row => [row.id, row.project, row.title, row.status, row.due]));
    table("developer-events", ["Event", "Change", "Time", "Webhook attempts", "Delivered"],
      result.events.map(event => [event.id, event.action, new Date(event.created * 1000).toLocaleString(), event.attempts, event.delivered ? "Yes" : "—"]));
  }
  async function refresh(selected = picker.value) {
    const { environments } = await call({ action: "list" });
    picker.replaceChildren(new Option("Choose an environment", ""), ...environments.map(item =>
      new Option(`${item.spec.name} · ${item.id.slice(0, 8)}`, item.id)));
    picker.value = environments.some(item => item.id === selected) ? selected : "";
    await showEnvironment();
  }
  function perform(control, action, message) {
    control.addEventListener(control.tagName === "FORM" ? "submit" : "click", async event => {
      event.preventDefault();
      const button = control.tagName === "FORM" ? (event.submitter ?? control.querySelector('button[type="submit"]')) : control;
      if (button.disabled) return;
      button.disabled = true;
      status.textContent = "";
      try {
        await action(event);
        if (message) status.textContent = message;
      } catch (error) {
        status.textContent = error.message;
      } finally {
        button.disabled = false;
      }
    });
  }
  draft.addEventListener("input", () => { manifest = undefined; review.hidden = true; });
  perform(draft, async () => {
    const fields = draft.elements;
    const result = await call({ action: "draft", prompt: fields.prompt.value,
      spec: { name: fields.name.value, seed: Number(fields.seed.value), rows: Number(fields.rows.value) } });
    manifest = { action: "create", confirm: "CREATE", spec: result.spec };
    get("developer-manifest").textContent = result.schema + "\n" + result.api + "\n\n" + JSON.stringify(manifest, null, 2);
    review.hidden = false;
  });
  perform(get("developer-create"), async () => {
    if (manifest) await refresh((await call(manifest)).id);
  }, "Created the reviewed test environment.");
  get("developer-download").addEventListener("click", () => {
    if (!manifest) return;
    const url = URL.createObjectURL(new Blob([JSON.stringify(manifest, null, 2)], { type: "application/json" }));
    const link = node("a");
    link.href = url;
    link.download = "database-environment.json";
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  });
  perform(get("developer-mask"), async () => {
    const form = get("developer-mask");
    const tasks = JSON.parse(form.elements.records.value);
    await refresh((await call({ action: "mask", confirm: "CREATE", spec: { name: "Masked test data" }, tasks })).id);
    form.reset();
  }, "Created a masked test environment.");
  perform(get("developer-refresh"), () => refresh());
  picker.addEventListener("change", () => {
    migration = undefined;
    applyMigration.hidden = true;
    migrationStatus.textContent = "";
    void showEnvironment().catch(error => { status.textContent = error.message; });
  });
  perform(rowForm, async () => {
    const fields = rowForm.elements;
    await call({ action: fields.action.value, id: picker.value, confirm: "CHANGE", task: {
      id: Number(fields.id.value), project: Number(fields.project.value), title: fields.title.value,
      status: fields.status.value, due: fields.due.disabled ? "" : fields.due.value,
    } });
    await showEnvironment();
  }, "Test row change recorded.");
  perform(get("developer-review-migration"), async () => {
    const id = picker.value;
    const result = await call({ action: "review", id });
    if (picker.value !== id) return;
    migration = { action: "migrate", id, review: result.review, confirm: "APPLY" };
    migrationStatus.textContent = result.change;
    applyMigration.hidden = false;
  });
  perform(applyMigration, async () => {
    if (migration?.id !== picker.value) return;
    await call(migration);
    migration = undefined;
    applyMigration.hidden = true;
    migrationStatus.textContent = "Due dates are now available.";
    await showEnvironment();
  });
  perform(get("developer-backup"), async () => {
    const backup = await call({ action: "backup", id: picker.value });
    get("developer-restore").elements.id.value = backup.backup_id;
  }, "Backup created. Keep its ID to restore it later.");
  perform(get("developer-restore"), async () => {
    await refresh((await call({ action: "restore", confirm: "RESTORE", id: get("developer-restore").elements.id.value.trim() })).id);
  }, "Restored to a new environment.");
  perform(get("developer-lineage"), async event => {
    const form = get("developer-lineage");
    const lineageStatus = get("developer-lineage-status");
    if (!schema?.snapshot_id) throw new Error("Inspect a database before checking dependencies.");
    const snapshot = schema.snapshot_id;
    const result = await call({
      action: event.submitter?.value === "register" ? "register-dependency" : "lineage", snapshot_id: snapshot,
      table: form.elements.table.value.trim(), column: form.elements.column.value.trim(),
      app_name: form.elements.app_name.value.trim(), owner: form.elements.owner.value.trim(),
    });
    if (snapshot !== schema?.snapshot_id) return;
    table("developer-dependencies", ["Type", "Name", "Reason"], result.dependencies.map(item => [item.kind, item.name, item.detail]));
    lineageStatus.textContent = result.dependencies.length
      ? "Review these dependencies before changing the schema." : "No matching saved dependencies found.";
  });
  window.setInterval(() => {
    if (!panel.hidden && !document.hidden && picker.value) {
      void showEnvironment().catch(error => { status.textContent = error.message; });
    }
  }, 4000);
})();
