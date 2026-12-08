/* ES module slice: shared Answer trust helpers (also mirrored on window.AnalyzerUI). */
export function trustLinesFromPayload({ evidence, plan, used, mode, masked, truncated, sql, excerpts } = {}) {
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

export function attachTrustPanel(nodeFn, target, options = {}) {
  const api = globalThis.AnalyzerUI;
  if (!api?.trustPanel) return null;
  const panel = api.trustPanel(nodeFn, {
    title: options.title || "Answer trust",
    lines: options.lines || trustLinesFromPayload(options),
    used: options.used,
    open: options.open ?? true,
  });
  target.append(panel);
  return panel;
}

export function attachGroundingPanel(nodeFn, target, options = {}) {
  const api = globalThis.AnalyzerUI;
  if (!api?.groundingPanel) return null;
  const panel = api.groundingPanel(nodeFn, options);
  target.append(panel);
  return panel;
}

export function confirmWriteAction(options = {}) {
  return globalThis.AnalyzerUI?.confirmWrite?.(options) ?? Promise.resolve(false);
}
