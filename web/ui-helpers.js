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

  global.AnalyzerUI = { connectorMaturity, maturityBadge, trustPanel };
})(window);
