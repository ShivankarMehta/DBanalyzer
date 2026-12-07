(() => {
  const call = input => post("/operations-center", input);
  const environment = get("ops-environment");
  const status = get("ops-status");
  const form = get("ops-migration");
  const policy = get("ops-policy");
  const approve = get("ops-approve");
  const secret = get("ops-token");
  let selectedReview;
  let refreshVersion = 0;

  function table(target, headers, rows) {
    target.replaceChildren(rows.length ? reportResultTable({ headers, rows }) : node("p", "No entries."));
  }
  const displayTime = value => new Date(value).toLocaleString();
  function showReview(entry) {
    selectedReview = entry.status === "ready" ? entry.id : undefined;
    approve.hidden = !selectedReview;
    const review = entry.review;
    const changes = node("details");
    changes.append(node("summary", "Compare schema before and after"), node("h4", "Before"),
      node("pre", (review.before_schema ?? []).join("\n")), node("h4", "After"),
      node("pre", (review.after_schema ?? []).join("\n")));
    if (review.deployed_schema?.length) {
      changes.append(node("h4", "Active database snapshot · tasks"), node("pre", review.deployed_schema.join("\n")));
    }
    const workload = node("div", undefined, "table-wrap");
    table(workload, ["Query", "Before plan", "After plan", "Before p95 batch avg. (ms)", "After p95 batch avg. (ms)", "Result"],
      (review.workload ?? []).map(row => [row.query, row.before.plan.join("\n"), row.after.plan.join("\n"),
        row.before.p95.toFixed(3), row.after.p95.toFixed(3), row.regression ? "Regression" : row.before.total === row.after.total ? "Counts match" : "Counts changed"]));
    const risks = node("ul");
    risks.replaceChildren(...review.risks.map(item => node("li", item)));
    get("ops-review").replaceChildren(node("p", [entry.commit, review.git_file, entry.status].filter(Boolean).join(" · ")), risks, changes, workload);
  }
  function renderOverview(data) {
    const metrics = [["Test row storage estimate", data.storage_bytes + " bytes"], ["Backup payloads", data.backup_bytes + " bytes"],
      ["Latest source size", data.source_bytes == null ? "Unavailable" : data.source_bytes + " bytes"],
      ["Latest connection sample", data.connection_samples ?? "Unavailable"], ["Cloud model attempts this month", data.provider_attempts],
      ["Estimated model spend", data.call_cents ? data.estimated_cents + " cents" : "No rate configured"], ["Idle test environments", data.idle_environments]];
    get("ops-capacity").replaceChildren(...metrics.flatMap(([label, value]) => [node("dt", label), node("dd", String(value))]));
    for (const name of ["team", "max_bytes", "budget_cents", "call_cents"]) policy.elements[name].value = data[name];
    get("ops-alerts").replaceChildren(...data.alerts.map(item => node("li", `${data.team} · ${item}`)));
    table(get("ops-growth"), ["Sample day", "Test row bytes", "Backup bytes"], data.growth.map(item => [item.day,item.storage,item.backups]));
    table(get("ops-timeline"), ["Time", "Event", "Details", "Assigned team"], data.timeline.map(event =>
      [displayTime(event.when), event.kind, event.detail, event.team]));
    const history = get("ops-history");
    table(history, ["Git revision", "Time", "Status", "Review"], data.history.map(entry => [entry.commit, displayTime(entry.when), entry.status, ""]));
    const rows = history.querySelectorAll("tbody tr");
    for (const [index, row] of rows.entries()) {
      const button = node("button", "Open review");
      button.type = "button";
      button.addEventListener("click", () => showReview(data.history[index]));
      row.lastElementChild.replaceChildren(button);
    }
    get("ops-services").replaceChildren(...data.services.map(service => {
      const row = node("li");
      const actions = node("div", undefined, "report-actions");
      const rotate = node("button", "Rotate");
      const revoke = node("button", "Revoke");
      rotate.type = revoke.type = "button";
      rotate.disabled = !service.available;
      revoke.disabled = service.expires === 0;
      const active = service.available && service.expires * 1000 > Date.now();
      row.append(node("strong", `${service.name} · ${service.application}`), node("p", active
        ? `Expires ${displayTime(service.expires * 1000)} · last changed ${displayTime(service.rotated * 1000)}`
        : "Credential is inactive."));
      for (const [button, action] of [[rotate, "rotate"], [revoke, "revoke"]]) {
        button.addEventListener("click", () => {
          if (!window.confirm(`${button.textContent} access for ${service.application}? Its current token will stop working.`)) return;
          void perform(button, async () => {
            await updateCredential({ action, id: service.id, confirm: action.toUpperCase() });
          });
        });
      }
      actions.append(rotate,revoke);
      row.append(actions);
      return row;
    }));
  }
  async function loadOverview() {
    const run = ++refreshVersion;
    const [data, labs] = await Promise.all([
      call({ action: "overview", snapshot_id: schema?.snapshot_id }),
      post("/developer-workflows", { action: "list" }),
    ]);
    if (run !== refreshVersion) return;
    const previous = environment.value;
    environment.replaceChildren(new Option("Choose an environment", ""), ...labs.environments.map(lab =>
      new Option(`${lab.spec.name} · ${lab.id.slice(0,8)}`,lab.id)));
    environment.value = labs.environments.some(lab => lab.id === previous) ? previous : "";
    renderOverview(data);
  }
  async function perform(button, action) {
    if (button.disabled) return;
    button.disabled = true;
    status.textContent = "";
    try { await action(); }
    catch (error) { status.textContent = error.message; }
    finally { button.disabled = false; }
  }
  function submit(target, action) {
    target.addEventListener("submit", event => {
      event.preventDefault();
      void perform(event.submitter ?? target.querySelector('button[type="submit"]'), action);
    });
  }
  async function updateCredential(input) {
    secret.hidden = true;
    secret.textContent = "";
    const result = await call(input);
    if (result.token) {
      secret.textContent = "Copy this token now. It is shown once.\n" + result.token + "\n\nGET /developer-service/rows\nAuthorization: Bearer <token>";
      secret.hidden = false;
    }
    await loadOverview();
  }
  const refresh = get("ops-refresh");
  refresh.addEventListener("click", () => void perform(refresh, loadOverview));
  get("tab-operations").addEventListener("click", () => void perform(refresh, loadOverview));
  form.addEventListener("input", () => { selectedReview = undefined; approve.hidden = true; });
  submit(form, async () => {
    if (!environment.value) throw new Error("Choose a disposable environment.");
    if (form.elements.include_snapshot.checked && !schema?.snapshot_id) throw new Error("Inspect the database before including its schema.");
    showReview(await call({ action: "review", environment: environment.value, commit: form.elements.commit.value,
      migration: form.elements.migration.value, git_file: form.elements.git_file.value,
      snapshot_id: form.elements.include_snapshot.checked ? schema.snapshot_id : undefined }));
    await loadOverview();
  });
  approve.addEventListener("click", () => void perform(approve, async () => {
    if (!selectedReview) return;
    const result = await call({ action: "approve", id: selectedReview, confirm: "APPROVE" });
    selectedReview = undefined;
    approve.hidden = true;
    status.textContent = result.message;
    await loadOverview();
  }));
  submit(policy, async () => renderOverview(await call({ action: "policy", snapshot_id: schema?.snapshot_id,
    team: policy.elements.team.value, max_bytes: Number(policy.elements.max_bytes.value),
    budget_cents: Number(policy.elements.budget_cents.value), call_cents: Number(policy.elements.call_cents.value) })));
  const credentials = get("ops-credential");
  submit(credentials, async () => {
    if (!environment.value) throw new Error("Choose a disposable environment.");
    await updateCredential({ action: "issue", confirm: "ISSUE", environment: environment.value, ...Object.fromEntries(new FormData(credentials)) });
  });
})();
