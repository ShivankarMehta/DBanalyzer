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

  global.AnalyzerUI = { connectorMaturity, maturityBadge, trustPanel, trustLinesFromPayload, attachTrust };
})(window);
