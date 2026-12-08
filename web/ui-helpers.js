/* Shared UI helpers for Database Analyzer (global scripts, no bundler). */
(function (global) {
  const SUPPORTED = new Set([
    "demo", "demo-mysql", "demo-postgresql", "demo-mongodb",
    "sqlite", "mysql", "mariadb", "postgresql", "mongodb",
  ]);
  const PREVIEW = new Set([
    "chroma", "turbopuffer", "hbase", "prometheus", "pinecone", "milvus",
  ]);

  function connectorMaturity(connector) {
    if (!connector) return { id: "preview", label: "Preview" };
    if (connector.demo || SUPPORTED.has(connector.id)) {
      return { id: "supported", label: "Supported" };
    }
    if (connector.mode === "compatible") {
      return { id: "preset", label: "SQL preset" };
    }
    if (connector.mode === "metadata" || PREVIEW.has(connector.id)) {
      return { id: connector.mode === "metadata" ? "metadata" : "preview",
        label: connector.mode === "metadata" ? "Metadata" : "Preview" };
    }
    return { id: "experimental", label: "Experimental" };
  }

  function aiCapabilityMaturity(capability) {
    if (!capability) return { id: "preview", label: "Preview AI" };
    const map = {
      full: "full",
      dialect: "dialect",
      heuristic: "heuristic",
      metadata: "metadata",
      preview: "preview",
      degraded: "degraded",
    };
    return {
      id: map[capability.maturity] || "preview",
      label: capability.maturity_label || "Preview AI",
      notes: capability.notes || "",
      family: capability.family || "",
      capability,
    };
  }

  function aiMaturityBadge(capability, nodeFn) {
    const maturity = aiCapabilityMaturity(capability);
    const badge = nodeFn("span", maturity.label, "maturity-badge maturity-ai maturity-" + maturity.id);
    badge.title = maturity.notes
      || (maturity.family ? `${maturity.family} engine AI surface` : "AI maturity for this engine");
    return badge;
  }

  function engineCapabilityBanner(nodeFn, capability, feature) {
    if (!capability) return null;
    const wrap = nodeFn("div", undefined, "engine-ai-capability");
    wrap.append(aiMaturityBadge(capability, nodeFn));
    const bits = [
      capability.id ? `Engine ${capability.id}` : "",
      capability.family ? `family ${capability.family}` : "",
      capability.query_language ? `query ${capability.query_language}` : "",
      feature && capability[feature] ? `${feature}: ${capability[feature]}` : "",
    ].filter(Boolean);
    if (bits.length) wrap.append(nodeFn("span", bits.join(" · "), "scale-note"));
    if (capability.notes) wrap.append(nodeFn("p", capability.notes, "scale-note"));
    if (capability.degraded_features?.length) {
      wrap.append(nodeFn("p", "Degraded: " + capability.degraded_features.join(", "), "scale-note"));
    }
    return wrap;
  }

  function maturityBadge(connector, nodeFn) {
    const maturity = connectorMaturity(connector);
    const badge = nodeFn("span", maturity.label, "maturity-badge maturity-" + maturity.id);
    badge.title = maturity.id === "supported"
      ? "Full inspect, reports, and AI workflows are exercised for this engine."
      : maturity.id === "preset"
        ? "Uses a compatible SQL driver preset; verify against your deployment."
        : maturity.id === "metadata"
          ? "Catalog/metadata browsing; reporting depth varies by engine."
          : "Early connector surface — treat as preview.";
    if (connector?.ai?.maturity_label) {
      badge.title += " AI: " + connector.ai.maturity_label + (connector.ai.notes ? " — " + connector.ai.notes : "");
    }
    return badge;
  }

  function trustLinesFromPayload({ evidence, plan, used, mode, masked, truncated, sql, excerpts } = {}) {
    const lines = [];
    if (masked) lines.push("Values sent to the model were masked for sensitive fields.");
    if (truncated || evidence?.limited) lines.push("Result preview is partial — the assistant saw a bounded row set.");
    if (sql) lines.push("A read-only query or retrieval step produced the evidence below.");
    if (excerpts?.length) lines.push(`${excerpts.length} document excerpts retrieved for grounding.`);
    if (plan && !evidence) lines.push("A structured plan was returned without tabular evidence.");
    if (!evidence && !plan && used?.length) lines.push("Answer grounded in inspected schema objects listed below.");
    if (!evidence && !plan && !used?.length && mode === "help") lines.push("Built-in product help — no database rows were queried.");
    if (!evidence && !plan && !used?.length && mode !== "help" && !excerpts?.length) {
      lines.push("No query evidence attached; verify against Explore tables or SQL Runner.");
    }
    return lines;
  }

  function trustPanel(nodeFn, {
    title = "Answer trust",
    lines = [],
    used,
    open = true,
  } = {}) {
    const details = nodeFn("details", undefined, "ai-trust");
    details.open = open;
    details.append(nodeFn("summary", title));
    for (const line of lines) {
      if (line) details.append(nodeFn("p", line, "ai-trust-line"));
    }
    if (used?.length) {
      details.append(nodeFn("p", "Schema consulted: " + used.join(", "), "schema-used"));
    }
    return details;
  }

  function attachTrust(nodeFn, target, options = {}) {
    const lines = options.lines || trustLinesFromPayload(options);
    const panel = trustPanel(nodeFn, {
      title: options.title || "Answer trust",
      lines,
      used: options.used,
      open: options.open ?? Boolean(options.evidence || options.excerpts?.length || options.sql),
    });
    target.append(panel);
    return panel;
  }

  function groundingPanel(nodeFn, {
    title = "What grounded this answer?",
    schemaLinks = [],
    glossary = [],
    sql,
    evidence,
    used = [],
    hits = [],
    open = true,
  } = {}) {
    const details = nodeFn("details", undefined, "ai-trust grounding-panel");
    details.open = open;
    details.append(nodeFn("summary", title));
    if (used?.length) details.append(nodeFn("p", "Schema consulted: " + used.join(", "), "ai-trust-line"));
    if (schemaLinks?.length) {
      details.append(nodeFn("p", "Schema links:", "ai-trust-line"));
      const list = nodeFn("ul", undefined, "grounding-list");
      for (const hit of schemaLinks.slice(0, 8)) {
        list.append(nodeFn("li", `${hit.table || hit.label || "object"}${(hit.columns || []).length ? " · " + hit.columns.join(", ") : ""}${hit.score != null ? " · score " + hit.score : ""}`));
      }
      details.append(list);
    }
    if (glossary?.length) {
      details.append(nodeFn("p", "Glossary / business rules:", "ai-trust-line"));
      const list = nodeFn("ul", undefined, "grounding-list");
      for (const term of glossary.slice(0, 6)) {
        list.append(nodeFn("li", `${term.label}${term.kind ? " (" + term.kind + ")" : ""}: ${term.definition || ""}`));
      }
      details.append(list);
    }
    if (hits?.length) {
      details.append(nodeFn("p", "Retrieval hits:", "ai-trust-line"));
      const list = nodeFn("ul", undefined, "grounding-list");
      for (const hit of hits.slice(0, 6)) {
        list.append(nodeFn("li", `${hit.kind || "chunk"}:${hit.source || "?"} · re-rank ${Number(hit.score || 0).toFixed(3)}`));
      }
      details.append(list);
    }
    if (sql) details.append(nodeFn("pre", sql));
    if (evidence?.rows?.length) {
      details.append(nodeFn("p", `${evidence.rows.length} evidence row(s) previewed${evidence.limited ? " (partial)" : ""}.`, "ai-trust-line"));
    }
    if (!used?.length && !schemaLinks?.length && !glossary?.length && !hits?.length && !sql && !evidence?.rows?.length) {
      details.append(nodeFn("p", "No grounding artifacts were attached to this reply.", "ai-trust-line"));
    }
    return details;
  }

  function policyBadgeTone(label) {
    const lower = String(label || "").toLowerCase();
    if (lower.includes("mask") || lower.includes("sensitive") || lower.includes("omitted")) return "safe";
    if (lower.includes("restricted") || lower.includes("policy note") || lower.includes("approved table")) return "warn";
    if (lower.includes("objects approved")) {
      const match = lower.match(/(\d+)\/(\d+)/);
      if (match && match[1] !== match[2]) return "warn";
      return "safe";
    }
    return "info";
  }

  function policyBadges(nodeFn, pack = {}) {
    const row = nodeFn("div", undefined, "policy-badge-row");
    const labels = (pack.policy_badges || []).length
      ? pack.policy_badges.slice(0, 8)
      : [
        "Sensitive columns omitted",
        pack.masked_columns ? `${pack.masked_columns} columns masked` : "",
        pack.masked_evidence ? "PII masked in descriptions" : "",
        (pack.glossary || []).length ? `${pack.glossary.length} glossary/rules` : "",
        (pack.objects || []).length
          ? `${pack.objects.filter((item) => item.approved).length}/${pack.objects.length} objects approved`
          : "",
        ...((pack.policy_notes || []).length ? pack.policy_notes.slice(0, 4) : ["Local policy: inspect-boundary only"]),
      ].filter(Boolean);
    for (const label of labels) {
      row.append(nodeFn("span", label, `policy-badge policy-${policyBadgeTone(label)}`));
    }
    return row;
  }

  function confirmWrite(options = {}) {
    const dialog = document.getElementById("write-confirm-dialog");
    const title = document.getElementById("write-confirm-title");
    const detail = document.getElementById("write-confirm-detail");
    const payload = document.getElementById("write-confirm-payload");
    const ok = document.getElementById("write-confirm-ok");
    const cancel = document.getElementById("write-confirm-cancel");
    if (!dialog || typeof dialog.showModal !== "function") {
      return Promise.resolve(window.confirm(options.detail || options.title || "Confirm this write/DDL action?"));
    }
    if (title) title.textContent = options.title || "Confirm write / DDL";
    if (detail) detail.textContent = options.detail || "This action can change database state. Review before continuing.";
    if (payload) {
      if (options.payload) {
        payload.hidden = false;
        payload.textContent = typeof options.payload === "string" ? options.payload : JSON.stringify(options.payload, null, 2);
      } else {
        payload.hidden = true;
        payload.textContent = "";
      }
    }
    if (ok) ok.textContent = options.confirmLabel || "Confirm";
    return new Promise((resolve) => {
      let settled = false;
      const finish = (value) => {
        if (settled) return;
        settled = true;
        ok?.removeEventListener("click", onOk);
        cancel?.removeEventListener("click", onCancel);
        dialog.removeEventListener("cancel", onCancel);
        if (dialog.open) dialog.close();
        resolve(value);
      };
      const onOk = () => finish(true);
      const onCancel = () => finish(false);
      ok?.addEventListener("click", onOk);
      cancel?.addEventListener("click", onCancel);
      dialog.addEventListener("cancel", onCancel);
      dialog.showModal();
    });
  }

  global.AnalyzerUI = {
    connectorMaturity, maturityBadge, aiCapabilityMaturity, aiMaturityBadge, engineCapabilityBanner,
    trustPanel, trustLinesFromPayload, attachTrust,
    groundingPanel, policyBadges, confirmWrite,
  };
})(window);
