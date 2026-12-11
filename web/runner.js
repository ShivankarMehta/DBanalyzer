(() => {
  const form = get("runner-form");
  const targets = get("runner-targets");
  const groupPicker = get("runner-groups");
  const status = get("runner-status");
  const apply = get("runner-apply");
  const add = get("runner-add");
  const scope = get("runner-scope");
  const editor = get("runner-sql");
  const history = get("runner-history");
  const exportResults = get("runner-export");
  const objectFilter = get("runner-object-filter");
  const objectList = get("runner-objects");
  const objectSelect = get("runner-object-select");
  const objectInspect = get("runner-object-inspect");
  const groups = new Map();
  const groupStorage = workspaceStorageKey("analyzer-runner-groups");
  let reviewed;
  let latestOutcomes;
  let selectedObject;
  const resultsHost = get("runner-results");
  const resultFilter = get("runner-result-filter");
  const scriptTabs = get("runner-script-tabs");
  const closeScript = get("runner-close-script");
  const scripts = [];
  let activeScript;
  let scriptNumber = 0;
  const lineNumbers = get("runner-line-numbers");
  const parameters = get("runner-parameters");

  function updateLineNumbers() {
    const count = editor.value.split("\n").length;
    lineNumbers.textContent = Array.from({ length: count }, (_, i) => i + 1).join("\n");
    lineNumbers.scrollTop = editor.scrollTop;
  }

  function setSQL(text) {
    editor.value = text;
    updateLineNumbers();
  }

  function replaceSQL(text) {
    if (activeScript?.draft) return addScript(text);
    setSQL(text);
  }

  editor.addEventListener("input", updateLineNumbers);
  editor.addEventListener("scroll", () => { lineNumbers.scrollTop = editor.scrollTop; });

  function addScript(text = "", name = "", draft) {
    if (scripts.length >= 12) {
      get("runner-script-status").textContent = "Close a SQL tab before opening another. This workbench supports up to 12 tabs.";
      return false;
    }
    const id = ++scriptNumber;
    const script = { id, name: name || "Query " + id, text, draft, nodes: [], filter: "", status: "Run a query or inspect an object to see results." };
    scripts.push(script);
    switchScript(script);
    return true;
  }

  function switchScript(script) {
    if (activeScript) {
      activeScript.text = editor.value;
      activeScript.nodes = [...resultsHost.childNodes];
      activeScript.outcomes = latestOutcomes;
      activeScript.status = status.textContent;
      activeScript.filter = resultFilter.value;
    }
    activeScript = script;
    setSQL(script.text);
    parameters.hidden = !script.draft?.parameterJSON;
    parameters.textContent = parameters.hidden ? "" : "Bound parameters in order · " + script.draft.parameterJSON;
    resultsHost.replaceChildren(...script.nodes);
    latestOutcomes = script.outcomes;
    exportResults.disabled = !latestOutcomes;
    status.textContent = script.status;
    resultFilter.value = script.filter;
    filterResults();
    invalidate();
    renderScriptTabs();
  }

  function renderScriptTabs() {
    scriptTabs.replaceChildren(...scripts.map(script => {
      const tab = node("button", script.name);
      tab.type = "button";
      tab.id = "runner-script-" + script.id;
      tab.role = "tab";
      tab.setAttribute("aria-controls", "runner-script-panel");
      tab.setAttribute("aria-selected", String(script === activeScript));
      tab.tabIndex = script === activeScript ? 0 : -1;
      tab.addEventListener("click", () => {
        if (script !== activeScript) switchScript(script);
        get(tab.id).focus();
      });
      return tab;
    }));
    get("runner-script-panel").setAttribute("aria-labelledby", "runner-script-" + activeScript.id);
    closeScript.disabled = scripts.length === 1;
  }

  function filterResults() {
    const rows = [...resultsHost.querySelectorAll(".runner-sample tbody tr")];
    const search = resultFilter.value.trim().toLowerCase();
    let visible = 0;
    for (const row of rows) {
      row.hidden = ![...row.cells].some(cell => cell.textContent.toLowerCase().includes(search));
      if (!row.hidden) visible++;
    }
    resultFilter.disabled = rows.length === 0;
    get("runner-filter-count").textContent = rows.length ? `${visible} of ${rows.length} returned rows shown` : "";
  }

  function downloadRunnerFile(contents, filename, type) {
    const url = URL.createObjectURL(new Blob([contents], { type }));
    const link = node("a");
    link.href = url;
    link.download = filename;
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  get("runner-new-script").addEventListener("click", () => { addScript(); editor.focus(); });
  closeScript.addEventListener("click", () => {
    const index = scripts.indexOf(activeScript);
    if (scripts.length < 2 || (editor.value.trim() && !window.confirm("Close this SQL tab and discard its text?"))) return;
    scripts.splice(index, 1);
    switchScript(scripts[Math.max(0, index - 1)]);
    get("runner-script-" + activeScript.id).focus();
  });
  scriptTabs.addEventListener("keydown", event => {
    const index = scripts.indexOf(activeScript);
    const next = { ArrowLeft: (index + scripts.length - 1) % scripts.length, ArrowRight: (index + 1) % scripts.length,
      Home: 0, End: scripts.length - 1 }[event.key];
    if (next === undefined) return;
    event.preventDefault();
    switchScript(scripts[next]);
    get("runner-script-" + activeScript.id).focus();
  });
  get("runner-open-script").addEventListener("change", async event => {
    const field = event.currentTarget;
    const file = field.files[0];
    field.value = "";
    if (!file) return;
    const feedback = get("runner-script-status");
    try {
      if (!/\.sql$/i.test(file.name) || file.size > 16384) throw new Error("Choose a SQL file up to 16 KiB.");
      const text = new TextDecoder("utf-8", { fatal: true }).decode(await file.arrayBuffer());
      if (get("runner-controls").disabled) throw new Error("Wait for the database operation to finish, then open the file again.");
      if (text.includes("\0")) throw new Error("Choose a SQL file encoded as UTF-8.");
      if (!addScript(text, file.name)) return;
      feedback.textContent = "SQL file opened in a new tab.";
      editor.focus();
    } catch (error) {
      feedback.textContent = error instanceof TypeError ? "Choose a SQL file encoded as UTF-8." : error.message;
    }
  });
  get("runner-save-script").addEventListener("click", () => {
    const filename = activeScript.name.replace(/[^a-z0-9._-]/gi, "-");
    downloadRunnerFile(editor.value, /\.sql$/i.test(filename) ? filename : filename + ".sql", "text/plain;charset=utf-8");
  });
  resultFilter.addEventListener("input", filterResults);
  resultFilter.addEventListener("keydown", event => { if (event.key === "Enter") event.preventDefault(); });
  addScript();

  function renderNavigator() {
    get("runner-active-source").textContent = schema?.demo?.label ?? schema?.database ?? "No connection selected";
    const filter = objectFilter.value.trim().toLowerCase();
    const matches = (schema?.objects ?? []).filter(object =>
      object.name.toLowerCase().includes(filter) || object.kind.toLowerCase().includes(filter));
    objectList.replaceChildren(...matches.slice(0, 100).map(object => {
      const item = node("li");
      const button = node("button");
      button.type = "button";
      button.setAttribute("aria-pressed", String(object === selectedObject));
      button.append(node("span", object.name), node("small", object.kind));
      button.addEventListener("click", () => {
        selectedObject = object;
        get("runner-table").value = object.name;
        for (const entry of objectList.querySelectorAll("button")) {
          entry.setAttribute("aria-pressed", String(entry === button));
        }
        updateObjectActions();
        invalidate();
      });
      item.append(button);
      return item;
    }));
    get("runner-object-status").textContent = matches.length > 100 ? `Showing 100 of ${matches.length} matching objects. Filter to narrow the list.`
      : matches.length ? `${matches.length} ${matches.length === 1 ? "object" : "objects"}`
      : schema ? "No matching objects." : "Inspect a database from Connections.";
    updateObjectActions();
  }

  function updateObjectActions() {
    objectInspect.disabled = !selectedObject || !reportSource ||
      connectors.some(connector => connector.id === schema?.engine && connector.mode === "metadata");
    objectSelect.disabled = objectInspect.disabled || schema?.engine === "mongodb" ||
      !["table", "view", "materialized view", "foreign table"].includes(selectedObject.kind);
  }

  objectFilter.addEventListener("input", renderNavigator);
  objectFilter.addEventListener("keydown", event => {
    if (event.key === "Enter") event.preventDefault();
  });
  document.addEventListener("database-schema-ready", () => {
    selectedObject = undefined;
    objectFilter.value = "";
    renderNavigator();
  });
  objectSelect.addEventListener("click", () => {
    if (!selectedObject) return;
    const mark = schema.engine === "mysql" ? String.fromCharCode(96) : '"';
    const quote = value => mark + value.replaceAll(mark, mark + mark) + mark;
    const namespace = schema.engine === "postgresql" ? (reportSource.config.namespace || "public") : "";
    const table = namespace ? quote(namespace) + "." + quote(selectedObject.name) : quote(selectedObject.name);
    replaceSQL("SELECT *\nFROM " + table + "\nLIMIT 100");
    scope.value = "active";
    editor.focus();
    invalidate();
  });
  objectInspect.addEventListener("click", () => {
    if (!selectedObject) return;
    get("runner-table").value = selectedObject.name;
    scope.value = "active";
    form.requestSubmit(form.querySelector('[value="structure"]'));
  });

  function invalidate() {
    reviewed = undefined;
    apply.disabled = true;
    get("runner-confirm").value = "";
  }

  function addTarget(target = {}) {
    const card = node("fieldset", undefined, "workspace-card");
    const label = node("input");
    label.className = "runner-label";
    label.required = true;
    label.maxLength = 100;
    label.value = target.label ?? "";
    const labelField = node("label", "Database label");
    labelField.append(label);

    const engine = node("select");
    engine.className = "runner-engine";
    populateConnectorSelect(engine);
    engine.value = target.engine ?? "sqlite";
    const engineField = node("label", "Database engine");
    engineField.append(engine);
    const fields = node("div", undefined, "runner-fields");
    const render = (values) => {
      renderConnectorFields(fields, connectors.find(item => item.id === engine.value), values, true);
    };
    render(target.config);
    engine.addEventListener("change", () => render());

    const remove = node("button", "Remove database");
    remove.type = "button";
    remove.addEventListener("click", () => {
      scope.value = "";
      card.remove();
      refreshTargets();
      invalidate();
    });
    card.append(node("legend", "Database"), labelField, engineField, fields, remove);
    targets.append(card);
    refreshTargets();
  }

  function refreshTargets() {
    const selected = scope.value;
    scope.length = 2;
    [...targets.children].forEach((card, index) => {
      card.querySelector("legend").textContent = "Database " + (index + 1);
      card.querySelector("button").disabled = targets.children.length <= 2;
      const option = node("option", card.querySelector(".runner-label").value.trim() || "Database " + (index + 1));
      option.value = String(index);
      scope.append(option);
    });
    scope.value = selected;
    add.disabled = targets.children.length >= 8;
  }

  function readTargets() {
    return [...targets.children].map(card => ({
      label: card.querySelector(".runner-label").value.trim(),
      engine: card.querySelector(".runner-engine").value,
      config: Object.fromEntries([...card.querySelectorAll(".runner-fields input")]
        .map(input => [input.name, input.type === "checkbox" ? input.checked : input.value])),
    }));
  }

  function payload() {
    return {
      targets: readTargets().map(target => sourceForConnector(target)),
      table: get("runner-table").value.trim(),
      key: get("runner-key").value.trim(),
      keyValue: get("runner-key-value").value,
      column: get("runner-column").value.trim(),
      newValue: get("runner-new-value").value,
    };
  }

  function initialize() {
    if (targets.children.length) return;
    try {
      for (const [name, members] of JSON.parse(localStorage.getItem(groupStorage) || "[]")) {
        if (typeof name === "string" && Array.isArray(members) && members.length >= 2 && members.length <= 8) {
          groups.set(name, members);
          addGroupOption(name);
        }
      }
    } catch {
      status.textContent = "Saved groups could not be loaded.";
    }
    addTarget();
    addTarget();
    renderNavigator();
    get("runner-controls").disabled = false;
  }

  if (connectors.length) initialize();
  else {
    get("runner-controls").disabled = true;
    document.addEventListener("database-connectors-ready", initialize, { once: true });
  }

  add.addEventListener("click", () => {
    addTarget();
    invalidate();
  });
  form.addEventListener("input", event => {
    if (event.target.classList.contains("runner-label")) refreshTargets();
    if (event.target.id === "runner-confirm") {
      apply.disabled = !reviewed || event.target.value !== "APPLY";
      return;
    }
    invalidate();
  });
  function addGroupOption(name) {
    if ([...groupPicker.options].some(option => option.value === name)) return;
    const option = node("option", name);
    option.value = name;
    groupPicker.append(option);
  }

  function persistGroups() {
    const saved = [...groups].map(([name, members]) => [name, members.map(member => {
      const { password, uri, ...config } = member.config ?? {};
      return { label: member.label, engine: member.engine, config };
    })]);
    localStorage.setItem(groupStorage, JSON.stringify(saved));
  }

  get("runner-save").addEventListener("click", () => {
    if (!form.reportValidity()) return;
    const name = get("runner-name").value.trim();
    if (!name) {
      status.textContent = "Enter a group name first.";
      return;
    }
    groups.set(name, readTargets());
    addGroupOption(name);
    groupPicker.value = name;
    try {
      persistGroups();
      status.textContent = "Group saved for this workspace.";
    } catch {
      status.textContent = "Browser storage is unavailable. This group is available in the current tab.";
    }
  });
  groupPicker.addEventListener("change", () => {
    scope.value = "";
    targets.replaceChildren();
    get("runner-name").value = groupPicker.value;
    for (const target of groups.get(groupPicker.value) ?? [{}, {}]) addTarget(target);
    get("runner-tables").replaceChildren();
    get("runner-results").replaceChildren();
    resultFilter.value = "";
    filterResults();
    latestOutcomes = undefined;
    exportResults.disabled = true;
    status.textContent = "Compare the schemas for this group.";
    invalidate();
  });
  get("runner-example").addEventListener("click", () => {
    replaceSQL("SELECT 1 AS connection_check");
    editor.focus();
  });
  history.addEventListener("change", () => {
    if (history.value) replaceSQL(history.value);
    history.value = "";
  });
  editor.addEventListener("keydown", event => {
    if (event.key !== "Enter" || !(event.ctrlKey || event.metaKey)) return;
    event.preventDefault();
    if (!get("runner-controls").disabled) form.requestSubmit(form.querySelector('[value="query"]'));
  });
  exportResults.addEventListener("click", () => {
    if (!latestOutcomes) return;
    downloadRunnerFile(JSON.stringify(latestOutcomes, null, 2), "database-runner-results.json", "application/json");
  });
  function rememberSQL(statement) {
    [...history.options].find(option => option.value === statement)?.remove();
    const option = node("option", statement.replace(/\s+/g, " ").slice(0, 100));
    option.value = statement;
    history.options[0].after(option);
    if (history.length > 11) history.remove(11);
  }
  document.addEventListener("open-report-sql", event => {
    const { sql, snapshot, source, parameterJSON, status } = event.detail;
    if (snapshot !== schema?.snapshot_id || source !== reportSource) return;
    if (!addScript(sql, "Report SQL", { snapshot, source, parameterJSON })) {
      status.textContent = "Close a SQL tab in Database Runner before opening this query.";
      return;
    }
    scope.value = "active";
    selectWorkspaceTab(get("tab-runner"));
    editor.focus();
  });
  form.addEventListener("submit", async event => {
    event.preventDefault();
    const requested = event.submitter?.value ?? "compare";
    const action = requested === "selection" ? "query" : requested;
    const statement = requested === "selection"
      ? editor.value.slice(editor.selectionStart, editor.selectionEnd) : editor.value;
    const input = payload();
    const isWorkbench = ["query", "explain", "health", "structure"].includes(action);
    const usesSQL = action === "query" || action === "explain";
    const draft = usesSQL ? activeScript?.draft : undefined;
    if (draft && (scope.value !== "active" || draft.snapshot !== schema?.snapshot_id || draft.source !== reportSource)) {
      status.textContent = "Run the draft on its original inspected connection or create a new draft for the active database.";
      return;
    }
    if (draft?.parameterJSON && requested === "selection") {
      status.textContent = "Use Run query for a draft with bound parameters.";
      return;
    }
    if (isWorkbench && scope.value === "active") {
      if (!reportSource) {
        status.textContent = "Inspect a database in Connections before running on the active connection.";
        return;
      }
      input.targets = [{ ...reportSource, label: (schema.database || schema.demo?.label || "Active connection").slice(0, 100) }];
    } else if (isWorkbench) {
      const cards = scope.value === "" ? [...targets.children] : [targets.children[Number(scope.value)]];
      for (const card of cards) {
        for (const field of card.querySelectorAll("input, select")) {
          if (!field.reportValidity()) return;
        }
      }
      if (scope.value !== "") input.targets = [input.targets[Number(scope.value)]];
    }
    if (usesSQL && !statement.trim()) {
      status.textContent = requested === "selection"
        ? "Select a SELECT or WITH statement in the editor first." : "Enter a SELECT or WITH query first.";
      editor.focus();
      return;
    }
    const confirm = get("runner-confirm").value;
    if (action === "apply" && (reviewed?.payload !== JSON.stringify(input) || confirm !== "APPLY")) return;
    if ((action === "browse" || action === "structure") && !input.table) {
      status.textContent = "Enter a table or collection name.";
      return;
    }
    if ((action === "preview" || action === "apply") && (!input.table || !input.key || !input.column || !input.keyValue)) {
      status.textContent = "Enter the table, primary-key field and value, and field to change.";
      return;
    }
    if (action === "apply" || action === "preview") {
      const ok = window.AnalyzerUI?.confirmWrite
        ? await window.AnalyzerUI.confirmWrite({
          title: action === "apply" ? "Confirm write / DDL" : "Confirm write preview",
          detail: action === "apply"
            ? "This applies a mutating change across the selected databases. Type APPLY only after reviewing current values."
            : "Preview the current values before a mutating update. Nothing is written yet.",
          payload: {
            action,
            table: input.table,
            key: input.key,
            column: input.column,
            key_value: input.keyValue,
          },
          confirmLabel: action === "apply" ? "Continue to APPLY" : "Preview write",
        })
        : window.confirm(action === "apply" ? "Apply this mutating change?" : "Preview this write?");
      if (!ok) {
        status.textContent = "Write/DDL confirmation cancelled.";
        return;
      }
    }
    const review = reviewed?.token;
    invalidate();
    get("runner-controls").disabled = true;
    latestOutcomes = undefined;
    exportResults.disabled = true;
    resultsHost.replaceChildren();
    resultFilter.value = "";
    filterResults();
    status.textContent = "Running on the selected databases…";
    try {
      const { outcomes, review_token: token } = await post("/database-runner", {
        ...input, targets: input.targets.map(sourceForConnector), action, confirm, review, sql: usesSQL ? statement : undefined,
        parameter_json: draft?.parameterJSON,
      });
      latestOutcomes = outcomes;
      exportResults.disabled = false;
      if (usesSQL && !draft?.parameterJSON && outcomes.some(result => result.headers)) rememberSQL(statement);
      const results = reportResultTable({
        headers: ["Database", "Outcome", "Schema objects", "Current value before update", "Workspace"],
        rows: outcomes.map(result => [result.label, result.status, result.objects, result.current]),
      });
      for (const [index, row] of [...results.tBodies[0].rows].entries()) {
        const cell = row.insertCell();
        if (!outcomes[index].objects) continue;
        const open = node("button", "Open " + outcomes[index].label);
        open.type = "button";
        open.addEventListener("click", () => {
          const target = input.targets[index];
          engine.value = target.connector_id ?? target.engine;
          renderConnectorFields(get("connection-fields"), connectors.find(item => item.id === engine.value), target.config);
          selectWorkspaceTab(get("tab-connection"));
          loadSchema({ engine: target.engine, config: target.config });
        });
        cell.append(open);
      }
      get("runner-results").replaceChildren(results);
      for (const result of outcomes) {
        if (!result.headers) continue;
        const sample = demoPreviewTable(input.table && !usesSQL && action !== "health"
          ? result.label + " · " + input.table : result.label, result.headers, result.rows ?? []);
        sample.classList.add("runner-sample");
        get("runner-results").append(sample);
      }
      filterResults();
      const schemaMatch = outcomes.every(result => result.status === "Schema matches");
      if (isWorkbench) {
        status.textContent = "Finished on " + outcomes.length + (outcomes.length === 1 ? " database." : " databases.") + " Review each outcome below.";
      } else if (action === "compare") {
        get("runner-tables").replaceChildren(...(schemaMatch ? outcomes[0].tables ?? [] : [])
          .map(name => node("option", name)));
        status.textContent = schemaMatch ? "All selected schemas match." : "The group did not pass schema comparison.";
      } else if (action === "browse") {
        status.textContent = outcomes.some(result => result.headers)
          ? "Showing up to five rows and twelve fields per database."
          : "No samples were available. Review each database outcome.";
      } else if (action === "preview") {
        if (token) reviewed = { payload: JSON.stringify(input), token };
        status.textContent = token ? "Review the current values, then type APPLY to confirm." : "The update did not pass every database check.";
      } else {
        status.textContent = outcomes.every(result => result.status === "Committed")
          ? "Update committed on every database."
          : "The group did not fully commit. Review each database outcome before retrying.";
      }
    } catch (error) {
      status.textContent = action === "apply"
        ? "Unable to confirm the update outcome. Check each database before retrying. " + error.message
        : error.message;
    } finally {
      get("runner-controls").disabled = false;
    }
  });
})();
