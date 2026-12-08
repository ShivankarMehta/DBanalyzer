const refreshTransferHistory = (() => {
  const panel = get("panel-transfer");
  const form = get("transfer-form");
  const endpoints = ["source", "destination"].map(side => get("transfer-" + side));
  const options = get("transfer-options");
  const mappings = get("transfer-mappings");
  const modes = get("transfer-mode");
  const cutoff = get("transfer-cutoff");
  const status = get("transfer-status");
  const preview = get("transfer-preview");
  const start = get("transfer-start");
  const list = get("transfer-list");
  const add = get("transfer-add");
  const submit = get("transfer-preview-button");
  const history = get("transfer-history");
  const historyStatus = get("transfer-history-status");
  const refresh = get("transfer-refresh");
  const activeSource = get("transfer-use-source");
  const engineSelect = get("transfer-engine");
  const number = new Intl.NumberFormat();
  const date = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
  const transferEngines = new Set(["mysql", "mariadb", "postgresql", "sqlserver"]);
  const defaultPorts = { mysql: "3306", postgresql: "5432", sqlserver: "1433" };
  let catalog;
  let reviewed;
  let busy = false;
  let revision = 0;
  let timer;
  let loadingHistory = false;
  let refreshQueued = false;
  let hasRunning = false;
  let retryTables = [];

  for (const fields of endpoints) {
    fields.append(get("transfer-endpoint-fields").content.cloneNode(true));
  }

  function selectedEngine() {
    return engineSelect.value || "mysql";
  }

  function syncEngineFields() {
    const engine = selectedEngine();
    const needsSchema = engine === "postgresql" || engine === "sqlserver";
    for (const fields of endpoints) {
      for (const row of fields.querySelectorAll(".transfer-schema-field")) {
        row.hidden = !needsSchema;
        const input = row.querySelector("input");
        if (input) {
          input.required = needsSchema;
          if (!input.value) input.value = engine === "sqlserver" ? "dbo" : "public";
        }
      }
      const port = fields.querySelector('[name="port"]');
      if (port && (!port.dataset.touched || ["3306", "5432", "1433"].includes(port.value))) {
        port.value = defaultPorts[engine] || "3306";
      }
    }
  }

  function endpoint(fields) {
    return Object.fromEntries([...fields.elements].map(input => [
      input.name, input.type === "checkbox" ? input.checked : input.value,
    ]));
  }

  function connections() {
    return { engine: selectedEngine(), source: endpoint(endpoints[0]), destination: endpoint(endpoints[1]) };
  }

  function updateButtons() {
    list.disabled = busy;
    submit.disabled = busy || !mappings.children.length;
    add.disabled = busy || mappings.children.length >= 30;
    start.disabled = busy || hasRunning || !reviewed;
    const engine = reportSource?.engine === "mariadb" ? "mysql" : reportSource?.engine;
    activeSource.disabled = busy || !transferEngines.has(engine);
  }

  function invalidatePreview(message = "Preview the current mappings before starting.") {
    revision++;
    reviewed = null;
    preview.textContent = message;
    updateButtons();
  }

  function clearCatalog() {
    catalog = null;
    mappings.replaceChildren();
    options.disabled = true;
    invalidatePreview("Load both databases and choose table mappings to preview the copy.");
  }

  function fillChoice(select, values, label, previous = "") {
    select.replaceChildren(new Option(label, ""), ...values.map(value => new Option(value, value)));
    if (values.includes(previous)) select.value = previous;
  }

  function addMapping(mapping) {
    const row = node("div", undefined, "transfer-mapping");
    const source = node("select");
    const destination = node("select");
    const timestamp = node("select");
    for (const input of [source, destination, timestamp]) input.required = true;
    source.name = "source-table";
    destination.name = "destination-table";
    timestamp.name = "timestamp";
    const label = (text, input) => {
      const result = node("label", text);
      result.append(input);
      return result;
    };
    const timeLabel = label("Source timestamp", timestamp);
    const setIncremental = () => {
      timeLabel.hidden = modes.value !== "incremental";
      timestamp.disabled = timeLabel.hidden;
    };
    fillChoice(source, catalog.source, "Select source table");
    fillChoice(destination, catalog.destination, "Select destination table");
    fillChoice(timestamp, [], "Select timestamp");
    const remove = node("button", "Remove");
    remove.type = "button";
    remove.addEventListener("click", () => {
      row.remove();
      invalidatePreview();
      add.focus();
    });
    source.addEventListener("change", () => {
      if (!destination.value && catalog.destination.includes(source.value)) destination.value = source.value;
      fillChoice(timestamp, Object.hasOwn(catalog.timestamps, source.value) ? catalog.timestamps[source.value] : [], "Select timestamp");
    });
    row.append(label("Source table", source), label("Destination table", destination), timeLabel, remove);
    mappings.append(row);
    setIncremental();
    if (mapping) {
      source.value = mapping.source;
      source.dispatchEvent(new Event("change"));
      destination.value = mapping.destination;
      timestamp.value = mapping.timestamp ?? "";
    }
    updateButtons();
    return source;
  }

  function updateCopyMode() {
    const incremental = modes.value === "incremental";
    get("transfer-cutoff-label").hidden = !incremental;
    cutoff.required = incremental;
    for (const field of mappings.querySelectorAll('[name="timestamp"]')) {
      field.disabled = !incremental;
      field.parentElement.hidden = !incremental;
    }
  }

  function makeTable(headers, rows, label) {
    const wrap = node("div", undefined, "table-wrap transfer-table");
    wrap.tabIndex = 0;
    wrap.setAttribute("role", "region");
    wrap.setAttribute("aria-label", label);
    const table = node("table");
    const header = table.createTHead().insertRow();
    for (const name of headers) {
      const heading = node("th", name);
      heading.scope = "col";
      header.append(heading);
    }
    const body = table.createTBody();
    for (const values of rows) {
      const row = body.insertRow();
      for (const value of values) row.append(node("td", value ?? "NULL"));
    }
    wrap.append(table);
    return wrap;
  }

  function renderPreview(result) {
    const preface = node("p", "Showing up to five matching source rows per table. Sample cells may be shortened.");
    preview.replaceChildren(preface);
    for (const table of result.tables) {
      const item = node("div", undefined, "transfer-preview-item");
      const name = table.source + " → " + table.destination;
      item.append(node("h4", name));
      if (table.error) {
        item.append(node("p", table.error));
      } else {
        item.append(node("p", "Schema match. Primary key: " + table.key.join(", ") + "."));
        if (table.rows.length) item.append(makeTable(table.columns, table.rows, "Sample rows for " + name));
        else item.append(node("p", "No source rows match this copy."));
      }
      preview.append(item);
    }
  }

  async function loadHistory() {
    if (loadingHistory) {
      refreshQueued = true;
      return;
    }
    clearTimeout(timer);
    loadingHistory = true;
    refresh.disabled = true;
    try {
      const runs = await getJSON("/transfer-runs");
      hasRunning = runs.some(run => run.status === "running");
      historyStatus.textContent = hasRunning
        ? "A transfer is running. Progress refreshes automatically."
        : runs.length ? "Showing up to 50 recent runs." : "No transfers have been started in this workspace.";
      history.replaceChildren(...runs.map(run => {
        const item = node("article", undefined, "transfer-run");
        const title = run.source + " → " + run.destination;
        item.append(node("h4", title));
        const time = date.format(new Date(run.started));
        const range = run.since ? "Changed since " + date.format(new Date(run.since)) : "Full copy";
        item.append(node("p", time + " · " + range + " · " + run.status));
        if (run.error) item.append(node("p", run.error));
        const formatCount = value => value == null ? "—" : number.format(value);
        const rows = run.tables.map(table => [
          table.source, table.destination, table.status,
          formatCount(table.source_rows), formatCount(table.destination_rows), number.format(table.copied), number.format(table.skipped),
          formatCount(table.mismatches), [table.error, table.verification_error].filter(Boolean).join(" ") || "—",
        ]);
        item.append(makeTable(["Source table", "Destination table", "Status", "Source selected", "Destination total",
          "Copied", "Skipped", "Missing or different", "Details"], rows, "Transfer " + title + ", " + time));
        if (run.tables.some(table => table.source_rows != null)) {
          item.append(node("p", "Source selected applies the original cutoff. Destination total includes existing rows. Verification compares transferred keys and values after each committed batch."));
        }
        const failed = run.tables.filter(table => ["failed", "interrupted", "not started"].includes(table.status));
        if (failed.length && run.retry_source && run.retry_destination) {
          const retry = node("button", "Retry incomplete tables");
          retry.type = "button";
          retry.addEventListener("click", () => prepareRetry(run, failed));
          item.append(retry);
        }
        return item;
      }));
    } catch (error) {
      historyStatus.textContent = error.message;
    } finally {
      loadingHistory = false;
      refresh.disabled = false;
      updateButtons();
      if (refreshQueued || (hasRunning && !panel.hidden)) {
        timer = setTimeout(loadHistory, refreshQueued ? 0 : 1500);
      }
      refreshQueued = false;
    }
  }

  function setBusy(value) {
    busy = value;
    updateButtons();
  }

  function prepareRetry(run, tables) {
    if (busy || hasRunning) {
      historyStatus.textContent = "Wait for the current transfer to finish before preparing a retry.";
      return;
    }
    const configs = [run.retry_source, run.retry_destination];
    for (const [index, fields] of endpoints.entries()) {
      const config = configs[index];
      for (const input of fields.elements) {
        if (input.type === "checkbox") input.checked = config[input.name] !== false;
        else input.value = config[input.name] || (input.name === "port" ? "3306" : "");
      }
    }
    clearCatalog();
    retryTables = tables;
    modes.value = run.since ? "incremental" : "full";
    cutoff.value = run.since ? new Date(run.since).toISOString().replace(/Z$/, "") : "";
    updateCopyMode();
    status.textContent = "Enter both passwords and load the database tables. Review a fresh preview before starting the retry.";
    endpoints[0].querySelector('[name="password"]').focus();
  }

  activeSource.addEventListener("click", () => {
    const engine = reportSource?.engine === "mariadb" ? "mysql" : reportSource?.engine;
    if (!transferEngines.has(engine)) return;
    engineSelect.value = engine;
    syncEngineFields();
    const config = reportSource.config;
    for (const input of endpoints[0].elements) {
      if (input.type === "checkbox") input.checked = config[input.name] !== false;
      else input.value = config[input.name] || (input.name === "port" ? defaultPorts[engine] : "");
    }
    retryTables = [];
    clearCatalog();
    status.textContent = "Source filled from the current " + (engine === "postgresql" ? "PostgreSQL" : engine === "sqlserver" ? "SQL Server" : "MySQL") + " connection.";
  });
  engineSelect.addEventListener("change", () => {
    syncEngineFields();
    clearCatalog();
    status.textContent = "";
  });
  for (const fields of endpoints) {
    fields.querySelector('[name="port"]')?.addEventListener("input", (event) => {
      event.currentTarget.dataset.touched = "1";
    });
  }
  syncEngineFields();
  document.addEventListener("database-schema-ready", updateButtons);
  refresh.addEventListener("click", loadHistory);
  add.addEventListener("click", () => {
    if (!catalog || mappings.children.length >= 30) return;
    const source = addMapping();
    invalidatePreview();
    source.focus();
  });
  form.addEventListener("input", event => {
    if (endpoints.some(fields => fields.contains(event.target))) clearCatalog();
    else invalidatePreview();
    if (event.target === modes) updateCopyMode();
    status.textContent = "";
  });

  list.addEventListener("click", async () => {
    for (const field of endpoints.flatMap(fields => [...fields.elements])) {
      if (!field.reportValidity()) return;
    }
    const marker = revision;
    setBusy(true);
    status.textContent = "Loading tables…";
    try {
      const tables = await post("/transfer-tables", connections());
      if (marker !== revision) return;
      catalog = tables;
      mappings.replaceChildren();
      options.disabled = !catalog.source.length || !catalog.destination.length;
      invalidatePreview();
      if (!options.disabled) {
        const retry = retryTables;
        retryTables = [];
        if (retry.length) retry.forEach(addMapping);
        else addMapping();
        updateCopyMode();
      }
      status.textContent = options.disabled
        ? "Both databases need at least one transferable table with a primary key."
        : "Select the source and destination tables to copy.";
    } catch (error) {
      if (marker === revision) status.textContent = error.message;
    } finally {
      setBusy(false);
    }
  });

  form.addEventListener("submit", async event => {
    event.preventDefault();
    if (busy || !catalog || !mappings.children.length) return;
    const incremental = modes.value === "incremental";
    const since = incremental ? new Date(cutoff.value + "Z") : null;
    if (since && !Number.isFinite(since.getTime())) {
      status.textContent = "Enter a valid UTC cutoff.";
      return;
    }
    const request = {
      ...connections(),
      since: since ? since.toISOString() : "",
      tables: [...mappings.children].map(row => ({
        source: row.querySelector('[name="source-table"]').value,
        destination: row.querySelector('[name="destination-table"]').value,
        timestamp: incremental ? row.querySelector('[name="timestamp"]').value : "",
      })),
    };
    invalidatePreview("Checking schemas and loading samples…");
    const marker = revision;
    setBusy(true);
    status.textContent = "";
    try {
      const result = await post("/transfer-preview", request);
      if (marker !== revision) return;
      renderPreview(result);
      if (result.preview) reviewed = { ...request, preview: result.preview };
      status.textContent = reviewed
        ? "Review the sample, then confirm to start writing to the destination."
        : "Fix the listed mapping issues and generate a new preview.";
    } catch (error) {
      if (marker !== revision) return;
      preview.textContent = "No preview is available.";
      status.textContent = error.message;
    } finally {
      setBusy(false);
    }
  });

  start.addEventListener("click", async () => {
    if (!reviewed || busy || hasRunning) return;
    const approved = reviewed;
    reviewed = null;
    setBusy(true);
    status.textContent = "Starting transfer…";
    try {
      await post("/transfer-runs", approved);
      hasRunning = true;
      status.textContent = "Transfer started. Follow the progress below.";
      await loadHistory();
    } catch (error) {
      status.textContent = error.message;
      await loadHistory();
    } finally {
      setBusy(false);
    }
  });

  updateButtons();
  return loadHistory;
})();
