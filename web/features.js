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
    investigationForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const status = get("investigation-status");
      const out = get("investigation-results");
      const data = Object.fromEntries(new FormData(investigationForm));
      if (!schema?.snapshot_id) {
        status.textContent = "Inspect a source first.";
        return;
      }
      status.textContent = "Running guided investigation…";
      out.replaceChildren();
      try {
        const result = await post("/investigation", {
          action: "start",
          snapshot_id: schema.snapshot_id,
          question: data.question,
          title: data.title || "Investigation",
        });
        const list = node("ol");
        for (const step of result.steps || []) {
          list.append(node("li", `${step.label}: ${step.status}${step.detail ? " — " + step.detail : ""}`));
        }
        out.append(node("h3", "Checklist"), list, node("h3", "Answer"), node("p", result.answer || ""));
        if (window.AnalyzerUI?.attachTrust) {
          window.AnalyzerUI.attachTrust(node, out, {
            lines: ["Guided investigation used schema retrieval and optional report evidence.", "Expand checkpoints to hand off after review."],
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
