const healthControls = {
  check: document.getElementById("check-health"),
  monitor: document.getElementById("monitor-health"),
  explain: document.getElementById("explain-health"),
};

const healthMetricLabels = {
  page_count: "Database pages", page_size: "Bytes per page", freelist_count: "Free pages",
  Threads_connected: "Open connections", Threads_running: "Running threads", Slow_queries: "Slow queries since reset",
  Uptime: "Uptime in seconds", Aborted_connects: "Failed connection attempts since reset",
  numbackends: "Database connections", xact_commit: "Committed transactions", xact_rollback: "Rolled-back transactions",
  deadlocks: "Deadlocks since reset", temp_bytes: "Temporary bytes written",
  collections: "Collections", objects: "Documents", storageSize: "Allocated storage bytes", indexSize: "Index bytes",
};

let healthSource;
let healthReadings = [];
let healthTimer;
let healthMonitoring = false;
let healthRequest;
let healthExplaining = false;
let healthCatalog;
let healthHistoryRun = 0;
let healthToggleRun = 0;

function setHealthSource(source, catalog) {
  clearTimeout(healthTimer);
  healthRequest?.abort();
  healthRequest = undefined;
  healthMonitoring = false;
  healthHistoryRun++;
  healthToggleRun++;
  healthExplaining = false;
  healthSource = source;
  healthCatalog = catalog;
  healthReadings = [];
  const fixture = source?.engine.startsWith("demo");
  const metadataOnly = connectors.some(connector => connector.id === catalog?.engine && connector.mode === "metadata");
  healthControls.check.disabled = healthControls.monitor.disabled = !source || fixture || metadataOnly;
  healthControls.monitor.textContent = "Start monitoring";
  healthControls.explain.disabled = true;
  get("health-status").textContent = metadataOnly ? "This connector currently supports metadata inspection."
    : fixture
    ? "Connect a live database or choose a large scale fixture to monitor it."
    : source ? "Run a check or start the server monitor."
      : "Reconnect the database to check its health.";
  get("health-stats").replaceChildren();
  get("health-history-table").replaceChildren();
  get("health-history").hidden = true;
  get("health-history-chart").hidden = true;
  get("health-ai-status").textContent = "";
  get("health-explanation").hidden = true;
  get("health-explanation").textContent = "";
  get("health-alerts").replaceChildren();
  get("health-events").replaceChildren();
  get("health-last-success").textContent = "";
  delete get("health-status").dataset.state;
  get("health-policy").hidden = !catalog?.source_id || fixture;
  if (catalog?.source_id && !fixture) restoreHealthHistory(catalog);
}

async function restoreHealthHistory(catalog, loadPolicy = true) {
  const run = ++healthHistoryRun;
  clearTimeout(healthTimer);
  try {
    const history = await getJSON(`/health-history?snapshot_id=${encodeURIComponent(catalog.snapshot_id)}`);
    if (healthCatalog !== catalog || run !== healthHistoryRun) return;
    if (loadPolicy) {
      const form = get("health-policy");
      form.elements.latency_ms.value = history.policy.latency_ms;
      form.elements.failures.value = history.policy.failures;
    }
    healthMonitoring = history.monitoring;
    healthControls.monitor.disabled = !healthSource && !healthMonitoring;
    healthControls.monitor.textContent = healthMonitoring ? "Stop monitoring" : "Start monitoring";
    const merged = new Map([...history.samples, ...healthReadings].map((reading) => [reading.checked_at, reading]));
    healthReadings = [...merged.values()].sort((a, b) => Date.parse(a.checked_at) - Date.parse(b.checked_at)).slice(-60);
    if (healthReadings.length) renderHealth(healthReadings.at(-1));
    get("health-last-success").textContent = history.last_success
      ? "Last successful check " + new Date(history.last_success).toLocaleString() : "No successful check recorded.";
    get("health-events").replaceChildren(...history.events.map((event) =>
      node("li", new Date(event.checked_at).toLocaleString() + " · " + event.message)));
  } catch (error) {
    if (healthCatalog === catalog && run === healthHistoryRun) get("health-status").textContent = error.message;
  } finally {
    if (healthCatalog === catalog && run === healthHistoryRun && healthMonitoring) {
      healthTimer = setTimeout(() => restoreHealthHistory(catalog, false), 5000);
    }
  }
}

document.getElementById("health-policy").addEventListener("submit", async (event) => {
  event.preventDefault();
  const form = event.currentTarget;
  const catalog = healthCatalog;
  if (!catalog?.source_id) return;
  try {
    await post("/health-policy", {
      snapshot_id: catalog.snapshot_id,
      latency_ms: form.elements.latency_ms.valueAsNumber,
      failures: form.elements.failures.valueAsNumber,
    });
    if (catalog === healthCatalog) get("health-status").textContent = "Thresholds saved. They apply to new checks.";
  } catch (error) { if (catalog === healthCatalog) get("health-status").textContent = error.message; }
});

function healthTable(headings, entries) {
  const table = node("table");
  const header = table.createTHead().insertRow();
  for (const heading of headings) header.append(node("th", heading));
  const body = table.createTBody();
  for (const entry of entries) {
    const row = body.insertRow();
    for (const value of entry) row.insertCell().textContent = value;
  }
  return table;
}

function renderHealth(sample) {
  const number = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 });
  const time = new Date(sample.checked_at).toLocaleTimeString();
  const latency = (reading) => reading.status === "reachable" ? `${number.format(reading.latency_ms)} ms` : "—";
  get("health-status").dataset.state = sample.status === "reachable" ? "success" : "warning";
  get("health-status").textContent = sample.status === "reachable"
    ? `Reachable · ${latency(sample)} probe · ${time}` +
      (sample.stats_available ? (sample.engine === "mysql" ? " · Server-wide metrics" : "") : " · Statistics unavailable")
    : `Connection check failed · ${time}. The source may be unavailable, busy, or rejecting the connection.`;
  const stats = Object.entries(sample.stats ?? {}).map(([key, value]) => [
    healthMetricLabels[key] ?? key, number.format(value),
  ]);
  get("health-stats").replaceChildren(...(stats.length ? [healthTable(["Metric", "Value"], stats)] : []));
  get("health-alerts").replaceChildren(...(sample.alerts ?? []).map((alert) => node("li", alert)));
  get("health-history").hidden = false;
  const trend = healthReadings.map((reading) => [
    new Date(reading.checked_at).toLocaleTimeString(), reading.status === "reachable" ? reading.latency_ms : null,
  ]);
  drawReportChart({ chart: "line", chart_rows: trend.length > 1 ? trend.length : 0, rows: trend },
    get("health-history-chart"), get("health-history-legend"));
  get("health-history-table").replaceChildren(healthTable(["Time", "Connection", "Probe"], [...healthReadings].reverse().map((reading) => [
    new Date(reading.checked_at).toLocaleTimeString(), reading.status === "reachable" ? "Reachable" : "Check failed",
    latency(reading),
  ])));
  healthControls.explain.disabled = healthExplaining;
}

async function readHealth() {
  if (!healthSource || healthRequest) return;
  const request = new AbortController();
  healthRequest = request;
  healthControls.check.disabled = true;
  try {
    const response = await fetch("/health", {
      method: "POST",
      headers: { "Content-Type": "application/json", ...workspaceHeaders() },
      body: JSON.stringify(healthSource),
      signal: request.signal,
    });
    const result = await response.json();
    if (healthRequest !== request) return;
    if (!response.ok) throw new Error(result.error);
    healthReadings = [...healthReadings.slice(-59), result];
    renderHealth(result);
    if (healthCatalog?.source_id) restoreHealthHistory(healthCatalog, false);
  } catch (error) {
    if (healthRequest === request) get("health-status").textContent = error.message;
  } finally {
    if (healthRequest === request) {
      healthRequest = undefined;
      healthControls.check.disabled = false;

    }
  }
}

healthControls.check.addEventListener("click", readHealth);
healthControls.monitor.addEventListener("click", async () => {
  const catalog = healthCatalog;
  if (!catalog?.source_id) return;
  const run = ++healthToggleRun;
  const enabled = !healthMonitoring;
  healthHistoryRun++;
  clearTimeout(healthTimer);
  healthControls.monitor.disabled = true;
  try {
    await post("/health-monitor", { ...healthSource, snapshot_id: catalog.snapshot_id, enabled });
    if (run !== healthToggleRun) return;
    healthMonitoring = enabled;
    healthControls.monitor.textContent = enabled ? "Stop monitoring" : "Start monitoring";
    get("health-status").textContent = enabled ? "Server monitor started." : "Server monitor stopped.";
    await restoreHealthHistory(catalog, false);
  } catch (error) {
    if (run === healthToggleRun) {
      get("health-status").textContent = error.message;
      if (healthMonitoring) healthTimer = setTimeout(() => restoreHealthHistory(catalog, false), 5000);
    }
  } finally {
    if (run === healthToggleRun) healthControls.monitor.disabled = !healthSource && !healthMonitoring;
  }
});

const desktopAlerts = document.getElementById("health-notifications");
if ("Notification" in globalThis && Notification.permission === "default") {
  desktopAlerts.hidden = false;
  desktopAlerts.addEventListener("click", async () => {
    await Notification.requestPermission();
    desktopAlerts.hidden = Notification.permission !== "default";
  });
}

let seenHealthEvent;
async function pollHealthEvents() {
  try {
    const events = await getJSON("/health-events");
    const latest = events[0];
    if (!latest) { seenHealthEvent ??= 0; return; }
    const notice = get("health-notice");
    if (seenHealthEvent === undefined || latest.id > seenHealthEvent) {
      notice.textContent = latest.label + " · " + latest.message + " " + new Date(latest.checked_at).toLocaleString();
      notice.hidden = false;
    }
    for (const event of [...events].reverse()) {
      if (seenHealthEvent === undefined || event.id <= seenHealthEvent) continue;
      if ("Notification" in globalThis && Notification.permission === "granted") {
        try {
          new Notification(event.label, { body: event.message, tag: "database-health-" + event.id });
        } catch { /* The in-app notice and event history are still available. */ }
      }
    }
    seenHealthEvent = latest.id;
  } catch { /* Retry on the next poll. */ }
  finally { setTimeout(pollHealthEvents, 5000); }
}

window.addEventListener("DOMContentLoaded", pollHealthEvents);

healthControls.explain.addEventListener("click", async () => {
  const source = healthSource;
  const samples = healthReadings.slice(-6);
  if (!samples.length) return;
  healthExplaining = true;
  healthControls.explain.disabled = true;
  get("health-ai-status").textContent = "Requesting an explanation of recent readings…";
  try {
    const result = await post("/health-explain", { samples });
    if (source !== healthSource) return;
    const explanation = get("health-explanation");
    explanation.textContent = result.answer;
    explanation.hidden = false;
    get("health-ai-status").textContent = "";
  } catch (error) {
    if (source === healthSource) get("health-ai-status").textContent = error.message;
  } finally {
    if (source === healthSource) {
      healthExplaining = false;
      healthControls.explain.disabled = false;
    }
  }
});
