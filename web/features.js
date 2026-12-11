(() => {
  function tableFromRows(headers, rows) {
    const wrap = node("div", undefined, "table-wrap");
    const table = node("table");
    const head = table.createTHead().insertRow();
    for (const label of headers) {
      const cell = node("th", label);
      cell.scope = "col";
      head.append(cell);
    }
    const body = table.createTBody();
    for (const row of rows) {
      const tr = body.insertRow();
      for (const value of row) tr.append(node("td", value ?? ""));
    }
    wrap.append(table);
    return wrap;
  }

  function fixtureResults(checks, offerQuestion = false) {
    const list = node("div");
    for (const check of checks) {
      const card = node("article", undefined, "workspace-card");
      const label = { passed: "Passed", failed: "Different result", clarified: "Needs clarification", error: "Could not run",
        unavailable: "Alternative unavailable", intent_mismatch: "Alternative did not match the question" };
      card.append(node("h4", check.question), node("p", check.purpose),
        node("p", `${label[check.status]} · ${check.elapsed_ms} ms`, "scale-note"));
      if (check.clarification) card.append(node("p", check.clarification));
      const rows = node("div", undefined, "sql-fixture-rows");
      const expected = node("div");
      expected.append(node("h5", "Expected rows"), node("pre", check.expected.map((row) => JSON.stringify(row)).join("\n")));
      rows.append(expected);
      if (check.actual) {
        const actual = node("div");
        actual.append(node("h5", "Actual rows"), node("pre", check.actual.map((row) => JSON.stringify(row)).join("\n") || "No rows"));
        rows.append(actual);
      }
      card.append(rows);
      if (check.sql) card.append(node("h5", "SQL"), node("pre", check.sql));
      if (check.parameters?.length) card.append(node("p", `Bound parameters · ${JSON.stringify(check.parameters)}`));
      if (offerQuestion) {
        const button = node("button", "Use in NL analytics");
        button.type = "button";
        button.dataset.workspaceTarget = "tab-nl-analytics";
        button.addEventListener("click", () => {
          get("nl-analytics-form").elements.question.value = check.question;
        });
        card.append(button);
      }
      list.append(card);
    }
    return list;
  }

  function policyEvidence(items) {
    const list = node("ul");
    for (const item of items || []) {
      list.append(node("li", `${item.source}${item.page ? ` · page ${item.page}` : ""} · ${item.passage}`));
    }
    return list;
  }

  function enterpriseSteps(steps) {
    const section = node("div", undefined, "analytics-steps");
    const labels = { ready: "Ready to run", waiting: "Waiting for earlier steps", passed: "Passed", failed: "Failed", skipped: "Skipped" };
    for (const step of steps || []) {
      const card = node("article", undefined, "analytics-step");
      const heading = node("div", undefined, "analytics-step-header");
      const state = node("span", labels[step.status] || step.status, "analytics-step-status");
      state.dataset.status = step.status;
      heading.append(node("h5", step.name), state);
      card.append(heading);
      if (step.message) card.append(node("p", step.message));
      if (step.rows?.length) {
        const headers = step.rows[0].length === 1 ? ["Result"] : step.rows[0].map((_, index) => `Key ${index + 1}`);
        card.append(tableFromRows(headers, step.rows));
      } else if (step.status === "passed") card.append(node("p", "No matching records."));
      if (step.sql) card.append(node("pre", step.sql));
      if (step.parameters?.length) card.append(node("p", `Bound parameters · ${JSON.stringify(step.parameters)}`));
      section.append(card);
    }
    return section;
  }

  function enterprisePath(path) {
    const list = node("ol");
    for (const edge of path || []) {
      const pairs = edge.pairs.map((pair) => `${edge.from}.${pair.from} = ${edge.table}.${pair.to}`).join(", ");
      list.append(node("li", `${pairs} · ${edge.cardinality}${edge.fanout ? " · may multiply rows" : ""}`));
    }
    return list;
  }

  const nativeForm = get("native-query-form");
  if (nativeForm) {
    const panel = get("native-query-panel");
    const status = get("native-query-status");
    const output = get("native-query-results");
    const keyFields = get("native-keyspace-fields");
    const searchFields = get("native-search-fields");
    const catalogFields = get("native-catalog-fields");
    let connectorMode = "";
    let source;

    function nativeEngine() {
      return reportSource?.connector_id || schema?.connector_id || reportSource?.engine || schema?.engine || "";
    }

    function refreshNativeQuery() {
      const protocol = reportSource?.engine || schema?.engine;
      const engine = nativeEngine();
      connectorMode = ["redis", "valkey"].includes(protocol) || ["redis", "valkey"].includes(engine) ? "keyspace" :
        ["elasticsearch", "opensearch"].includes(protocol) || ["elasticsearch", "opensearch"].includes(engine) ? "search" :
        schema?.snapshot_id && engine ? "catalog" : "";
      source = schema?.snapshot_id && connectorMode && (connectorMode === "catalog" || reportSource)
        ? { ...(reportSource || {}), engine: protocol || engine, connector_id: reportSource?.connector_id, snapshot_id: schema.snapshot_id }
        : null;
      panel.hidden = !source;
      get("open-native-query").hidden = !source;
      keyFields.hidden = keyFields.disabled = connectorMode !== "keyspace";
      searchFields.hidden = searchFields.disabled = connectorMode !== "search";
      catalogFields.hidden = catalogFields.disabled = connectorMode !== "catalog";
      const live = connectorMode === "keyspace" || connectorMode === "search" || connectorMode === "catalog";
      nativeForm.querySelector('[value="run"]').hidden = !live;
      nativeForm.querySelector('[value="analyze"]').hidden = connectorMode === "catalog" || !live;
      nativeForm.elements.size.max = connectorMode === "keyspace" ? 50 : 25;
      nativeForm.elements.size.value = "10";
      nativeForm.elements.pattern.value = "*";
      nativeForm.elements.key_type.value = "";
      nativeForm.elements.include_values.checked = false;
      nativeForm.elements.query.value = "";
      nativeForm.elements.index.replaceChildren(...(schema?.objects || [])
        .filter((object) => object.kind === "search index")
        .map((object) => new Option(object.name, object.name)));
      nativeForm.elements.object.replaceChildren(...(schema?.objects || [])
        .filter((object) => object.name)
        .map((object) => new Option(`${object.name} · ${object.kind}`, object.name)));
      get("native-query-title").textContent = connectorMode === "keyspace" ? "Browse keys and expiry" :
        connectorMode === "search" ? "Search an index" : "Capped native read";
      get("native-query-guide").textContent = connectorMode === "keyspace" ?
        "Use a key pattern and type to inspect a bounded sample. String values are hidden unless you include them." :
        connectorMode === "search" ?
        "Choose an inspected index and enter search text. The preview shows the native request without sending it to the cluster." :
        "Preview the command, or run one capped read in this database’s own language. The server builds the command from the object name.";
      output.replaceChildren();
      status.textContent = "";
    }

    function nativeCatalogCommand(engine, protocol, objectName, size) {
      const name = objectName || "object";
      const quoted = JSON.stringify(name);
      const mark = protocol === "mysql" ? "`" : '"';
      const sqlName = mark + name.replaceAll(mark, mark + mark) + mark;
      switch (engine) {
        case "mongodb":
          return { language: "mongosh", command: `db.getCollection(${quoted}).find({}).limit(${size})` };
        case "couchdb":
        case "couchbase":
          return { language: "HTTP", command: `GET /${encodeURIComponent(name)}/_all_docs?limit=${size}` };
        case "dynamodb":
          return { language: "AWS CLI", command: `aws dynamodb scan --table-name ${quoted} --limit ${size}` };
        case "firestore":
          return { language: "Firestore", command: `projects/{project}/databases/{database}/documents/${name}` };
        case "cassandra":
        case "scylladb":
          return { language: "CQL", command: `SELECT * FROM ${sqlName} LIMIT ${size};` };
        case "hbase":
          return { language: "HBase shell", command: `scan ${quoted}, {LIMIT => ${size}}` };
        case "neo4j":
          return { language: "Cypher", command: `MATCH (n) RETURN n LIMIT ${size}` };
        case "arangodb":
          return { language: "AQL", command: `FOR doc IN ${name} LIMIT ${size} RETURN doc` };
        case "prometheus":
          return { language: "PromQL", command: objectName || "up" };
        case "influxdb":
          return { language: "Flux", command: `from(bucket: ${quoted})\n  |> range(start: -1h)\n  |> limit(n: ${size})` };
        case "qdrant":
          return { language: "Qdrant", command: `POST /collections/${encodeURIComponent(name)}/points/scroll\n{"limit": ${size}, "with_payload": true}` };
        case "weaviate":
          return { language: "Weaviate GraphQL", command: `{ Get { ${name}(limit: ${size}) { _additional { id } } } }` };
        case "chroma":
          return { language: "Chroma", command: `POST /api/v2/tenants/{tenant}/databases/{database}/collections/${encodeURIComponent(name)}/get\n{"limit": ${size}}` };
        case "milvus":
          return { language: "Milvus", command: `{"collectionName": ${quoted}, "limit": ${size}}` };
        case "pinecone":
          return { language: "Pinecone", command: `POST /query\n{"topK": ${size}, "includeMetadata": true}` };
        case "turbopuffer":
          return { language: "Turbopuffer", command: `POST /v1/namespaces/${encodeURIComponent(name)}/query\n{"top_k": ${size}}` };
        default:
          return { language: "SQL", command: `SELECT *\nFROM ${sqlName}\nLIMIT ${size}` };
      }
    }

    document.addEventListener("database-schema-ready", refreshNativeQuery);
    nativeForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (!source || nativeForm.hasAttribute("aria-busy")) return;
      const requestSource = source;
      const isKeyspace = connectorMode === "keyspace";
      if (connectorMode === "catalog") {
        const values = new FormData(nativeForm);
        const size = Number(values.get("size")) || 10;
        const objectName = values.get("object");
        if (event.submitter?.value !== "run") {
          output.replaceChildren();
          const evidence = nativeCatalogCommand(nativeEngine(), requestSource.engine, objectName, size);
          const card = node("article", undefined, "workspace-card");
          card.append(node("h4", evidence.language), node("pre", evidence.command));
          card.append(node("p", "Command preview only. It was not sent to the database.", "scale-note"));
          output.append(card);
          status.textContent = "Command ready to review.";
          if (!panel.closest("[role=tabpanel]").hidden) output.focus();
          return;
        }
        const buttons = [...nativeForm.querySelectorAll("button")];
        nativeForm.setAttribute("aria-busy", "true");
        for (const button of buttons) button.disabled = true;
        output.replaceChildren();
        status.textContent = "Running the capped read…";
        try {
          const sample = await post("/bounded-read", { ...requestSource, object: objectName, limit: size });
          if (source !== requestSource) return;
          const card = node("article", undefined, "workspace-card");
          card.append(node("h4", `${sample.language || "Command"} · ${sample.status || ""}`), node("pre", sample.command || ""));
          card.append(node("p", sample.note || sample.status || "", "scale-note"));
          if (sample.rows?.length) card.append(tableFromRows(sample.headers, sample.rows));
          output.append(card);
          status.textContent = sample.note || sample.status || "Read finished.";
        } catch (error) {
          status.textContent = error.message;
        } finally {
          nativeForm.removeAttribute("aria-busy");
          for (const button of buttons) button.disabled = false;
        }
        return;
      }
      const analyze = event.submitter?.value === "analyze";
      const preview = !analyze && event.submitter?.value !== "run";
      const values = new FormData(nativeForm);
      const size = Number(values.get("size"));
      const filters = isKeyspace ? {
        pattern: values.get("pattern"), type: values.get("key_type"), limit: size,
        include_values: values.has("include_values"),
      } : { index: values.get("index"), query: values.get("query"), size };
      const buttons = [...nativeForm.querySelectorAll("button")];
      nativeForm.setAttribute("aria-busy", "true");
      for (const button of buttons) button.disabled = true;
      output.replaceChildren();
      status.textContent = preview ? "Preparing the native command…" : "Running the read-only query…";
      try {
        const result = await post(isKeyspace ? "/keyspace-report" : "/search-report", { ...requestSource, ...filters, preview, analyze });
        if (source !== requestSource) return;
        const evidence = result.native;
        const card = node("article", undefined, "workspace-card");
        if (!preview) {
          const label = evidence.status === "empty" ? "No matching records" :
            evidence.status === "partial" ? "Partial results" : "Results";
          card.append(node("h4", label));
          if (evidence.total != null) {
            const qualifier = evidence.total_relation === "gte" ? "at least " : "";
            card.append(node("p", `Showing ${result.rows.length} of ${qualifier}${evidence.total} matching documents.`));
          } else if (result.rows.length) {
            card.append(node("p", `${result.rows.length} rows returned.`));
          }
          if (result.rows.length) card.append(tableFromRows(result.headers, result.rows));
        }
        if (evidence.analysis) card.append(node("h4","AI summary of preview statistics"),node("p",evidence.analysis));
        if (evidence.analysis_note) card.append(node("p",evidence.analysis_note,"scale-note"));
        if (evidence.note) card.append(node("p", evidence.note, "scale-note"));
        card.append(node("h4", evidence.language), node("pre", evidence.command));
        output.append(card);
        status.textContent = preview ? "Command ready to review." : "Query complete.";
        if (!panel.closest("[role=tabpanel]").hidden) output.focus();
      } catch (error) {
        if (source === requestSource) status.textContent = error.message;
      } finally {
        nativeForm.removeAttribute("aria-busy");
        for (const button of buttons) button.disabled = false;
      }
    });
  }

  const fixtureRun = get("sql-fixtures-run");
  if (fixtureRun) {
    fixtureRun.addEventListener("click", async () => {
      const status = get("sql-fixtures-status");
      const out = get("sql-fixtures-results");
      fixtureRun.disabled = true;
      status.textContent = "Running fixture tests…";
      out.replaceChildren();
      try {
        const data = await getJSON("/sql-fixtures");
        const reference = data.cases.map((item) => item.reference);
        const wrong = data.cases.map((item) => item.counterexample);
        status.textContent = `${reference.filter((item) => item.status === "passed").length}/${reference.length} reference queries matched. ${wrong.filter((item) => item.status === "failed").length}/${wrong.length} incorrect queries were detected.`;
        const seed = node("details");
        seed.append(node("summary", "View synthetic schema and rows"), node("pre", data.fixture_sql));
        out.append(seed, node("h4", "Reference queries"), fixtureResults(reference, true),
          node("h4", "Deliberately incorrect queries"), fixtureResults(wrong));
        const conversations = data.conversations || [];
        if (conversations.length) {
          status.textContent += ` ${conversations.filter((item) => item.passed).length}/${conversations.length} conversation checks passed.`;
          const labels = { ready: "Answer directly", clarify: "Ask for clarification", unavailable: "Explain missing data" };
          out.append(node("h4", "Conversation checks"));
          for (const item of conversations) {
            const card = node("article", undefined, "workspace-card");
            card.append(node("h5", item.question), node("p", item.message),
              node("p", `${item.passed ? "Passed" : "Needs review"} · Expected ${labels[item.expected_first]} · Got ${labels[item.first]}`));
            if (item.choice) card.append(node("p", `Follow-up choice · ${item.choice.replaceAll("-", " ")}`));
            if (item.query) card.append(fixtureResults([item.query]));
            const button = node("button", "Use in NL analytics");
            button.type = "button";
            button.dataset.workspaceTarget = "tab-nl-analytics";
            button.addEventListener("click", () => {
              get("nl-analytics-form").elements.question.value = item.question;
            });
            card.append(button);
            out.append(card);
          }
        }
        if (data.enterprise?.length) {
          status.textContent += ` ${data.enterprise.filter((item) => item.passed).length}/${data.enterprise.length} enterprise checks passed.`;
          out.append(node("h4", "Enterprise workflow checks"));
          for (const item of data.enterprise) {
            const card = node("article", undefined, "workspace-card");
            card.append(node("h5", item.name), node("p", item.passed ? "Passed" : "Needs review"));
            if (item.policy?.length) card.append(policyEvidence(item.policy));
            if (item.query?.question) card.append(fixtureResults([item.query]));
            for (const path of item.path || []) card.append(enterprisePath(path));
            if (item.steps?.length) card.append(enterpriseSteps(item.steps));
            out.append(card);
          }
        }
        if (data.native?.length) {
          status.textContent += ` ${data.native.filter((item) => item.passed).length}/${data.native.length} native query checks passed.`;
          const card = node("article", undefined, "workspace-card");
          card.append(node("h4", "Native query checks"));
          for (const item of data.native) {
            card.append(node("p", `${item.passed ? "Passed" : "Needs review"} · ${item.name}`));
            if (item.command) card.append(node("pre", item.command));
          }
          out.append(card);
        }
      } catch (error) {
        status.textContent = error.message;
      } finally {
        fixtureRun.disabled = false;
      }
    });
    const modelForm = get("sql-fixtures-models");
    modelForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const status = get("sql-fixtures-model-status");
      const out = get("sql-fixtures-model-results");
      const button = modelForm.querySelector("button");
      button.disabled = true;
      status.textContent = "Comparing models on synthetic fixtures…";
      out.replaceChildren();
      try {
        const data = await post("/sql-fixtures", { model: modelForm.elements.model.value.trim() });
        status.textContent = "Comparison complete.";
        out.append(tableFromRows(["Model", "Correct results", "Clarifications", "Errors", "Average time"], data.models.map((m) =>
          [m.model, `${m.passed}/${m.total}`, `${m.clarifications}/${m.total}`, m.errors, `${Math.round(m.elapsed_ms / m.total)} ms`],
        )));
        for (const model of data.models) out.append(node("h4", model.model), fixtureResults(model.cases));
      } catch (error) {
        status.textContent = error.message;
      } finally {
        button.disabled = false;
      }
    });
  }

  const scheduleForm = document.getElementById("schedule-form");
  if (scheduleForm) {
    const status = get("schedule-status");
    const list = get("schedule-list");
    async function refreshSchedules() {
      try {
        const items = await post("/schedules", { action: "list" });
        list.replaceChildren(...(items || []).map((item) => {
          const row = node("article", undefined, "workspace-card");
          row.append(
            node("h4", item.label || item.id),
            node("p", `${item.kind} · ${item.cron} · next ${new Date(item.next_run * 1000).toLocaleString()}`),
            node("p", item.last_status ? `Last: ${item.last_status}` : "Not run yet"),
          );
          const actions = node("div", undefined, "report-actions");
          const run = node("button", "Run now");
          run.type = "button";
          run.addEventListener("click", async () => {
            status.textContent = "Running schedule…";
            try {
              const result = await post("/schedules", { action: "run-now", id: item.id });
              status.textContent = result.last_status || "Completed";
              await refreshSchedules();
            } catch (error) {
              status.textContent = error.message;
            }
          });
          const remove = node("button", "Delete");
          remove.type = "button";
          remove.addEventListener("click", async () => {
            await post("/schedules", { action: "delete", id: item.id });
            await refreshSchedules();
          });
          actions.append(run, remove);
          row.append(actions);
          return row;
        }));
        if (!items?.length) list.replaceChildren(node("p", "No schedules yet."));
      } catch (error) {
        status.textContent = error.message;
      }
    }
    scheduleForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (!schema?.snapshot_id) {
        status.textContent = "Inspect a source first.";
        return;
      }
      const data = Object.fromEntries(new FormData(scheduleForm));
      status.textContent = "Saving schedule…";
      try {
        await post("/schedules", {
          action: "save",
          snapshot_id: schema.snapshot_id,
          item_id: data.item_id,
          kind: data.kind,
          cron: data.cron,
          label: data.label,
          delivery: { webhook: data.webhook || "", email: data.email || "" },
        });
        status.textContent = "Schedule saved.";
        scheduleForm.reset();
        await refreshSchedules();
      } catch (error) {
        status.textContent = error.message;
      }
    });
    document.getElementById("schedule-refresh")?.addEventListener("click", refreshSchedules);
    document.addEventListener("database-schema-ready", refreshSchedules);
  }

  const compareForm = document.getElementById("source-compare-form");
  if (compareForm) {
    compareForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const status = get("source-compare-status");
      const out = get("source-compare-results");
      const data = Object.fromEntries(new FormData(compareForm));
      status.textContent = "Comparing sources…";
      out.replaceChildren();
      try {
        const result = await post("/source-compare", {
          left_snapshot_id: data.left_snapshot_id,
          right_snapshot_id: data.right_snapshot_id,
          sample_rows: Number(data.sample_rows || 5),
        });
        const rows = [
          ...result.schema_diffs.map((item) => [item.object, "schema:" + item.change, item.detail]),
          ...result.data_diffs.map((item) => [item.object, "data:" + item.change, item.detail]),
        ];
        out.append(tableFromRows(["Object", "Change", "Detail"], rows));
        status.textContent = rows.length
          ? `${rows.length} differences${result.truncated ? " (truncated)" : ""}.`
          : "No differences in the compared object set.";
      } catch (error) {
        status.textContent = error.message;
      }
    });
  }

  const exportForm = document.getElementById("ai-context-export-form");
  if (exportForm) {
    exportForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const status = get("ai-context-export-status");
      const out = get("ai-context-export-result");
      const badges = get("ai-context-export-badges");
      if (!schema?.snapshot_id) {
        status.textContent = "Inspect a source first.";
        return;
      }
      status.textContent = "Building governed context pack…";
      if (badges) badges.replaceChildren();
      try {
        const result = await post("/ai-context-export", {
          snapshot_id: schema.snapshot_id,
          format: "both",
        });
        if (badges && window.AnalyzerUI?.policyBadges) {
          badges.replaceChildren(...window.AnalyzerUI.policyBadges(node, result).children);
        }
        if (window.AnalyzerUI?.engineCapabilityBanner && result.engine_capability) {
          const banner = window.AnalyzerUI.engineCapabilityBanner(node, result.engine_capability, "export");
          if (banner) {
            out.replaceChildren(banner);
            out.append(node("pre", result.markdown || JSON.stringify(result, null, 2)));
          } else {
            out.textContent = result.markdown || JSON.stringify(result, null, 2);
          }
        } else {
          out.textContent = result.markdown || JSON.stringify(result, null, 2);
        }
        const blob = new Blob([result.markdown || JSON.stringify(result, null, 2)], { type: "text/markdown" });
        const link = node("a", "Download pack");
        link.href = URL.createObjectURL(blob);
        link.download = "analyzer-ai-context.md";
        status.replaceChildren(document.createTextNode("Pack ready. "), link);
      } catch (error) {
        status.textContent = error.message;
      }
    });
  }

  const qualityGate = document.getElementById("quality-gate-download");
  if (qualityGate) {
    qualityGate.addEventListener("click", async () => {
      const status = get("quality-status");
      if (!reportSource || !schema?.snapshot_id) {
        status.textContent = "Connect a source and configure checks first.";
        return;
      }
      try {
        const check = typeof readQualityCheck === "function" ? readQualityCheck() : null;
        const result = await post("/quality-gate", {
          ...reportSource,
          snapshot_id: schema.snapshot_id,
          checks: check ? [check] : [],
          pack_id: qualityForm?.elements?.saved?.value || "",
          thresholds: { max_failing: Number(get("quality-gate-threshold")?.value || 0) },
          format: "both",
        });
        const blob = new Blob([result.junit || JSON.stringify(result, null, 2)], { type: "application/xml" });
        const link = document.createElement("a");
        link.href = URL.createObjectURL(blob);
        link.download = "quality-gate-junit.xml";
        link.click();
        status.textContent = result.passed ? "Quality gate passed — JUnit downloaded." : `Quality gate failed (${result.failures}) — JUnit downloaded.`;
      } catch (error) {
        status.textContent = error.message;
      }
    });
  }

  const investigationForm = document.getElementById("investigation-form");
  if (investigationForm) {
    async function runInvestigation(action) {
      const status = get("investigation-status");
      const out = get("investigation-results");
      const data = Object.fromEntries(new FormData(investigationForm));
      if (!schema?.snapshot_id) {
        status.textContent = "Inspect a source first.";
        return;
      }
      status.textContent = action === "continue" ? "Continuing investigation…" : "Running guided investigation…";
      out.replaceChildren();
      try {
        const result = await post("/investigation", {
          action,
          snapshot_id: schema.snapshot_id,
          question: data.question,
          title: data.title || "Investigation",
          session_id: data.session_id || undefined,
          use_memory: Boolean(investigationForm.elements.use_memory?.checked),
        });
        if (result.session_id && investigationForm.elements.session_id) {
          investigationForm.elements.session_id.value = result.session_id;
        }
        const list = node("ol");
        for (const step of result.steps || []) {
          list.append(node("li", `${step.label}: ${step.status}${step.detail ? " — " + step.detail : ""}`));
        }
        out.append(node("h3", "Checklist"), list, node("h3", "Answer"), node("p", result.answer || ""));
        if (result.sql) out.append(node("h3", "SQL evidence"), node("pre", result.sql));
        if (result.chart) out.append(node("p", `Chart: ${result.chart}`));
        if (result.evidence?.rows) {
          out.append(node("h3", "Evidence preview"), tableFromRows(result.evidence.headers || ["col"], result.evidence.rows.slice(0, 8)));
        }
        if (result.memory?.length) {
          out.append(node("h3", "Session memory"), node("pre", result.memory.join("\n")));
        }
        if (window.AnalyzerUI?.attachTrust) {
          window.AnalyzerUI.attachTrust(node, out, {
            lines: ["Guided investigation used schema retrieval, NL analytics evidence, and optional memory.", "Continue turns reuse the session; hand off after review."],
            open: true,
          });
        }
        if (result.run_id) {
          const handoff = node("button", "Create agent handoff");
          handoff.type = "button";
          handoff.addEventListener("click", async () => {
            try {
              const done = await post("/investigation", { action: "handoff", run_id: result.run_id, step: 1, question: data.question });
              status.textContent = done.handoff_id ? "Handoff created: " + done.handoff_id : "Handoff submitted.";
            } catch (error) {
              status.textContent = error.message;
            }
          });
          out.append(handoff);
        }
        status.textContent = "Investigation complete.";
      } catch (error) {
        status.textContent = error.message;
      }
    }
    investigationForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      await runInvestigation("start");
    });
    document.getElementById("investigation-continue")?.addEventListener("click", async () => {
      await runInvestigation("continue");
    });
  }

  const nlForm = document.getElementById("nl-analytics-form");
  if (nlForm) {
    let pendingNLLinks = [];
    let analyticsBusy = false;
    const analyticsStatus = get("nl-analytics-status");
    const analyticsResults = get("nl-analytics-results");
    const runButton = get("nl-analytics-run");
    const modeLabels = { guided: "Find tables", ask: "Ask and run", plan: "Preview SQL", link: "Find tables" };

    nlForm.elements.action.addEventListener("change", () => {
      runButton.textContent = modeLabels[nlForm.elements.action.value];
    });
    document.addEventListener("database-schema-ready", () => {
      const mongoDemo = reportSource?.engine === "demo-mongodb";
      get("nl-examples-title").textContent = mongoDemo ? "Try Product events" : "Try Store orders";
      get("nl-store-examples").hidden = mongoDemo;
      get("nl-mongo-examples").hidden = !mongoDemo;
    });
    get("panel-nl-analytics").querySelectorAll("[data-analytics-question]").forEach((button) => {
      button.addEventListener("click", () => {
        nlForm.elements.question.value = button.dataset.analyticsQuestion;
        nlForm.elements.question.focus();
      });
    });

    function updateNLSessionLabel(sessionId) {
      const label = get("nl-session-label");
      if (!label) return;
      label.textContent = sessionId ? "Session active" : "No active session";
    }

    function renderNLTurnHistory(turns) {
      const host = get("nl-turn-history");
      const list = get("nl-turn-history-list");
      if (!host || !list) return;
      list.replaceChildren();
      if (!turns?.length) {
        host.hidden = true;
        return;
      }
      host.hidden = false;
      for (const turn of turns.slice(-8)) {
        const item = node("li");
        item.append(node("strong", turn.question || "(empty)"));
        if (turn.answer) item.append(node("p", String(turn.answer).slice(0, 240)));
        if (turn.sql) item.append(node("pre", String(turn.sql).slice(0, 320)));
        if (turn.chart) item.append(node("p", `Chart: ${turn.chart}`, "scale-note"));
        list.append(item);
      }
    }

    function selectedAllowedTables() {
      return [...document.querySelectorAll("#nl-link-confirm-list input[type=checkbox]:checked")]
        .map((input) => input.value)
        .filter(Boolean);
    }

    function showNLLinkConfirm(links, meta = {}) {
      const host = get("nl-link-confirm");
      const list = get("nl-link-confirm-list");
      const conf = get("nl-link-confidence");
      if (!host || !list) return;
      pendingNLLinks = links || [];
      list.replaceChildren();
      if (!pendingNLLinks.length) {
        host.hidden = true;
        if (conf) conf.textContent = "";
        return;
      }
      host.hidden = false;
      if (conf) {
        const pct = meta.confidence != null ? ` · confidence ${(Number(meta.confidence) * 100).toFixed(0)}%` : "";
        conf.textContent = meta.ambiguous
          ? `Ambiguous links${pct}. Confirm carefully before run.`
          : `Link confidence looks usable${pct}.`;
      }
      for (const hit of pendingNLLinks) {
        const row = node("label", undefined, "check");
        const box = document.createElement("input");
        box.type = "checkbox";
        box.value = hit.table;
        box.checked = true;
        const confBadge = hit.confidence != null ? ` · ${(Number(hit.confidence) * 100).toFixed(0)}%` : "";
        const samples = (hit.samples || []).length ? ` · samples ${hit.samples.slice(0, 3).join(", ")}` : "";
        row.append(box, document.createTextNode(` ${hit.table} · score ${hit.score ?? 0}${confBadge}${(hit.columns || []).length ? " · " + hit.columns.join(", ") : ""}${samples}`));
        list.append(row);
      }
    }

    function showNLAllowReject(result) {
      const host = get("nl-allow-reject");
      const detail = get("nl-allow-reject-detail");
      if (!host || !detail) return;
      if (!result?.allow_list_reject) {
        host.hidden = true;
        detail.textContent = "";
        return;
      }
      host.hidden = false;
      const rejected = (result.rejected_tables || []).filter(Boolean).join(", ");
      detail.textContent = rejected
        ? `${result.allow_list_reject} (off-list: ${rejected})`
        : result.allow_list_reject;
    }

    function showNLClarify(result) {
      const host = get("nl-clarify-banner");
      const detail = get("nl-clarify-detail");
      if (!host || !detail) return;
      if (result.conversation) {
        host.hidden = true;
        detail.textContent = "";
        return;
      }
      const blocked = Boolean(result?.clarify_question || result?.ambiguous || (result?.corrections || []).some((item) => item.status === "clarify"));
      const ran = Boolean(result?.evidence || ((result?.sql || result?.mongosh) && result?.plan && !result?.ambiguous));
      if (!blocked || ran) {
        host.hidden = true;
        detail.textContent = "";
        return;
      }
      host.hidden = false;
      detail.textContent = result.clarify_question || result.answer || "Confirm schema links before running.";
    }

    function renderNLChart(evidence, chartType) {
      if (!evidence?.rows?.length) return null;
      const kind = evidence.chart || chartType || "table";
      if (!kind || kind === "table") return null;
      const preview = {
        ...evidence,
        chart: kind,
        label: evidence.headers?.[1] || evidence.title || "NL chart",
        chart_rows: evidence.chart_rows ?? Math.min(evidence.rows.length, 20),
        total_categories: evidence.categories?.length || evidence.rows.length,
      };
      if (typeof demoChartFigure === "function") return demoChartFigure(preview);
      if (typeof drawReportChart === "function") {
        const figure = node("figure", undefined, "report-example-chart");
        const canvas = node("canvas");
        const legend = node("div", undefined, "report-legend");
        figure.append(node("figcaption", preview.label), canvas, legend);
        drawReportChart(preview, canvas, legend);
        return figure;
      }
      if (typeof renderDashboardChart === "function") {
        const host = node("div");
        renderDashboardChart(preview, host, preview.label);
        return host;
      }
      return null;
    }

    function renderNLResults(result, request) {
      const out = get("nl-analytics-results");
      out.replaceChildren();
      showNLAllowReject(result);
      showNLClarify(result);
      if (result.conversation) {
        const turn = result.conversation;
        const card = node("section", undefined, "workspace-card");
        const headings = { clarify: "Choose a revenue definition", unavailable: "Data unavailable",
          ready: "Query preview", answered: "Definition used", empty: "No matching records" };
        card.append(node("h4", headings[turn.status]), node("p", turn.status === "empty" ? result.answer : turn.message));
        if (turn.definition) card.append(node("p", `Workspace glossary · ${turn.definition}`));
        if (turn.policy_evidence?.length) {
          card.append(node("h5", "Policy passages"), policyEvidence(turn.policy_evidence));
          if (result.plan) {
            const plan = result.plan;
            card.append(node("p", `Measure · ${plan.table}.${plan.measure} · Date · ${plan.group}`));
            const filters = node("ul");
            for (const filter of plan.filters || []) {
              filters.append(node("li", `${filter.field} ${({ eq: "=", gte: "≥", lt: "<" })[filter.operator] || filter.operator} ${filter.value}`));
            }
            card.append(filters);
          }
        }
        if (request) {
          const actions = node("div", undefined, "report-actions conversation-actions");
          const options = [...(turn.choices || [])].filter((choice) => choice.id !== turn.choice);
          if (turn.status === "ready") options.unshift({ id: turn.choice || "", label: "Run this query", execute: true });
          for (const option of options) {
            const choice = node("button", option.label);
            choice.type = "button";
            if (option.description) choice.append(node("small", option.description));
            choice.addEventListener("click", async () => {
              const status = get("nl-analytics-status");
              if (schema?.snapshot_id !== request.snapshot_id || nlForm.elements.question.value.trim() !== request.question.trim()) {
                status.textContent = "Submit the current question on the inspected source to refresh these choices.";
                return;
              }
              for (const button of actions.querySelectorAll("button")) button.disabled = true;
              try {
                const action = option.execute || request.action === "ask" ? "ask" : "plan";
                const followup = await callNLAnalytics(action, {
                  ...request, action, session_id: result.session_id || request.session_id, conversation_choice: option.id,
                });
                status.textContent = followup?.conversation?.status === "ready" ? "Query ready to review." : "Conversation updated.";
              } catch (error) {
                status.textContent = error.message;
              } finally {
                for (const button of actions.querySelectorAll("button")) button.disabled = false;
              }
            });
            actions.append(choice);
          }
          card.append(actions);
        }
        out.append(card);
      }
      if (result.enterprise) {
        const workflow = result.enterprise;
        const card = node("section", undefined, "workspace-card");
        card.append(node("h4", "Enterprise workflow"), node("p", result.answer));
        if (workflow.path?.length) card.append(enterprisePath(workflow.path));
        for (const [index, path] of (workflow.alternatives || []).entries()) {
          card.append(enterprisePath(path));
          if (!request || !workflow.path_ids?.[index]) continue;
          const choose = node("button", "Preview this path");
          choose.type = "button";
          choose.addEventListener("click", async () => {
            const status = get("nl-analytics-status");
            if (schema?.snapshot_id !== request.snapshot_id || nlForm.elements.question.value.trim() !== request.question.trim()) {
              status.textContent = "Submit the current question to refresh the available paths.";
              return;
            }
            choose.disabled = true;
            try {
              await callNLAnalytics("plan", { ...request, action: "plan", enterprise_path: workflow.path_ids[index] });
            } catch (error) {
              status.textContent = error.message;
            } finally {
              choose.disabled = false;
            }
          });
          card.append(choose);
        }
        if (workflow.steps?.length) card.append(enterpriseSteps(workflow.steps));
        if (workflow.status === "ready" && request) {
          const run = node("button", "Run workflow");
          run.type = "button";
          run.addEventListener("click", async () => {
            const status = get("nl-analytics-status");
            if (schema?.snapshot_id !== request.snapshot_id || nlForm.elements.question.value.trim() !== request.question.trim()) {
              status.textContent = "Submit the current question to refresh the workflow.";
              return;
            }
            run.disabled = true;
            try {
              const next = await callNLAnalytics("ask", { ...request, action: "ask" });
              status.textContent = next?.enterprise?.status === "passed" ? "Workflow checks passed." : "Review the workflow checks.";
            } catch (error) {
              status.textContent = error.message;
            } finally {
              run.disabled = false;
            }
          });
          card.append(run);
        }
        if (workflow.status === "passed" && workflow.steps?.length === 3) {
          const rows = workflow.steps.map((step) => [step.name, Number(step.rows?.[0]?.[0])]);
          const chart = renderNLChart({ rows, headers: ["Step", "Amount in cents"], chart: "bar" }, "bar");
          if (chart) card.append(chart);
        }
        out.append(card);
      }
      const chart = renderNLChart(result.evidence, result.chart);
      if (result.catalog_answer) {
        const answer = node("article", undefined, "workspace-card analytics-summary");
        answer.append(node("h3", "Catalog answer"), node("p", result.catalog_answer.answer),
          node("p","Evidence comes from catalog metadata.", "scale-note"));
        if (result.catalog_answer.sources?.length) answer.append(tableFromRows(["Source", "Object", "Type", "Fields"],
          result.catalog_answer.sources.map((item) => [item.id,item.name,item.kind,item.fields?.join(", ") || ""])));
        out.append(answer);
      }
      if (result.evidence || (result.answer && !result.conversation && !result.enterprise && !result.catalog_answer)) {
        const summary = node("article", undefined, "workspace-card analytics-summary");
        summary.append(node("h3", "Results"));
        if (result.answer && !result.conversation && !result.enterprise) summary.append(node("p", result.answer));
        if (chart) summary.append(chart);
        if (result.evidence?.rows?.length) {
          const preview = result.evidence.rows.slice(0, 10);
          if (result.evidence.rows.length > preview.length) summary.append(node("p", `Showing the first ${preview.length} rows.`, "scale-note"));
          summary.append(tableFromRows(result.evidence.headers || ["Result"], preview));
        } else if (result.evidence && !result.conversation) {
          summary.append(node("p", "No matching records."));
        }
        out.append(summary);
      }
      const command = result.mongosh || result.sql;
      if (command) {
        const query = node("article", undefined, "workspace-card analytics-query");
        query.append(node("h3", result.mongosh ? "MongoDB command · mongosh" : `SQL · ${result.dialect || "auto"}`), node("pre", command));
        if (result.conversation?.parameters?.length) {
          query.append(node("p", `Bound parameters · ${JSON.stringify(result.conversation.parameters)}`, "scale-note"));
        }
        out.append(query);
      }
      const diagnostics = node("article", undefined, "workspace-card analytics-diagnostics");
      diagnostics.append(node("h3", "Query details"));
      out.append(diagnostics);
      if (result.intent_checks?.length) {
        const checks = node("div", undefined, "workspace-card");
        const list = node("ul");
        for (const check of result.intent_checks) {
          list.append(node("li", `${check.passed ? "Matched" : "Needs review"} · ${check.requirement}`));
        }
        checks.append(node("h4", "Query intent checks"), list);
        diagnostics.append(checks);
      }
      if (result.fixture_checks?.length) {
        const passed = result.fixture_checks.some((check) => check.status === "passed");
        const details = node("details", undefined, "workspace-card");
        const link = node("button", "Open SQL correctness tests");
        link.type = "button";
        link.dataset.workspaceTarget = "tab-scale";
        link.dataset.workspaceFocus = "sql-fixtures-title";
        details.append(node("summary", passed && !result.clarify_question ? "Passed the synthetic SQL check" : "Synthetic SQL check needs review"),
          fixtureResults(result.fixture_checks));
        const actions = node("div", undefined, "report-actions");
        actions.append(link);
        diagnostics.append(details, actions);
      }
      if (result.session_id && nlForm.elements.session_id) {
        nlForm.elements.session_id.value = result.session_id;
        updateNLSessionLabel(result.session_id);
      }
      renderNLTurnHistory(result.turns);
      if (window.AnalyzerUI?.engineCapabilityBanner && result.engine_capability) {
        const banner = window.AnalyzerUI.engineCapabilityBanner(node, result.engine_capability, "nl_analytics");
        if (banner) diagnostics.append(banner);
      }
      if (result.mode === "degraded") {
        diagnostics.append(node("p", "This connector supports schema and glossary lookups.", "scale-note"));
      }
      if (result.confidence != null || result.ambiguous) {
        const badge = node("p", `Link confidence: ${result.confidence != null ? (Number(result.confidence) * 100).toFixed(0) + "%" : "n/a"}${result.ambiguous ? " · ambiguous — confirm before run" : ""}`, "scale-note");
        diagnostics.append(badge);
      }
      if (result.query_shape) {
        diagnostics.append(node("p", `Query shape: ${result.query_shape}. ${result.query_shape_reason || ""}`, "scale-note"));
      }
      if (result.pipeline?.length) {
        diagnostics.append(node("h4", "Research pipeline"));
        diagnostics.append(tableFromRows(
          ["Step", "Detail"],
          result.pipeline.map((step) => [step.role, step.detail || ""]),
        ));
      }
      if (result.predicted_skeleton || result.sql_skeleton) {
        diagnostics.append(node("h4", "SQL skeleton"));
        if (result.predicted_skeleton) diagnostics.append(node("p", `Predicted: ${result.predicted_skeleton}`, "scale-note"));
        if (result.sql_skeleton) diagnostics.append(node("pre", result.sql_skeleton));
      }
      if (result.cross_reads?.length) {
        diagnostics.append(node("h4", "One question, connected sources"));
        for (const read of result.cross_reads) {
          const card = node("article", undefined, "workspace-card");
          card.append(node("h4", `${read.database || read.engine || "Source"} · ${read.object || ""}`));
          card.append(node("p", read.note || read.status || "", "scale-note"));
          if (read.command) card.append(node("pre", read.command));
          if (read.rows?.length) card.append(tableFromRows(read.headers, read.rows));
          diagnostics.append(card);
        }
      }
      if (result.schema_routes?.length) {
        diagnostics.append(node("h4", "Database route"));
        diagnostics.append(tableFromRows(
          ["Database", "Engine", "Score", "Open", "Tables"],
          result.schema_routes.map((route) => [
            route.database || route.snapshot || "",
            route.engine || "",
            Number(route.score || 0).toFixed(1),
            route.current ? "yes" : "",
            (route.tables || []).join(", "),
          ]),
        ));
      }
      diagnostics.append(node("h4", "Schema links"));
      diagnostics.append(tableFromRows(
        ["Table", "Columns", "Samples", "FKs", "Score", "Conf"],
        (result.schema_links || []).map((hit) => [
          hit.table,
          (hit.columns || []).join(", "),
          (hit.samples || []).slice(0, 4).join(", "),
          (hit.foreign_keys || []).join(", "),
          hit.score,
          hit.confidence != null ? `${(Number(hit.confidence) * 100).toFixed(0)}%` : "",
        ]),
      ));
      if (result.decomposition?.length) {
        diagnostics.append(node("h4", "Sub-questions"));
        diagnostics.append(tableFromRows(
          ["Step", "Sub-question", "Focus"],
          result.decomposition.map((step) => [step.step, step.question, step.focus || ""]),
        ));
      }
      if (result.examples_used?.length) {
        diagnostics.append(node("h4", "Examples used"));
        diagnostics.append(tableFromRows(
          ["Question", "Masked SQL", "Skeleton", "Score"],
          result.examples_used.map((ex) => [ex.question, ex.masked_sql || ex.sql || "", ex.skeleton || "", Number(ex.score || 0).toFixed(2)]),
        ));
      }
      if (result.plan) {
        diagnostics.append(node("h4", "Report plan"), node("pre", JSON.stringify(result.plan, null, 2)));
      }
      if (result.explain_notes?.length) {
        diagnostics.append(node("h4", "Query plan checks"));
        const list = node("ul");
        for (const note of result.explain_notes.slice(0, 6)) list.append(node("li", note));
        diagnostics.append(list);
      }
      if (result.corrections?.length) {
        diagnostics.append(node("h4", "Draft attempts"));
        diagnostics.append(tableFromRows(
          ["Attempt", "Role", "Status", "Detail"],
          result.corrections.map((item) => [item.attempt, item.role || "", item.status, item.detail || ""]),
        ));
      }
      if (result.compressed_context) {
        diagnostics.append(node("h4", "Retrieved context"), node("pre", result.compressed_context));
      }
      if (window.AnalyzerUI?.groundingPanel) {
        diagnostics.append(window.AnalyzerUI.groundingPanel(node, {
          schemaLinks: result.schema_links,
          glossary: result.glossary,
          hits: result.hits,
          evidence: result.evidence,
          used: (result.used_objects || result.schema_links || []).map((hit) => hit.table || hit).filter(Boolean),
          open: true,
        }));
      } else if (window.AnalyzerUI?.attachTrust) {
        window.AnalyzerUI.attachTrust(node, diagnostics, {
          lines: ["NL analytics classifies the question, selects tables, drafts from a SQL skeleton, and retries from the database error.", "Ambiguous links clarify before run unless Force run is enabled."],
          open: true,
        });
      }
    }

    async function callNLAnalytics(action, extra = {}) {
      const status = get("nl-analytics-status");
      if (analyticsBusy) throw new Error("A query is already running.");
      const data = Object.fromEntries(new FormData(nlForm));
      if (!schema?.snapshot_id) {
        status.textContent = "Inspect a source first.";
        return null;
      }
      const payload = {
        action,
        snapshot_id: schema.snapshot_id,
        question: data.question,
        dialect: data.dialect || undefined,
        session_id: data.session_id || undefined,
        force_run: Boolean(nlForm.elements.force_run?.checked),
        compare_fixture: Boolean(nlForm.elements.compare_fixture?.checked),
        ...reportSource,
        ...extra,
      };
      status.textContent = action === "link" ? "Linking schema…" : action === "plan" ? "Drafting plan…" : "Running NL analytics…";
      analyticsBusy = true;
      runButton.disabled = true;
      analyticsResults.setAttribute("aria-busy", "true");
      try {
        const result = await post("/nl-analytics", payload);
        if (schema?.snapshot_id !== payload.snapshot_id || nlForm.elements.question.value.trim() !== payload.question.trim()) {
          status.textContent = "The question or source changed. Submit it again to get current results.";
          return null;
        }
        renderNLResults(result, payload);
        if (!get("panel-nl-analytics").hidden && (action !== "link" || result.conversation || result.enterprise)) analyticsResults.focus();
        return result;
      } finally {
        analyticsBusy = false;
        runButton.disabled = false;
        analyticsResults.removeAttribute("aria-busy");
      }
    }

    nlForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const status = analyticsStatus;
      const mode = nlForm.elements.action?.value || "guided";
      try {
        if (mode === "guided") {
          const result = await callNLAnalytics("link");
          if (!result) return;
          if (result.conversation || result.enterprise) {
            get("nl-link-confirm").hidden = true;
            status.textContent = result.conversation?.message || result.answer;
            return;
          }
          showNLLinkConfirm(result.schema_links || [], result);
          status.textContent = result.ambiguous
            ? "Ambiguous links — confirm tables carefully, then plan or run."
            : "Select tables to allow, then Confirm & plan or Confirm & run.";
          return;
        }
        get("nl-link-confirm").hidden = true;
        const result = await callNLAnalytics(mode === "ask" ? "ask" : mode);
        if (!result) return;
        if (result.ambiguous && !result.conversation && !result.enterprise && !result.evidence && !result.sql && !result.mongosh) {
          status.textContent = "Clarification required before run.";
          showNLLinkConfirm(result.schema_links || [], result);
          return;
        }
        status.textContent = result?.allow_list_reject ? "Allow-list rejected the plan." :
          result?.clarify_question && !result?.plan ? "Clarification required." : "NL analytics complete.";
      } catch (error) {
        status.textContent = error.message;
      }
    });

    async function confirmGuided(action) {
      const status = get("nl-analytics-status");
      const allowed = selectedAllowedTables();
      if (!allowed.length) {
        status.textContent = "Select at least one confirmed table.";
        return;
      }
      try {
        const result = await callNLAnalytics(action, { allowed_tables: allowed });
        if (!result) return;
        if (result?.allow_list_reject) {
          status.textContent = "Allow-list rejected — adjust confirmed tables.";
          return;
        }
        if (result?.clarify_question && !result?.plan) {
          status.textContent = "Clarification required.";
          return;
        }
        status.textContent = action === "plan" ? "Plan ready. Confirm & run when ready." : "NL analytics complete.";
      } catch (error) {
        status.textContent = error.message;
      }
    }

    document.getElementById("nl-confirm-plan")?.addEventListener("click", () => confirmGuided("plan"));
    document.getElementById("nl-confirm-run")?.addEventListener("click", () => confirmGuided("ask"));
    document.getElementById("nl-analytics-continue")?.addEventListener("click", () => {
      if (!nlForm.elements.session_id?.value) {
        analyticsStatus.textContent = "Start a session first, then continue with a follow-up question.";
        return;
      }
      nlForm.requestSubmit(runButton);
    });
    document.getElementById("nl-analytics-new-session")?.addEventListener("click", () => {
      if (nlForm.elements.session_id) nlForm.elements.session_id.value = "";
      updateNLSessionLabel("");
      renderNLTurnHistory([]);
      get("nl-link-confirm").hidden = true;
      showNLAllowReject(null);
      showNLClarify(null);
      get("nl-analytics-results")?.replaceChildren();
      get("nl-analytics-status").textContent = "Started a new session.";
    });
    updateNLSessionLabel(nlForm.elements.session_id?.value || "");
  }

  function renderEmbeddingStatus(indexes) {
    const body = get("retrieval-index-status-body");
    if (!body) return;
    body.replaceChildren();
    if (!indexes?.length) {
      body.append(node("p", "No managed embedding indexes yet. Seed schema or run hybrid search after indexing.", "scale-note"));
      return;
    }
    const grid = node("div", undefined, "embedding-status-grid");
    for (const item of indexes) {
      const card = node("article", undefined, "ops-card");
      card.append(
        node("h4", item.name || item.id),
        node("p", `Model ${item.model || "keyword"} · ${item.chunks || 0} chunks`),
        node("p", item.created ? `Created ${new Date(Number(item.created) * 1000).toLocaleString()}` : "Ready", "scale-note"),
      );
      const actions = node("div", undefined, "report-actions");
      const use = node("button", "Use in playground");
      use.type = "button";
      use.addEventListener("click", () => {
        const form = document.getElementById("retrieval-ai-form");
        if (form?.elements?.index_id) form.elements.index_id.value = item.id;
        if (form?.elements?.name) form.elements.name.value = item.name || "";
        if (form?.elements?.action) form.elements.action.value = "search";
        get("retrieval-ai-status").textContent = `Selected index ${item.id}.`;
      });
      const reindex = node("button", "Reindex");
      reindex.type = "button";
      reindex.addEventListener("click", async () => {
        await runRetrievalReindex(item.id, item.name);
      });
      actions.append(use, reindex);
      card.append(actions);
      grid.append(card);
    }
    body.append(grid);
  }

  async function refreshEmbeddingStatus() {
    const status = get("retrieval-ai-status");
    try {
      const result = await post("/retrieval-ai", { action: "list" });
      renderEmbeddingStatus(result.indexes || []);
      if (status) status.textContent = `${(result.indexes || []).length} embedding index(es).`;
      return result.indexes || [];
    } catch (error) {
      if (status) status.textContent = error.message;
      return [];
    }
  }

  async function runRetrievalReindex(indexId, name) {
    const status = get("retrieval-ai-status");
    if (!schema?.snapshot_id) {
      status.textContent = "Inspect a source first.";
      return;
    }
    const ok = window.AnalyzerUI?.confirmWrite
      ? await window.AnalyzerUI.confirmWrite({
        title: "Confirm embedding reindex",
        detail: "Reindex replaces the selected managed embedding index with a fresh schema + glossary seed.",
        payload: { action: "reindex", index_id: indexId, name },
        confirmLabel: "Reindex",
      })
      : window.confirm("Reindex managed embeddings?");
    if (!ok) {
      status.textContent = "Reindex cancelled.";
      return;
    }
    status.textContent = "Reindexing embeddings…";
    try {
      const result = await post("/retrieval-ai", {
        action: "reindex",
        snapshot_id: schema.snapshot_id,
        index_id: indexId || undefined,
        name: name || undefined,
      });
      const form = document.getElementById("retrieval-ai-form");
      if (result.index_id && form?.elements?.index_id) form.elements.index_id.value = result.index_id;
      status.textContent = `Reindexed ${result.chunks || 0} chunks (${result.index_id || "ok"}).`;
      await refreshEmbeddingStatus();
    } catch (error) {
      status.textContent = error.message;
    }
  }

  document.getElementById("retrieval-refresh-indexes")?.addEventListener("click", () => {
    void refreshEmbeddingStatus();
  });
  document.getElementById("retrieval-reindex")?.addEventListener("click", () => {
    const form = document.getElementById("retrieval-ai-form");
    void runRetrievalReindex(form?.elements?.index_id?.value, form?.elements?.name?.value);
  });

  const retrievalForm = document.getElementById("retrieval-ai-form");
  if (retrievalForm) {
    retrievalForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const status = get("retrieval-ai-status");
      const out = get("retrieval-ai-results");
      const data = Object.fromEntries(new FormData(retrievalForm));
      if (!schema?.snapshot_id && data.action !== "list") {
        status.textContent = "Inspect a source first.";
        return;
      }
      if (data.action === "reindex") {
        await runRetrievalReindex(data.index_id, data.name);
        return;
      }
      status.textContent = "Running retrieval AI…";
      out.replaceChildren();
      try {
        const filter = {};
        for (const part of String(data.filter || "").split(",")) {
          const trimmed = part.trim();
          if (!trimmed) continue;
          const eq = trimmed.indexOf("=");
          if (eq <= 0) continue;
          filter[trimmed.slice(0, eq).trim()] = trimmed.slice(eq + 1).trim();
        }
        const result = await post("/retrieval-ai", {
          action: data.action || "search",
          snapshot_id: schema?.snapshot_id,
          name: data.name || undefined,
          index_id: data.index_id || undefined,
          query: data.query || undefined,
          keyword: data.keyword || undefined,
          filter: Object.keys(filter).length ? filter : undefined,
        });
        if (window.AnalyzerUI?.engineCapabilityBanner && result.engine_capability) {
          const banner = window.AnalyzerUI.engineCapabilityBanner(node, result.engine_capability, "retrieval");
          if (banner) out.append(banner);
        }
        if (result.index_id && retrievalForm.elements.index_id) retrievalForm.elements.index_id.value = result.index_id;
        if (result.indexes?.length) {
          renderEmbeddingStatus(result.indexes);
          out.append(node("h3", "Indexes"), tableFromRows(
            ["ID", "Name", "Model", "Chunks"],
            result.indexes.map((item) => [item.id, item.name, item.model, item.chunks]),
          ));
        }
        if (result.hits?.length) {
          out.append(node("h3", `Hybrid playground · re-rank (${result.mode || "hybrid"})`));
          const playground = node("div", undefined, "hybrid-playground");
          for (const hit of result.hits) {
            const card = node("article", undefined, "ops-card");
            card.append(
              node("h4", `${hit.kind || "chunk"} · ${hit.source || "unknown"}`),
              node("p", `Re-rank ${Number(hit.score || 0).toFixed(3)} · vector ${Number(hit.vector_score || 0).toFixed(3)} · FTS ${Number(hit.fts_score || hit.keyword_score || 0).toFixed(3)} · SQL ${Number(hit.sql_score || 0).toFixed(3)}`, "scale-note"),
              node("p", hit.content || ""),
            );
            playground.append(card);
          }
          out.append(playground);
          out.append(tableFromRows(
            ["Source", "Kind", "Re-rank", "Vector", "FTS", "SQL", "Content"],
            result.hits.map((hit) => [
              hit.source,
              hit.kind,
              Number(hit.score || 0).toFixed(3),
              Number(hit.vector_score || 0).toFixed(3),
              Number(hit.fts_score || hit.keyword_score || 0).toFixed(3),
              Number(hit.sql_score || 0).toFixed(3),
              hit.content,
            ]),
          ));
        }
        if (result.compressed_context) out.append(node("h3", "Compressed RAG context"), node("pre", result.compressed_context));
        if (result.nodes?.length) {
          out.append(node("h3", "Schema graph"));
          out.append(tableFromRows(["Node", "Kind"], result.nodes.slice(0, 30).map((item) => [item.label, item.kind])));
          out.append(tableFromRows(
            ["From", "To", "Label"],
            (result.edges || []).slice(0, 40).map((edge) => [edge.source, edge.target, edge.label || ""]),
          ));
        }
        if (window.AnalyzerUI?.groundingPanel && result.hits?.length) {
          out.append(window.AnalyzerUI.groundingPanel(node, {
            title: "What grounded this retrieval?",
            hits: result.hits,
            used: result.used_objects || [],
            open: true,
          }));
        }
        if (result.chunks) {
          status.textContent = `Indexed ${result.chunks} chunks (${result.mode || "ok"}).`;
          await refreshEmbeddingStatus();
        } else status.textContent = "Retrieval complete.";
      } catch (error) {
        status.textContent = error.message;
      }
    });
  }

  async function postAutonomousDecision(action, { kind, title, payload, playbookId }) {
    return post("/autonomous-ops", {
      action,
      snapshot_id: schema?.snapshot_id,
      kind,
      title,
      playbook_id: playbookId || payload?.playbook_id || undefined,
      payload: payload || {},
      ...reportSource,
    });
  }

  function opsDecisionCard({ kind, title, gain, detail, payload, playbookId }) {
    const card = node("article", undefined, "ops-card");
    card.append(node("p", kind, "direction-kicker"), node("h4", title));
    if (gain) card.append(node("p", gain, "estimated-gain"));
    if (detail) card.append(node("p", detail));
    const actions = node("div", undefined, "report-actions");
    const approve = node("button", "Approve");
    const ignore = node("button", "Ignore");
    approve.type = "button";
    approve.className = "workspace-connections";
    ignore.type = "button";
    approve.addEventListener("click", async () => {
      const ok = window.AnalyzerUI?.confirmWrite
        ? await window.AnalyzerUI.confirmWrite({
          title: "Confirm write / DDL",
          detail: `Approve ${kind}: ${title}. Persists the decision and queues a human-confirmed rehearsal path — nothing is applied until Change center confirms.`,
          payload,
          confirmLabel: "Approve",
        })
        : window.confirm(`Approve ${title}?`);
      if (!ok) {
        get("autonomous-ops-status").textContent = "Approval cancelled.";
        return;
      }
      try {
        const result = await postAutonomousDecision("approve", { kind, title, payload, playbookId });
        card.classList.add("ops-card-approved");
        approve.disabled = true;
        ignore.disabled = true;
        get("autonomous-ops-status").textContent = result.summary || `Approved ${kind}: ${title}. Run re-measure next.`;
      } catch (error) {
        get("autonomous-ops-status").textContent = error.message;
      }
    });
    ignore.addEventListener("click", async () => {
      try {
        const result = await postAutonomousDecision("ignore", { kind, title, payload, playbookId });
        card.classList.add("ops-card-ignored");
        approve.disabled = true;
        ignore.disabled = true;
        get("autonomous-ops-status").textContent = result.summary || `Ignored ${kind}: ${title}.`;
      } catch (error) {
        get("autonomous-ops-status").textContent = error.message;
      }
    });
    actions.append(approve, ignore);
    card.append(actions);
    return card;
  }

  function fingerprintChart(workload) {
    const wrap = node("div", undefined, "fingerprint-chart workspace-card");
    wrap.append(node("h3", `Workload fingerprint · ${workload.label || "mixed"}`));
    const chart = node("div", undefined, "fingerprint-bars");
    const series = [
      ["Read", workload.read_heavy],
      ["Write", workload.write_heavy],
      ["Join", workload.join_heavy],
      ["Scan", workload.scan_heavy],
    ];
    for (const [label, value] of series) {
      const row = node("div", undefined, "fingerprint-row");
      const bar = node("div", undefined, "fingerprint-bar");
      const fill = node("span");
      fill.style.width = `${Math.max(4, Math.round(Number(value || 0) * 100))}%`;
      bar.append(fill);
      row.append(node("strong", label), bar, node("span", `${Math.round(Number(value || 0) * 100)}%`));
      chart.append(row);
    }
    wrap.append(chart);
    if (workload.hot_tables?.length) wrap.append(node("p", "Hot tables: " + workload.hot_tables.join(", "), "scale-note"));
    if (workload.templates?.length) wrap.append(node("p", "Templates: " + workload.templates.join(", "), "scale-note"));
    return wrap;
  }

  function renderDryRunPlan(plan) {
    const book = node("div", undefined, "dry-run-playbook workspace-card");
    book.append(
      node("h3", `Dry-run · ${plan.playbook_id || plan.title || "playbook"}`),
      node("p", plan.title || ""),
      node("p", plan.applied ? "Applied" : "Not applied (dry-run only)", "scale-note"),
      node("p", plan.notes || "", "scale-note"),
    );
    if (plan.steps?.length) {
      const list = node("ol", undefined, "rca-steps");
      for (const step of plan.steps) list.append(node("li", step));
      book.append(node("h5", "Steps"), list);
    }
    if (plan.commands?.length) {
      book.append(node("h5", "Commands (rehearsal)"), node("pre", plan.commands.join("\n")));
    }
    book.append(node("p", `Risk: ${plan.risk || "n/a"} · Approval: ${plan.approval || "human-confirm"} · Rollback: ${plan.rollback || "n/a"}`, "scale-note"));
    const actions = node("div", undefined, "report-actions");
    const approve = node("button", "Approve playbook");
    approve.type = "button";
    approve.className = "workspace-connections";
    approve.addEventListener("click", async () => {
      try {
        const result = await postAutonomousDecision("approve", {
          kind: "Repair",
          title: plan.title || plan.playbook_id,
          playbookId: plan.playbook_id,
          payload: plan,
        });
        get("autonomous-ops-status").textContent = result.summary || "Playbook approved. Run re-measure.";
      } catch (error) {
        get("autonomous-ops-status").textContent = error.message;
      }
    });
    const change = node("button", "Open Change center");
    change.type = "button";
    change.addEventListener("click", () => {
      document.querySelector('[data-workspace-target="tab-operations"]')?.click();
    });
    actions.append(approve, change);
    book.append(actions);
    return book;
  }

  function renderReMeasure(rm) {
    const wrap = node("div", undefined, "workspace-card remeasure-panel");
    wrap.append(node("h3", `Re-measure · ${rm.loop_stage || "closed loop"}`));
    wrap.append(node("p", rm.notes || ""));
    wrap.append(node("p", `Approved: ${rm.approved_count ?? 0} · Ignored: ${rm.ignored_count ?? 0} · Improved: ${rm.improved ? "yes" : "not yet"}`, "scale-note"));
    wrap.append(tableFromRows(
      ["Metric", "Before", "After", "Delta"],
      [
        ["p95_scan_ms", rm.before?.p95_scan_ms, rm.after?.p95_scan_ms, rm.delta?.p95_scan_ms],
        ["join_rows_estimate_error", rm.before?.join_rows_estimate_error, rm.after?.join_rows_estimate_error, rm.delta?.join_rows_estimate_error],
        ["ops_score", rm.before?.ops_score, rm.after?.ops_score, rm.delta?.ops_score],
        ["scan_heavy", rm.before?.scan_heavy, rm.after?.scan_heavy, rm.delta?.scan_heavy],
      ],
    ));
    return wrap;
  }

  function anomalyTimeline(anomalies, agents, repairs) {
    const wrap = node("div", undefined, "anomaly-timeline");
    wrap.append(node("h3", "Anomaly timeline · RCA + dry-run playbook"));
    for (const item of anomalies) {
      const entry = node("article", undefined, "timeline-entry");
      entry.append(
        node("p", `${item.severity || "info"} · ${item.kind}`, "direction-kicker"),
        node("h4", item.detail || item.kind),
        node("p", item.metric ? `${item.metric}: observed ${item.observed ?? "—"} vs baseline ${item.baseline ?? "—"}` : "", "scale-note"),
      );
      const rca = node("ol", undefined, "rca-steps");
      const steps = (item.agents?.length ? item.agents : agents || []).slice(0, 4);
      for (const agent of steps) {
        rca.append(node("li", `${agent.role}: ${agent.finding} (${Number(agent.confidence || 0).toFixed(2)})`));
      }
      if (!steps.length) rca.append(node("li", "No multi-agent findings yet — run diagnose."));
      entry.append(node("h5", "RCA steps"), rca);
      const playbooks = (item.repairs?.length ? item.repairs : repairs || []).slice(0, 3);
      for (const repair of playbooks) {
        const book = node("div", undefined, "dry-run-playbook");
        book.append(
          node("h5", `Repair playbook · ${repair.playbook_id || repair.title}`),
          node("p", repair.steps || ""),
          node("p", `Risk: ${repair.risk || "n/a"} · Approval: ${repair.approval || "human-confirm"} · Rollback: ${repair.rollback || "n/a"}`, "scale-note"),
        );
        if (repair.commands?.length) book.append(node("pre", repair.commands.join("\n")));
        const actions = node("div", undefined, "report-actions");
        const dryRun = node("button", "Dry-run");
        dryRun.type = "button";
        dryRun.addEventListener("click", async () => {
          const ok = window.AnalyzerUI?.confirmWrite
            ? await window.AnalyzerUI.confirmWrite({
              title: "Confirm dry-run playbook",
              detail: `${repair.title} — shows commands without applying.`,
              payload: repair,
              confirmLabel: "Dry-run",
            })
            : window.confirm(repair.title);
          if (!ok) return;
          try {
            const result = await post("/autonomous-ops", {
              action: "dry-run",
              snapshot_id: schema?.snapshot_id,
              playbook_id: repair.playbook_id,
              title: repair.title,
              ...reportSource,
            });
            get("autonomous-ops-status").textContent = result.summary || `Dry-run ready for ${repair.title}.`;
            if (result.dry_run) {
              const host = get("autonomous-ops-results");
              host.append(renderDryRunPlan(result.dry_run));
            }
          } catch (error) {
            get("autonomous-ops-status").textContent = error.message;
          }
        });
        const approve = node("button", "Approve");
        approve.type = "button";
        approve.className = "workspace-connections";
        approve.addEventListener("click", async () => {
          try {
            const result = await postAutonomousDecision("approve", {
              kind: "Repair",
              title: repair.title,
              playbookId: repair.playbook_id,
              payload: repair,
            });
            get("autonomous-ops-status").textContent = result.summary || "Repair approved.";
          } catch (error) {
            get("autonomous-ops-status").textContent = error.message;
          }
        });
        const ignore = node("button", "Ignore");
        ignore.type = "button";
        ignore.addEventListener("click", async () => {
          try {
            const result = await postAutonomousDecision("ignore", {
              kind: "Repair",
              title: repair.title,
              playbookId: repair.playbook_id,
              payload: repair,
            });
            get("autonomous-ops-status").textContent = result.summary || "Repair ignored.";
          } catch (error) {
            get("autonomous-ops-status").textContent = error.message;
          }
        });
        actions.append(dryRun, approve, ignore);
        book.append(actions);
        entry.append(book);
      }
      wrap.append(entry);
    }
    return wrap;
  }

  const autonomousForm = document.getElementById("autonomous-ops-form");
  if (autonomousForm) {
    autonomousForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const status = get("autonomous-ops-status");
      const out = get("autonomous-ops-results");
      const data = Object.fromEntries(new FormData(autonomousForm));
      if (!schema?.snapshot_id && data.action !== "history") {
        status.textContent = "Inspect a source first.";
        return;
      }
      status.textContent = "Running autonomous ops…";
      out.replaceChildren();
      try {
        const result = await post("/autonomous-ops", {
          action: data.action || "overview",
          snapshot_id: schema?.snapshot_id,
          sql: data.sql || undefined,
          metric: data.metric || undefined,
          playbook_id: data.playbook_id || undefined,
          ...reportSource,
        });
        if (window.AnalyzerUI?.engineCapabilityBanner && result.engine_capability) {
          const banner = window.AnalyzerUI.engineCapabilityBanner(node, result.engine_capability, "autonomous_ops");
          if (banner) out.append(banner);
        }
        if (result.summary) out.append(node("p", result.summary));
        if (result.next_step) out.append(node("p", `Next: ${result.next_step}`, "scale-note"));
        if (result.workload) out.append(fingerprintChart(result.workload));
        if (result.workload_match) out.append(node("p", result.workload_match.detail, "scale-note"));
        if (result.important_knobs?.length) {
          out.append(node("p", `Knobs that matter: ${result.important_knobs.join(", ")}`, "scale-note"));
        }
        if (result.knobs?.length) {
          out.append(node("h3", "Knob advisor"));
          const grid = node("div", undefined, "ops-card-grid");
          for (const item of result.knobs) {
            grid.append(opsDecisionCard({
              kind: "Knob",
              title: `${item.name}: ${item.current || "?"} → ${item.suggested}`,
              gain: item.estimated_gain || `Confidence ${Number(item.confidence || 0).toFixed(2)}`,
              detail: item.rationale,
              payload: item,
            }));
          }
          out.append(grid);
        }
        if (result.indexes?.length) {
          out.append(node("h3", "Index advisor"));
          const grid = node("div", undefined, "ops-card-grid");
          for (const item of result.indexes) {
            grid.append(opsDecisionCard({
              kind: `Index · ${item.action}`,
              title: `${item.table} (${(item.columns || []).join(", ")})`,
              gain: item.estimated_gain || item.priority,
              detail: item.reason,
              payload: item,
            }));
          }
          out.append(grid);
        }
        if (result.views?.length) {
          out.append(node("h3", "View advisor"));
          const grid = node("div", undefined, "ops-card-grid");
          for (const item of result.views) {
            grid.append(opsDecisionCard({
              kind: `View · ${item.priority || "medium"}`,
              title: item.name,
              gain: item.estimated_gain || item.priority,
              detail: `${item.purpose} Tradeoff: ${item.tradeoff || "n/a"}. Tables: ${(item.tables || []).join(", ")}`,
              payload: item,
            }));
          }
          out.append(grid);
        }
        if (result.cardinality?.length) {
          out.append(node("h3", "Learned cardinality"));
          out.append(tableFromRows(
            ["Expression", "Estimate", "Method", "Confidence", "Notes"],
            result.cardinality.map((item) => [item.expression, item.estimate, item.method, Number(item.confidence || 0).toFixed(2), item.notes || ""]),
          ));
        }
        if (result.rewrites?.length) {
          out.append(node("h3", "Rewrite / hints"));
          const grid = node("div", undefined, "ops-card-grid");
          for (const item of result.rewrites) {
            grid.append(opsDecisionCard({
              kind: `Rewrite · ${item.technique}`,
              title: item.technique,
              gain: item.safe ? "Safe auto-suggest" : "Needs human-confirm",
              detail: [item.rationale, item.rewritten, item.explain_before ? `Plan before:\n${item.explain_before}` : "", item.explain_after ? `Plan after:\n${item.explain_after}` : "", item.explain_note || ""].filter(Boolean).join("\n\n"),
              payload: item,
            }));
          }
          out.append(grid);
        }
        if (result.dry_run) out.append(renderDryRunPlan(result.dry_run));
        if (result.re_measure) out.append(renderReMeasure(result.re_measure));
        if (result.anomalies?.length) {
          out.append(anomalyTimeline(result.anomalies, result.agents, result.repairs));
        } else {
          if (result.agents?.length) {
            out.append(node("h3", "Multi-agent RCA"));
            out.append(tableFromRows(
              ["Role", "Finding", "Confidence", "Evidence"],
              result.agents.map((item) => [item.role, item.finding, Number(item.confidence || 0).toFixed(2), (item.evidence || []).join("; ")]),
            ));
          }
          if (result.repairs?.length) {
            out.append(anomalyTimeline([{ kind: "repair", severity: "info", detail: "Repair playbooks", repairs: result.repairs }], result.agents, result.repairs));
          }
        }
        if (result.physical_design?.length) {
          out.append(node("h3", "Workload physical design"));
          const grid = node("div", undefined, "ops-card-grid");
          for (const item of result.physical_design) {
            grid.append(opsDecisionCard({
              kind: item.kind,
              title: item.target,
              gain: item.benefit,
              detail: `${item.detail} Cost: ${item.cost}`,
              payload: item,
            }));
          }
          out.append(grid);
        }
        if (result.decisions?.length) {
          out.append(node("h3", "Decisions (Approve / Ignore)"));
          out.append(tableFromRows(
            ["Decision", "Kind", "Title", "Playbook", "When"],
            result.decisions.map((item) => [item.decision, item.kind, item.title, item.playbook || "", item.created_at || ""]),
          ));
        }
        if (result.history?.length) {
          out.append(node("h3", "History"));
          out.append(tableFromRows(
            ["Kind", "ID", "Snapshot", "Updated", "Detail"],
            result.history.map((item) => [item.kind, item.id, item.snapshot || "", item.updated || "", item.detail || item.severity || ""]),
          ));
        }
        if (window.AnalyzerUI?.attachTrust) {
          window.AnalyzerUI.attachTrust(node, out, {
            lines: [
              "AI4DB flow: fingerprint → match a stored workload → advise (knobs/indexes/views/optimizer hints) → anomaly RCA → repair playbooks.",
              "Approve / Ignore persist decisions. Optimizer hints and knob changes stay unapplied until you run them. Dry-run shows commands without applying.",
            ],
            open: true,
          });
        }
        status.textContent = result.summary || "Autonomous ops complete.";
      } catch (error) {
        status.textContent = error.message;
      }
    });
  }

  const dataDBAForm = document.getElementById("data-dba-agents-form");
  if (dataDBAForm) {
    async function postDataDBADecision(action, { kind, title, payload }) {
      return post("/data-dba-agents", {
        action,
        snapshot_id: schema?.snapshot_id,
        kind,
        title,
        payload: payload || {},
        ...reportSource,
      });
    }

    function dataDBADecisionCard({ kind, title, gain, detail, payload }) {
      const card = node("article", undefined, "ops-card");
      card.append(node("p", kind, "direction-kicker"), node("h4", title));
      if (gain) card.append(node("p", gain, "estimated-gain"));
      if (detail) card.append(node("p", detail));
      const actions = node("div", undefined, "report-actions");
      const approve = node("button", "Approve");
      const ignore = node("button", "Ignore");
      approve.type = "button";
      approve.className = "workspace-connections";
      ignore.type = "button";
      approve.addEventListener("click", async () => {
        const ok = window.AnalyzerUI?.confirmWrite
          ? await window.AnalyzerUI.confirmWrite({
            title: "Confirm Data/DBA approval",
            detail: `Approve ${kind}: ${title}. Records human intent only — agents do not apply DDL/DML.`,
            payload,
            confirmLabel: "Approve",
          })
          : window.confirm(`Approve ${title}?`);
        if (!ok) {
          get("data-dba-agents-status").textContent = "Approval cancelled.";
          return;
        }
        try {
          const result = await postDataDBADecision("approve", { kind, title, payload });
          card.classList.add("ops-card-approved");
          approve.disabled = true;
          ignore.disabled = true;
          get("data-dba-agents-status").textContent = result.summary || `Approved ${kind}: ${title}.`;
        } catch (error) {
          get("data-dba-agents-status").textContent = error.message;
        }
      });
      ignore.addEventListener("click", async () => {
        try {
          const result = await postDataDBADecision("ignore", { kind, title, payload });
          card.classList.add("ops-card-ignored");
          approve.disabled = true;
          ignore.disabled = true;
          get("data-dba-agents-status").textContent = result.summary || `Ignored ${kind}: ${title}.`;
        } catch (error) {
          get("data-dba-agents-status").textContent = error.message;
        }
      });
      actions.append(approve, ignore);
      card.append(actions);
      return card;
    }

    dataDBAForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const status = get("data-dba-agents-status");
      const out = get("data-dba-agents-results");
      const data = Object.fromEntries(new FormData(dataDBAForm));
      if (!schema?.snapshot_id && data.action !== "history") {
        status.textContent = "Inspect a source first.";
        return;
      }
      status.textContent = "Running Data/DBA agents…";
      out.replaceChildren();
      try {
        const result = await post("/data-dba-agents", {
          action: data.action || "run",
          mode: data.mode || "full",
          snapshot_id: schema?.snapshot_id,
          question: data.question || undefined,
          ...reportSource,
        });
        if (result.summary) out.append(node("p", result.summary));
        if (result.next_step) out.append(node("p", `Next: ${result.next_step}`, "scale-note"));
        if (result.run_id) out.append(node("p", `Run: ${result.run_id}`, "scale-note"));
        if (result.plan?.length) {
          out.append(node("h3", "Planner checklist"));
          const list = node("ol");
          for (const step of result.plan) {
            list.append(node("li", `${step.title} · ${step.role}: ${step.status}${step.detail ? " — " + step.detail : ""}`));
          }
          out.append(list);
        }
        if (result.agents?.length) {
          out.append(node("h3", "Agent roles"));
          out.append(tableFromRows(
            ["Role", "Status", "Confidence", "Finding"],
            result.agents.map((item) => [item.role, item.status, Number(item.confidence || 0).toFixed(2), item.finding || ""]),
          ));
        }
        if (result.prep?.length) {
          out.append(node("h3", "Prep / clean proposals"));
          const grid = node("div", undefined, "ops-card-grid");
          for (const item of result.prep) {
            grid.append(dataDBADecisionCard({
              kind: `${item.kind}${item.question_aware ? " · question-aware" : ""}`,
              title: `${item.table}.${item.column || "*"} · ${item.action}`,
              gain: item.priority || `Confidence ${Number(item.confidence || 0).toFixed(2)}`,
              detail: item.detail,
              payload: item,
            }));
          }
          out.append(grid);
        }
        if (result.ops) {
          out.append(node("h3", "Monitor / repair (autonomous ops)"));
          if (result.ops.summary) out.append(node("p", result.ops.summary));
          if (result.ops.anomalies?.length) {
            out.append(anomalyTimeline(result.ops.anomalies, result.ops.agents, result.ops.repairs));
          } else if (result.ops.repairs?.length) {
            out.append(anomalyTimeline([{ kind: "repair", severity: "info", detail: "Repair playbooks", repairs: result.ops.repairs }], result.ops.agents, result.ops.repairs));
          }
          const openOps = node("button", "Open Autonomous ops");
          openOps.type = "button";
          openOps.addEventListener("click", () => {
            document.querySelector('[data-workspace-target="tab-autonomous-ops"]')?.click();
          });
          out.append(openOps);
        }
        if (result.report) {
          out.append(node("h3", "Agent report"));
          out.append(node("pre", result.report));
        }
        if (result.investigation?.answer) {
          out.append(node("h3", "Investigation answer"));
          out.append(node("p", result.investigation.answer));
          if (result.investigation.sql) out.append(node("pre", result.investigation.sql));
        }
        if (result.decisions?.length) {
          out.append(node("h3", "Decisions"));
          out.append(tableFromRows(
            ["Decision", "Kind", "Title", "When"],
            result.decisions.map((item) => [item.decision, item.kind, item.title, item.created_at || ""]),
          ));
        }
        if (result.history?.length) {
          out.append(node("h3", "History"));
          out.append(tableFromRows(
            ["Kind", "ID", "Mode", "Detail", "When"],
            result.history.map((item) => [item.kind, item.id, item.mode || "", item.detail || "", item.updated || ""]),
          ));
        }
        if (window.AnalyzerUI?.attachTrust) {
          window.AnalyzerUI.attachTrust(node, out, {
            lines: [
              "Data/DBA agents: planner → prep/clean workers → monitor/repair (reuses autonomous ops) → report (reuses investigation).",
              "Approve records human intent only; Dry-run / Change center still own apply paths.",
            ],
            open: true,
          });
        }
        status.textContent = result.summary || "Data/DBA agents complete.";
      } catch (error) {
        status.textContent = error.message;
      }
    });
  }

  const offlineCache = document.getElementById("offline-cache-snapshot");
  if (offlineCache) {
    offlineCache.addEventListener("click", async () => {
      const status = get("offline-cache-status");
      if (!schema) {
        status.textContent = "Inspect a source to cache its catalog.";
        return;
      }
      try {
        const cache = await caches.open("database-analyzer-offline-v3");
        const payload = {
          snapshot_id: schema.snapshot_id,
          database: schema.database,
          engine: schema.engine,
          objects: (schema.objects || []).slice(0, 200).map((item) => ({ name: item.name, kind: item.kind })),
          saved_at: new Date().toISOString(),
        };
        await cache.put("/offline-catalog.json", new Response(JSON.stringify(payload), {
          headers: { "Content-Type": "application/json" },
        }));
        if (navigator.serviceWorker?.controller) {
          navigator.serviceWorker.controller.postMessage({ type: "cache-catalog", payload });
        }
        status.textContent = "Catalog snapshot cached for offline resume.";
      } catch (error) {
        status.textContent = error.message;
      }
    });
  }
})();
