(() => {
  function tableFromRows(headers, rows) {
    const wrap = node("div", undefined, "table-wrap");
    const table = node("table");
    const head = table.createTHead().insertRow();
    for (const label of headers) head.append(node("th", label));
    const body = table.createTBody();
    for (const row of rows) {
      const tr = body.insertRow();
      for (const value of row) tr.append(node("td", value ?? ""));
    }
    wrap.append(table);
    return wrap;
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
      if (!schema?.snapshot_id) {
        status.textContent = "Inspect a source first.";
        return;
      }
      status.textContent = "Building governed context pack…";
      try {
        const result = await post("/ai-context-export", {
          snapshot_id: schema.snapshot_id,
          format: "both",
        });
        out.textContent = result.markdown || JSON.stringify(result, null, 2);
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
    nlForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const status = get("nl-analytics-status");
      const out = get("nl-analytics-results");
      const data = Object.fromEntries(new FormData(nlForm));
      if (!schema?.snapshot_id) {
        status.textContent = "Inspect a source first.";
        return;
      }
      status.textContent = "Running NL analytics…";
      out.replaceChildren();
      try {
        const result = await post("/nl-analytics", {
          action: data.action || "ask",
          snapshot_id: schema.snapshot_id,
          question: data.question,
          dialect: data.dialect || undefined,
          session_id: data.session_id || undefined,
          ...reportSource,
        });
        if (result.session_id && nlForm.elements.session_id) nlForm.elements.session_id.value = result.session_id;
        out.append(node("h3", "Schema links"));
        out.append(tableFromRows(
          ["Table", "Columns", "FKs", "Score"],
          (result.schema_links || []).map((hit) => [hit.table, (hit.columns || []).join(", "), (hit.foreign_keys || []).join(", "), hit.score]),
        ));
        if (result.sql) out.append(node("h3", `SQL (${result.dialect || "auto"})`), node("pre", result.sql));
        if (result.corrections?.length) {
          out.append(node("h3", "Self-correction loop"));
          out.append(tableFromRows(
            ["Attempt", "Status", "Detail"],
            result.corrections.map((item) => [item.attempt, item.status, item.detail || ""]),
          ));
        }
        if (result.evidence?.rows) {
          out.append(node("h3", "Evidence"), tableFromRows(result.evidence.headers || ["col"], result.evidence.rows.slice(0, 10)));
        }
        if (result.answer) out.append(node("h3", "Answer"), node("p", result.answer));
        if (window.AnalyzerUI?.attachTrust) {
          window.AnalyzerUI.attachTrust(node, out, {
            lines: ["NL analytics used schema linking, glossary RAG when available, and a validated report path.", "Self-correction rewrites after observe failures or empty results."],
            open: true,
          });
        }
        status.textContent = "NL analytics complete.";
      } catch (error) {
        status.textContent = error.message;
      }
    });
  }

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
      status.textContent = "Running retrieval AI…";
      out.replaceChildren();
      try {
        const result = await post("/retrieval-ai", {
          action: data.action || "search",
          snapshot_id: schema?.snapshot_id,
          name: data.name || undefined,
          index_id: data.index_id || undefined,
          query: data.query || undefined,
          keyword: data.keyword || undefined,
        });
        if (result.index_id && retrievalForm.elements.index_id) retrievalForm.elements.index_id.value = result.index_id;
        if (result.indexes?.length) {
          out.append(node("h3", "Indexes"), tableFromRows(
            ["ID", "Name", "Model", "Chunks"],
            result.indexes.map((item) => [item.id, item.name, item.model, item.chunks]),
          ));
        }
        if (result.hits?.length) {
          out.append(node("h3", `Hits (${result.mode || "hybrid"})`));
          out.append(tableFromRows(
            ["Source", "Kind", "Score", "Content"],
            result.hits.map((hit) => [hit.source, hit.kind, Number(hit.score || 0).toFixed(3), hit.content]),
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
        if (result.chunks) status.textContent = `Indexed ${result.chunks} chunks (${result.mode || "ok"}).`;
        else status.textContent = "Retrieval complete.";
      } catch (error) {
        status.textContent = error.message;
      }
    });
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
          ...reportSource,
        });
        if (result.summary) out.append(node("p", result.summary));
        if (result.workload) {
          out.append(node("h3", "Workload fingerprint"));
          out.append(tableFromRows(
            ["Label", "Read", "Write", "Join", "Scan", "Hot tables"],
            [[
              result.workload.label,
              Number(result.workload.read_heavy || 0).toFixed(2),
              Number(result.workload.write_heavy || 0).toFixed(2),
              Number(result.workload.join_heavy || 0).toFixed(2),
              Number(result.workload.scan_heavy || 0).toFixed(2),
              (result.workload.hot_tables || []).join(", "),
            ]],
          ));
        }
        if (result.knobs?.length) {
          out.append(node("h3", "Knob tuning"));
          out.append(tableFromRows(
            ["Knob", "Current", "Suggested", "Confidence", "Rationale"],
            result.knobs.map((item) => [item.name, item.current || "", item.suggested, Number(item.confidence || 0).toFixed(2), item.rationale]),
          ));
        }
        if (result.indexes?.length) {
          out.append(node("h3", "Index advisor"));
          out.append(tableFromRows(
            ["Action", "Table", "Columns", "Priority", "Reason"],
            result.indexes.map((item) => [item.action, item.table, (item.columns || []).join(", "), item.priority, item.reason]),
          ));
        }
        if (result.views?.length) {
          out.append(node("h3", "Materialized view advisor"));
          out.append(tableFromRows(
            ["Name", "Tables", "Priority", "Purpose", "Tradeoff"],
            result.views.map((item) => [item.name, (item.tables || []).join(", "), item.priority, item.purpose, item.tradeoff]),
          ));
        }
        if (result.cardinality?.length) {
          out.append(node("h3", "Learned cardinality"));
          out.append(tableFromRows(
            ["Expression", "Estimate", "Method", "Confidence"],
            result.cardinality.map((item) => [item.expression, item.estimate, item.method, Number(item.confidence || 0).toFixed(2)]),
          ));
        }
        if (result.rewrites?.length) {
          out.append(node("h3", "Rewrite / hints"));
          out.append(tableFromRows(
            ["Technique", "Safe", "Approval", "Rationale", "Rewritten"],
            result.rewrites.map((item) => [item.technique, item.safe ? "yes" : "no", item.approval || "", item.rationale, item.rewritten]),
          ));
        }
        if (result.anomalies?.length) {
          out.append(node("h3", "Anomalies"));
          out.append(tableFromRows(
            ["Kind", "Severity", "Metric", "Observed", "Baseline", "Detail"],
            result.anomalies.map((item) => [item.kind, item.severity, item.metric || "", item.observed ?? "", item.baseline ?? "", item.detail]),
          ));
        }
        if (result.agents?.length) {
          out.append(node("h3", "Multi-agent diagnosis"));
          out.append(tableFromRows(
            ["Role", "Finding", "Confidence", "Evidence"],
            result.agents.map((item) => [item.role, item.finding, Number(item.confidence || 0).toFixed(2), (item.evidence || []).join("; ")]),
          ));
        }
        if (result.repairs?.length) {
          out.append(node("h3", "Repair suggestions"));
          out.append(tableFromRows(
            ["Title", "Priority", "Approval", "Risk", "Steps", "Rollback"],
            result.repairs.map((item) => [item.title, item.priority, item.approval, item.risk, item.steps, item.rollback]),
          ));
        }
        if (result.physical_design?.length) {
          out.append(node("h3", "Continuous physical design"));
          out.append(tableFromRows(
            ["Kind", "Target", "Priority", "Benefit", "Cost", "Approval"],
            result.physical_design.map((item) => [item.kind, item.target, item.priority, item.benefit, item.cost, item.approval]),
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
              "Autonomous ops uses the inspected catalog and workload fingerprint heuristics; suggestions are advisory.",
              "Repair playbooks require human confirmation before change-center rehearsal or production apply.",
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
