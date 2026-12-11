const healthControls = {
  check: document.getElementById("check-health"),
  monitor: document.getElementById("monitor-health"),
  explain: document.getElementById("explain-health"),
};

const healthMetricLabels = {
  page_count: "Database pages", page_size: "Bytes per page", freelist_count: "Free pages",
  Threads_connected: "Open connections", Threads_running: "Running threads", Slow_queries: "Slow queries since reset",
  active_sessions: "Visible active sessions", active_users: "Visible active database users",
  running_slow_queries: "Visible queries running for at least 1 second",
  keys: "Keys", connected_clients: "Connected clients", used_memory: "Memory used (bytes)",
  Uptime: "Uptime in seconds", Aborted_connects: "Failed connection attempts since reset",
  numbackends: "Database connections", xact_commit: "Committed transactions", xact_rollback: "Rolled-back transactions",
  deadlocks: "Deadlocks since reset", temp_bytes: "Temporary bytes written",
  collections: "Collections", objects: "Documents", storageSize: "Allocated storage bytes", indexSize: "Index bytes",
  demo_tables: "Tables", demo_views: "Views", demo_rows: "Stored table rows",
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
let demoHealthSampleRun = 0;

function setHealthSource(source, catalog) {
  clearTimeout(healthTimer);
  healthRequest?.abort();
  healthRequest = undefined;
  healthMonitoring = false;
  healthHistoryRun++;
  healthToggleRun++;
  demoHealthSampleRun++;
  healthExplaining = false;
  healthSource = source;
  healthCatalog = catalog;
  const overview = get("analysis-overview");
  overview.replaceChildren();
  if (catalog?.objects) {
    const kinds = new Map();
    for (const object of catalog.objects) kinds.set(object.kind, (kinds.get(object.kind) ?? 0) + 1);
    overview.append(node("p", catalog.database));
    overview.append(healthTable(["Object type", "Count"], [...kinds]));
  } else overview.textContent = "Inspect a database to see its schema summary.";
  healthReadings = [];
  const fixture = Boolean(catalog?.demo_id);
  const metadataOnly = connectors.some(connector => connector.id === catalog?.engine && connector.mode === "metadata");
  healthControls.check.disabled = !source || metadataOnly;
  healthControls.check.textContent = fixture ? "Refresh demo data" : "Check now";
  healthControls.monitor.disabled = !source || fixture || metadataOnly;
  healthControls.monitor.textContent = "Start monitoring";
  healthControls.explain.disabled = true;
  get("health-status").textContent = metadataOnly ? "This connector currently supports metadata inspection."
    : fixture
    ? "Counts from the seeded demo dataset. Live monitoring is available for supported live databases."
    : source ? "Run a check or start the server monitor."
      : "Reconnect the database to check its health.";
  get("health-stats").replaceChildren();
  get("health-metric-note").textContent = "";
  get("demo-health-data").hidden = true;
  get("demo-health-rows").replaceChildren();
  get("demo-health-object").replaceChildren();
  get("demo-health-sample").replaceChildren();
  get("demo-health-sample-status").textContent = "";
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
  if (!get("panel-analysis").hidden) loadAnalysisHealth();
}

function loadAnalysisHealth() {
  if (!healthControls.check.disabled && !healthReadings.length && get("demo-health-data").hidden) readHealth();
}

async function loadDemoHealthSample() {
  if (!healthCatalog?.snapshot_id) return;
  const table = get("demo-health-object").value;
  if (!table) return;
  const run = ++demoHealthSampleRun;
  const status = get("demo-health-sample-status");
  const sample = get("demo-health-sample");
  sample.replaceChildren();
  status.textContent = "Loading sample records…";
  try {
    const result = await post("/table-page", {
      ...healthSource, snapshot_id: healthCatalog.snapshot_id, table, offset: 0, size: 25,
    });
    if (run !== demoHealthSampleRun) return;
    const rows = result.rows.slice(0, 5);
    if (rows.length) sample.append(reportResultTable({ ...result, rows }));
    status.textContent = rows.length ? "Showing " + rows.length + " sample records." : "No records in this demo object.";
  } catch (error) {
    if (run === demoHealthSampleRun) status.textContent = error.message;
  }
}

document.getElementById("demo-health-object").addEventListener("change", loadDemoHealthSample);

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
  get("health-metric-note").textContent = sample.engine === "postgresql" && sample.stats?.active_sessions !== undefined
    ? "Session and slow-query figures include activity visible to the connected account."
    : sample.engine === "mysql" && sample.stats?.Slow_queries !== undefined
      ? "Slow queries use the server’s configured threshold. Active sessions and users reflect what the connected account can see."
      : "";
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
    if (result.status === "fixture") {
      const number = new Intl.NumberFormat();
      get("health-status").textContent = "Counts from the seeded demo dataset. Live monitoring is available for supported live databases.";
      get("health-metric-note").textContent = "Demos have no live user sessions or slow-query history. Count times below are measured from the local demo queries.";
      get("health-stats").replaceChildren(healthTable(["Metric", "Value"],
        Object.entries(result.stats).map(([key, value]) => [healthMetricLabels[key] ?? key, number.format(value)])));
      get("demo-health-rows").replaceChildren(healthTable(["Object", "Type", "Rows or documents", "Count query"],
        result.demo_objects.map(({name, kind, rows, count_ms}) => [name, kind, number.format(rows), number.format(count_ms) + " ms"])));
      const chooser = get("demo-health-object");
      const selected = chooser.value;
      chooser.replaceChildren(...result.demo_objects.map(({ name }) => new Option(name, name)));
      const largest = result.demo_objects.reduce((best, object) =>
        !best || object.rows > best.rows ? object : best, null);
      chooser.value = selected || largest?.name || "";
      get("demo-health-data").hidden = false;
      loadDemoHealthSample();
      return;
    }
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

const notificationInbox = document.getElementById("notification-inbox");
const notificationButton = document.getElementById("open-notifications");
const notificationMarkRead = document.getElementById("notification-mark-read");
const notificationClear = document.getElementById("notification-clear");
let notificationReadKey;
let notificationClearKey;
let notificationReadThrough = 0;
let notificationClearedThrough = 0;
let inboxEvents = [];
let inboxLoaded = false;
let inboxPoll;
let inboxTimer;

function renderNotificationInbox() {
  const visible = inboxEvents.filter(event => event.id > notificationClearedThrough);
  const unread = visible.filter(event => event.id > notificationReadThrough).length;
  const badge = get("notification-count");
  badge.hidden = unread === 0;
  badge.textContent = String(unread);
  notificationButton.setAttribute("aria-label", unread ? "Notifications, " + unread + " unread" : "Notifications");
  notificationMarkRead.disabled = unread === 0;
  notificationClear.disabled = visible.length === 0;
  get("notification-status").textContent = visible.length
    ? (unread ? unread + " unread in the most recent 50 alerts." : "You’re caught up.")
    : notificationClearedThrough ? "Inbox cleared. New alerts will appear here." : "No health alerts or recoveries in this workspace yet.";
  get("notification-list").replaceChildren(...visible.map(event => {
    const item = node("li");
    item.toggleAttribute("data-unread", event.id > notificationReadThrough);
    const time = node("time", new Date(event.checked_at).toLocaleString());
    time.dateTime = event.checked_at;
    const name = node("strong", event.label);
    if (item.hasAttribute("data-unread")) name.append(node("span", " · Unread"));
    item.append(name, node("p", event.message), time);
    return item;
  }));
}

notificationButton.addEventListener("click", () => {
  notificationInbox.showModal();
  pollHealthEvents();
});
notificationInbox.addEventListener("click", event => {
  if (event.target.closest("[data-workspace-target]")) notificationInbox.close();
});
notificationMarkRead.addEventListener("click", () => {
  if (!inboxEvents.length) return;
  notificationReadThrough = Math.max(notificationReadThrough, inboxEvents[0].id);
  try { localStorage.setItem(notificationReadKey, String(notificationReadThrough)); } catch {}
  get("health-notice").hidden = true;
  renderNotificationInbox();
});
notificationClear.addEventListener("click", () => {
  if (!inboxEvents.length) return;
  notificationClearedThrough = Math.max(notificationClearedThrough, inboxEvents[0].id);
  try { localStorage.setItem(notificationClearKey, String(notificationClearedThrough)); } catch {}
  get("health-notice").hidden = true;
  renderNotificationInbox();
  notificationInbox.querySelector('button[type="submit"]').focus();
});
window.addEventListener("storage", event => {
  if (event.key === notificationReadKey) {
    notificationReadThrough = Math.max(notificationReadThrough, Number(event.newValue) || 0);
  } else if (event.key === notificationClearKey) {
    notificationClearedThrough = Math.max(notificationClearedThrough, Number(event.newValue) || 0);
    get("health-notice").hidden = true;
  } else return;
  if (!inboxLoaded) return;
  renderNotificationInbox();
});

let seenHealthEvent;
async function pollHealthEvents() {
  if (inboxPoll) return;
  clearTimeout(inboxTimer);
  inboxPoll = true;
  try {
    const events = await getJSON("/health-events");
    if (!inboxLoaded || events[0]?.id !== inboxEvents[0]?.id) {
      inboxEvents = events;
      inboxLoaded = true;
      renderNotificationInbox();
    }
    const latest = events[0];
    if (!latest) { seenHealthEvent ??= 0; return; }
    const notice = get("health-notice");
    if (seenHealthEvent !== undefined && latest.id > Math.max(seenHealthEvent, notificationClearedThrough)) {
      notice.textContent = latest.label + " · " + latest.message + " " + new Date(latest.checked_at).toLocaleString();
      notice.hidden = false;
    }
    for (const event of [...events].reverse()) {
      if (seenHealthEvent === undefined || event.id <= Math.max(seenHealthEvent, notificationClearedThrough)) continue;
      if ("Notification" in globalThis && Notification.permission === "granted") {
        try {
          new Notification(event.label, { body: event.message, tag: "database-health-" + event.id });
        } catch { /* The in-app notice and event history are still available. */ }
      }
    }
    seenHealthEvent = latest.id;
  } catch {
    if (!inboxLoaded) get("notification-status").textContent = "Could not load notifications. Retrying…";
  } finally {
    inboxPoll = false;
    inboxTimer = setTimeout(pollHealthEvents, 5000);
  }
}

window.addEventListener("DOMContentLoaded", () => {
  notificationReadKey = workspaceStorageKey("analyzer-notifications-read");
  notificationClearKey = workspaceStorageKey("analyzer-notifications-cleared");
  try {
    notificationReadThrough = Number(localStorage.getItem(notificationReadKey)) || 0;
    notificationClearedThrough = Number(localStorage.getItem(notificationClearKey)) || 0;
  } catch { /* Read status stays available in this tab. */ }
  pollHealthEvents();
});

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
    if (window.AnalyzerUI?.attachTrust) {
      const host = node("div");
      window.AnalyzerUI.attachTrust(node, host, {
        lines: [
          `Explanation uses ${samples.length} recent health readings.`,
          "No database rows were queried; values came from stored health samples.",
        ],
        open: true,
      });
      explanation.before(host);
    }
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
