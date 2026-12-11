const get = (id) => document.getElementById(id);
const connection = get("connection");
const question = get("question");
const aiSettings = get("ai-settings");
get("load-ai-audit").addEventListener("click", async event => {
  const button = event.currentTarget;
  const status = get("ai-audit-status");
  const results = get("ai-audit-results");
  button.disabled = true;
  status.textContent = "Loading audit history…";
  try {
    const entries = await post("/ai-audit", {});
    results.replaceChildren();
    if (entries.length) results.append(reportResultTable({
      headers: ["Time", "Event", "Details", "Outcome"],
      rows: entries.map(entry => [new Date(entry.created * 1000).toLocaleString(), entry.event, entry.detail, entry.outcome]),
    }));
    status.textContent = entries.length ? `Showing ${entries.length} recent entries.` : "No audit entries yet.";
  } catch (error) {
    status.textContent = error.message;
  } finally {
    button.disabled = false;
  }
});
const engine = connection.elements.engine;
let schema;
const activeLocalWorkspace = sessionStorage.getItem("analyzer-active-workspace") || "";

function workspaceHeaders() {
  return activeLocalWorkspace ? { "X-Analyzer-Workspace": activeLocalWorkspace } : {};
}

function workspaceStorageKey(key) {
  return activeLocalWorkspace ? key + ":" + activeLocalWorkspace : key;
}
const chatThreads = new Map();
let chatMode = "schema";
let savedAi;
let connectors = [];
let analysisJob;
let analysisReport = "";

const compactWorkspace = matchMedia("(max-width: 820px)");
const tabList = get("workspace-tabs");
const workspaceTools = get("workspace-tools");
const toolGroups = [...workspaceTools.querySelectorAll("[data-tool-area]")];
const workspaceTabs = [...workspaceTools.querySelectorAll('[role="tab"]')];
const sidebarButtons = [...tabList.querySelectorAll("button[data-workspace-target]")];
const mobileMenu = get("mobile-menu");
const mobileMenuToggle = get("mobile-menu-toggle");
const workspaceNav = get("workspace-nav");
const workspaceNavHome = workspaceNav.parentNode;
const workspaceBrand = get("workspace-brand");
const sidebarToggle = get("sidebar-toggle");

function setSidebarCollapsed(collapsed) {
  document.documentElement.toggleAttribute("data-sidebar-collapsed", collapsed);
  const label = collapsed ? "Expand sidebar" : "Collapse sidebar";
  sidebarToggle.setAttribute("aria-expanded", String(!collapsed));
  sidebarToggle.setAttribute("aria-label", label);
  sidebarToggle.title = label;
  for (const tab of sidebarButtons) {
    if (collapsed && !compactWorkspace.matches) tab.title = tab.textContent.trim();
    else tab.removeAttribute("title");
  }
}

let sidebarCollapsed = localStorage.getItem("analyzer-sidebar-collapsed") === "true";
sidebarToggle.addEventListener("click", () => {
  sidebarCollapsed = !sidebarCollapsed;
  localStorage.setItem("analyzer-sidebar-collapsed", String(sidebarCollapsed));
  setSidebarCollapsed(sidebarCollapsed);
});

function placeWorkspaceNavigation() {
  if (compactWorkspace.matches) {
    mobileMenuToggle.after(workspaceBrand);
    get("mobile-menu-content").append(workspaceNav);
  } else {
    if (mobileMenu.open) mobileMenu.close();
    workspaceNavHome.append(workspaceBrand, workspaceNav);
  }
  setSidebarCollapsed(sidebarCollapsed);
}

placeWorkspaceNavigation();
compactWorkspace.addEventListener("change", placeWorkspaceNavigation);

mobileMenuToggle.addEventListener("click", () => {
  if (mobileMenu.open) return;
  mobileMenu.showModal();
  mobileMenuToggle.setAttribute("aria-expanded", "true");
  (sidebarButtons.find(button => button.getAttribute("aria-current") === "page") ??
    sidebarButtons.find(button => button.hasAttribute("aria-current")) ?? sidebarButtons[0])?.focus();
});

mobileMenu.addEventListener("close", () => mobileMenuToggle.setAttribute("aria-expanded", "false"));
mobileMenu.addEventListener("click", (event) => {
  if (event.target === mobileMenu) mobileMenu.close();
});

const themeToggle = get("theme-toggle");
const assistantFloat = get("assistant-float");
const assistantLauncher = get("assistant-launcher");
const assistantRestore = get("assistant-restore");
let assistantDrag;
let suppressAssistantClick = false;

function placeAssistant(left, top, bounds = assistantFloat.getBoundingClientRect()) {
  const { width, height } = bounds;
  assistantFloat.classList.add("is-positioned");
  assistantFloat.style.left = Math.max(0, Math.min(left, document.documentElement.clientWidth - width)) + "px";
  assistantFloat.style.top = Math.max(0, Math.min(top, document.documentElement.clientHeight - height)) + "px";
}

assistantLauncher.addEventListener("pointerdown", event => {
  if (!event.isPrimary || event.button !== 0) return;
  const bounds = assistantFloat.getBoundingClientRect();
  suppressAssistantClick = false;
  assistantDrag = { id: event.pointerId, x: event.clientX, y: event.clientY, bounds, moved: false };
  assistantLauncher.setPointerCapture(event.pointerId);
});
assistantLauncher.addEventListener("pointermove", event => {
  if (assistantDrag?.id !== event.pointerId) return;
  const dx = event.clientX - assistantDrag.x;
  const dy = event.clientY - assistantDrag.y;
  if (!assistantDrag.moved && Math.hypot(dx, dy) < 6) return;
  assistantDrag.moved = true;
  assistantFloat.classList.add("is-dragging");
  const { bounds } = assistantDrag;
  placeAssistant(bounds.left + dx, bounds.top + dy, bounds);
});
for (const type of ["pointerup", "pointercancel", "lostpointercapture"]) {
  assistantLauncher.addEventListener(type, event => {
    if (assistantDrag?.id !== event.pointerId) return;
    suppressAssistantClick = assistantDrag.moved;
    assistantDrag = undefined;
    assistantFloat.classList.remove("is-dragging");
  });
}
assistantLauncher.addEventListener("click", event => {
  if (suppressAssistantClick && event.detail !== 0) {
    event.preventDefault();
    event.stopPropagation();
    suppressAssistantClick = false;
    return;
  }
  suppressAssistantClick = false;
  if (!schema && chatMode !== "help") {
    chatMode = "help";
    updateChatMode();
  }
  requestAnimationFrame(() => get("prompt").focus());
});
window.addEventListener("resize", () => {
  if (!assistantFloat.classList.contains("is-positioned") || !assistantFloat.getClientRects().length) return;
  const { left, top } = assistantFloat.getBoundingClientRect();
  placeAssistant(left, top);
});
get("assistant-dismiss").addEventListener("click", () => {
  assistantFloat.hidden = true;
  assistantRestore.hidden = false;
  assistantRestore.focus({ preventScroll: true });
});
assistantRestore.addEventListener("click", () => {
  assistantRestore.hidden = true;
  assistantFloat.hidden = false;
  assistantFloat.classList.remove("is-positioned");
  assistantFloat.style.removeProperty("left");
  assistantFloat.style.removeProperty("top");
  assistantLauncher.focus();
});

const themedImages = [...document.querySelectorAll("img[data-dark-src]")].map(image => ({
  image, light: image.getAttribute("src"), dark: image.dataset.darkSrc,
}));

function applyWorkspaceTheme(theme) {
  document.documentElement.dataset.theme = theme;
  document.querySelector('meta[name="color-scheme"]').content = theme;
  const label = theme === "light" ? "Switch to dark mode" : "Switch to light mode";
  themeToggle.setAttribute("aria-label", label);
  themeToggle.title = label;
  themeToggle.dataset.showSun = String(theme === "dark");
  const art = get("home-hero-art");
  const artwork = theme === "light" ? "/product-dashboard-light.webp" : "/product-dashboard.webp";
  if (art.getAttribute("src") !== artwork) art.setAttribute("src", artwork);
  for (const { image, light, dark } of themedImages) {
    const source = theme === "dark" ? dark : light;
    if (image.getAttribute("src") !== source) image.setAttribute("src", source);
  }
}
applyWorkspaceTheme(document.documentElement.dataset.theme);
themeToggle.addEventListener("click", () => {
  const theme = document.documentElement.dataset.theme === "light" ? "dark" : "light";
  applyWorkspaceTheme(theme);
  localStorage.setItem("analyzer-theme-preference", theme);
  refreshDashboardChartThemes();
  document.querySelectorAll("canvas").forEach(refreshCanvasChart);
});

const commandPalette = get("command-palette");
const commandSearch = get("command-search");
function renderCommands() {
  const query = commandSearch.value.trim().toLowerCase();
  const commands = workspaceTabs.filter(tab => {
    const area = tab.parentElement.getAttribute("aria-label");
    return !tab.hidden && (area + " " + tab.textContent + " " + (tab.dataset.search ?? "")).toLowerCase().includes(query);
  });
  const results = get("command-results");
  results.replaceChildren(...commands.map((tab) => {
    const button = node("button", tab.textContent);
    button.type = "button";
    button.addEventListener("click", () => {
      commandPalette.close();
      selectWorkspaceTab(tab);
      (tab.id === "tab-home" ? sidebarButtons[0] : tab).focus();
    });
    return button;
  }));
  if (!commands.length) results.append(node("p", "No matching sections."));
}
function openCommands() {
  if (commandPalette.open) return;
  commandSearch.value = "";
  renderCommands();
  commandPalette.showModal();
  commandSearch.focus();
}
get("open-command-palette").addEventListener("click", openCommands);
commandSearch.addEventListener("input", renderCommands);
commandSearch.addEventListener("keydown", (event) => {
  const first = get("command-results").querySelector("button");
  if (!first) return;
  if (event.key === "Enter") {
    event.preventDefault();
    first.click();
  } else if (event.key === "ArrowDown") {
    event.preventDefault();
    first.focus();
  }
});
document.addEventListener("keydown", (event) => {
  if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "k") {
    event.preventDefault();
    openCommands();
  }
});

const returnSectionButton = get("return-section");
const sectionHistory = [];
let currentSectionTab = get("tab-home");

function selectWorkspaceTab(selected, rememberPrevious = true) {
  if (!workspaceTabs.includes(selected) || selected.hidden) return;
  if (rememberPrevious && selected !== currentSectionTab) {
    sectionHistory.push(currentSectionTab);
    if (sectionHistory.length > 50) sectionHistory.shift();
  }
  currentSectionTab = selected;
  const previous = sectionHistory.at(-1);
  returnSectionButton.disabled = !previous && selected.id === "tab-home";
  returnSectionButton.title = previous ? "Return to " + previous.textContent.trim() : "Return to Home";
  const location = get("console-section");
  location.textContent = selected.textContent.trim();
  if (selected.dataset.tool) location.dataset.tool = selected.dataset.tool;
  else delete location.dataset.tool;
  const area = selected.parentElement.dataset.toolArea;
  workspaceTools.hidden = area === "home";
  for (const group of toolGroups) group.hidden = group.dataset.toolArea !== area;
  for (const button of sidebarButtons) {
    if (button.dataset.workspaceTarget === selected.id) button.setAttribute("aria-current", "page");
    else if (button.dataset.workspaceArea === area) button.setAttribute("aria-current", "true");
    else button.removeAttribute("aria-current");
  }
  for (const tab of workspaceTabs) {
    const active = tab === selected;
    tab.setAttribute("aria-selected", String(active));
    tab.tabIndex = active ? 0 : -1;
    get(tab.getAttribute("aria-controls")).hidden = !active;
  }
  if (compactWorkspace.matches) {
    if (mobileMenu.open) mobileMenu.close();
    window.scrollTo(0, 0);
  }
  if (selected.id === "tab-settings") {
    loadAIUsage();
    loadDatabaseContext();
  }
  if (selected.id === "tab-local-workspaces") loadLocalWorkspaces();
  if (selected.id === "tab-sharing") loadShareEmailSettings();
  if (selected.id === "tab-scale") {
    loadScaleResults();
    document.dispatchEvent(new Event("test-runs-opened"));
  }
  if (selected.id === "tab-analysis") loadAnalysisHealth();
  if (selected.id === "tab-transfer") refreshTransferHistory();
}

returnSectionButton.addEventListener("click", () => {
  const previous = sectionHistory.pop() ?? get("tab-home");
  selectWorkspaceTab(previous, false);
  window.scrollTo(0, 0);
  if (returnSectionButton.disabled) {
    const panel = get(previous.getAttribute("aria-controls"));
    panel.tabIndex = -1;
    panel.focus({ preventScroll: true });
  }
});

document.addEventListener("click", event => {
    const shortcut = event.target.closest?.("[data-workspace-target]");
    if (!shortcut) return;
    const tab = get(shortcut.dataset.workspaceTarget);
    if (!tab || tab.hidden) return;
    selectWorkspaceTab(tab);
    if (shortcut.dataset.documentEngine) {
      const target = documentUploadForm.elements.engine;
      if ([...target.options].some(option => option.value === shortcut.dataset.documentEngine && !option.disabled)) {
        target.value = shortcut.dataset.documentEngine;
        target.dispatchEvent(new Event("change"));
      }
    }
    if (shortcut.dataset.connectorChoice && connectors.some(item => item.id === shortcut.dataset.connectorChoice)) {
      engine.value = shortcut.dataset.connectorChoice;
      updateEngine();
    }
    const panel = get(tab.getAttribute("aria-controls"));
    const destination = shortcut.dataset.workspaceFocus && get(shortcut.dataset.workspaceFocus);
    if (destination) {
      destination.scrollIntoView({ block: "start" });
      destination.focus({ preventScroll: true });
      return;
    }
    window.scrollTo(0, 0);
    if (shortcut.dataset.workspaceArea && tab.id !== "tab-home") {
      tab.focus({ preventScroll: true });
      return;
    }
    panel.tabIndex = -1;
    panel.focus({ preventScroll: true });
});

workspaceTools.addEventListener("click", (event) => {
  if (workspaceTabs.includes(event.target)) selectWorkspaceTab(event.target);
});

function moveNavigationFocus(event, buttons, previousKey, nextKey, activate) {
  const index = buttons.indexOf(event.target);
  if (index < 0) return;
  let next;
  switch (event.key) {
    case nextKey: next = (index + 1) % buttons.length; break;
    case previousKey: next = (index + buttons.length - 1) % buttons.length; break;
    case "Home": next = 0; break;
    case "End": next = buttons.length - 1; break;
    default: return;
  }
  event.preventDefault();
  if (activate) selectWorkspaceTab(buttons[next]);
  buttons[next].focus();
}

tabList.addEventListener("keydown", event => {
  moveNavigationFocus(event, sidebarButtons, "ArrowUp", "ArrowDown", false);
});

workspaceTools.addEventListener("keydown", event => {
  const group = event.target.closest("[data-tool-area]");
  if (!group) return;
  const tabs = workspaceTabs.filter(tab => tab.parentElement === group && !tab.hidden);
  moveNavigationFocus(event, tabs, "ArrowLeft", "ArrowRight", true);
});

function node(tag, text, className) {
  const element = document.createElement(tag);
  if (text !== undefined) element.textContent = text;
  if (className) element.className = className;
  return element;
}

async function post(path, payload, signal) {
  const response = await fetch(path, {
    method: "POST",
    headers: { "Content-Type": "application/json", ...(["/local-workspaces", "/connector-workspace"].includes(path) ? {} : workspaceHeaders()) },
    body: JSON.stringify(payload),
    signal,
  });
  const result = await response.json();
  if (!response.ok) throw new Error(result.error);
  return result;
}

async function getJSON(path) {
  const response = await fetch(path, { headers: path === "/local-workspaces" ? {} : workspaceHeaders() });
  const result = await response.json();
  if (!response.ok) throw new Error(result.error);
  return result;
}

const demoRunButton = get("judge-demo-run");
const demoAIButton = get("judge-demo-ai");
let judgeDemoSnapshot;
let judgeDrillRun = 0;
const storeDemoSource = { engine: "demo", config: {} };
const storeDemoPlan = { table: "customer_order_counts", group: "customer_name", measure: "order_count", operation: "sum", chart: "bar", order: "value" };
let judgeQualityRun = 0;

document.addEventListener("DOMContentLoaded", () => {
  const picker = get("demo-lab-source");
  const dashboard = get("demo-lab-dashboard");
  const records = get("demo-lab-records");
  const status = get("demo-lab-status");
  const health = get("demo-lab-health");
  const quality = get("demo-lab-quality");
  const qualityResult = get("demo-lab-quality-result");
  const qualityExamples = {
    demo: ["customer_contacts", "email", "duplicate"],
    "demo-mysql": ["bin_stock", "last_counted_on", "missing"],
    "demo-postgresql": ["invoice_payments", "paid_on", "missing"],
    "demo-mongodb": ["events", "duration_ms", "missing"],
  };
  let profile;
  let generation = 0;

  function action(label, onClick) {
    const button = node("button", label);
    button.type = "button";
    button.addEventListener("click", async () => {
      button.disabled = true;
      try { await onClick(); }
      catch (error) { status.textContent = error.message; }
      finally { button.disabled = false; }
    });
    return button;
  }

  async function refresh() {
    const run = ++generation;
    profile ??= getJSON("/account-profile").catch(() => null);
    const source = { engine: picker.value, config: {} };
    dashboard.replaceChildren();
    records.replaceChildren();
    qualityResult.replaceChildren();
    health.disabled = true;
    quality.disabled = true;
    status.textContent = "Loading synthetic data…";
    try {
      const catalog = await post("/inspect", source);
      if (run !== generation) return;
      const examples = catalog.demo.reports;
      const detail = examples.find(({ plan }) => plan.operation === "detail");
      const input = { ...source, snapshot_id: catalog.snapshot_id };
      const activate = tab => {
        if ([...engine.options].some(option => option.value === source.engine)) {
          engine.value = source.engine;
          updateEngine();
        }
        applySchema(catalog, source);
        selectWorkspaceTab(get(tab));
      };
      health.onclick = () => activate("tab-analysis");
      health.disabled = false;
      const [table, field, rule] = qualityExamples[source.engine];
      quality.disabled = false;
      quality.onclick = async () => {
        quality.disabled = true;
        qualityResult.replaceChildren(node("p", `Checking ${table}.${field}…`));
        try {
          const result = await post("/quality-check", { ...input, check: { table, fields: [field], rule } });
          if (run !== generation) return;
          qualityResult.replaceChildren(node("h4", `${table}.${field} · ${rule} values`), node("p", `${result.failing.toLocaleString()} records matched. Showing ${result.rows.length}.`));
          if (result.rows.length) qualityResult.append(reportResultTable(result));
        } catch (error) {
          if (run === generation) qualityResult.replaceChildren(node("p", error.message));
        } finally {
          if (run === generation) quality.disabled = false;
        }
      };

      const charts = examples.filter(({ plan }) => plan.operation !== "detail");
      const tasks = charts.map(async ({ label, plan }) => {
        const widget = node("article", undefined, "dashboard-widget");
        widget.append(node("h4", label));
        dashboard.append(widget);
        try {
          const request = { ...input, ...plan };
          const [report, account] = await Promise.all([post("/report", request), profile]);
          if (run !== generation) return;
          const preview = { ...report, rows: report.rows.slice(0, 8), categories: report.categories?.slice(0, 8), chart_rows: Math.min(report.chart_rows ?? 0, 8) };
          if (report.rows.length > preview.rows.length) widget.append(node("p", `Showing ${preview.rows.length} of ${report.rows.length} report rows.`, "dashboard-row-count"));
          const canvas = node("canvas");
          canvas.setAttribute("role", "img");
          canvas.setAttribute("aria-label", label);
          const legend = node("div", undefined, "report-legend");
          const drillPanel = node("div", undefined, "dashboard-drill");
          const drill = preview.categories?.some(category => category != null) ? addDashboardDrill(drillPanel, widget, preview, request) : undefined;
          const table = node("div", undefined, "table-wrap");
          table.append(reportResultTable(preview));
          widget.append(canvas, legend, table);
          if (drill) widget.append(drillPanel);
          drawReportChart(preview, canvas, legend, drill);
          const controls = node("div", undefined, "report-actions");
          controls.append(action("Open report", async () => {
            activate("tab-reports");
            await applyReportPlan(plan);
            if (reportSource === source) reportForm.requestSubmit();
          }));
          if (report.sql && account?.mode === "local") controls.append(action("Open in SQL Runner", async () => {
            const command = await post("/report-command", request);
            if (run !== generation || !command.sql) return;
            activate("tab-runner");
            document.dispatchEvent(new CustomEvent("open-report-sql", { detail: {
              sql: command.sql, snapshot: catalog.snapshot_id, source, parameterJSON: command.parameter_json, status,
            } }));
          }));
          widget.append(controls);
          const query = report.sql ?? report.mongosh;
          if (query) {
            const code = node("div", undefined, "dashboard-command");
            code.append(node("h5", report.sql ? "Generated SQL" : "Generated MongoDB command"), node("pre", query));
            if (report.parameters?.length) code.append(node("p", "Parameters in order: " + JSON.stringify(report.parameters)));
            widget.append(code);
          }
        } catch (error) {
          widget.append(node("p", error.message));
          throw error;
        }
      });

      if (detail) tasks.push((async () => {
        try {
          const table = detail.plan.table;
          const object = catalog.objects.find(object => object.name === table);
          if (!object) throw new Error("The sample table is unavailable.");
          const page = await post("/table-page", { ...input, table, offset: 0, size: 25 });
          if (run !== generation) return;
          const preview = node("div", undefined, "table-wrap");
          preview.append(reportResultTable({ ...page, rows: page.rows.slice(0, 10) }));
          records.append(node("h4", `Sample records from ${table}`), preview, action("Browse paginated records", () => {
            activate("tab-schema");
            showObject(object);
          }));
        } catch (error) {
          if (run === generation) records.append(node("p", error.message));
          throw error;
        }
      })());
      const results = await Promise.allSettled(tasks);
      if (run !== generation) return;
      const failed = results.filter(result => result.status === "rejected").length;
      status.textContent = `${catalog.demo.description} ${catalog.objects.length} schema objects.` +
        (failed ? ` ${failed} preview components failed. Use Refresh demo to retry.` : " Results are generated from the selected dataset.");
    } catch (error) {
      if (run === generation) status.textContent = error.message;
    }
  }

  document.addEventListener("test-runs-opened", refresh, { once: true });
  picker.addEventListener("change", refresh);
  get("demo-lab-refresh").addEventListener("click", refresh);
  if (location.hash === "#demo-lab") selectWorkspaceTab(get("tab-scale"), false);
});

get("judge-demo-report").addEventListener("click", async (event) => {
  const button = event.currentTarget;
  button.disabled = true;
  try {
    const catalog = await post("/inspect", storeDemoSource);
    applySchema(catalog, storeDemoSource);
    selectWorkspaceTab(get("tab-reports"));
    await applyReportPlan(storeDemoPlan);
    get("report-status").textContent = "Review and run the prefilled orders-by-customer report.";
  } catch (error) {
    get("judge-demo-status").textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

async function runJudgeQuality() {
  const run = ++judgeQualityRun;
  get("judge-quality-output").hidden = false;
  const status = get("judge-quality-status");
  const records = get("judge-quality-records");
  records.replaceChildren();
  status.textContent = "Checking synthetic store records…";
  const rule = get("judge-quality-rule").value;
  const check = { table: "customer_contacts", fields: ["email"] };
  try {
    const catalog = await post("/inspect", storeDemoSource);
    if (run !== judgeQualityRun) return;
    const result = await post("/quality-check", { ...storeDemoSource, snapshot_id: catalog.snapshot_id, check: { ...check, rule } });
    if (run !== judgeQualityRun) return;
    status.textContent = result.failing
      ? `${result.failing.toLocaleString()} failing records. Showing ${result.rows.length}.`
      : "No failing records for this check.";
    if (result.rows.length) records.append(reportResultTable(result));
  } catch (error) {
    if (run === judgeQualityRun) status.textContent = error.message;
  }
}
get("judge-demo-quality").addEventListener("click", runJudgeQuality);
get("judge-quality-rule").addEventListener("change", runJudgeQuality);

demoRunButton.addEventListener("click", async () => {
  const status = get("judge-demo-status");
  const output = get("judge-demo-output");
  demoRunButton.disabled = demoAIButton.disabled = true;
  output.hidden = get("judge-demo-drill").hidden = true;
  get("judge-demo-ai-output").hidden = true;
  judgeDrillRun++;
  judgeDemoSnapshot = undefined;
  status.textContent = "Counting orders in the synthetic store database…";
  try {
    const schema = await post("/inspect", storeDemoSource);
    const input = { ...storeDemoSource, snapshot_id: schema.snapshot_id, ...storeDemoPlan };
    const result = await post("/report", input);
    const rows = result.rows.slice(0, 5);
    if (!rows.length) throw new Error("The sample report returned no orders.");
    judgeDemoSnapshot = schema.snapshot_id;
    const topCount = rows[0][1];
    get("judge-demo-answer").textContent = `${rows[0][0]} leads with ${topCount} orders. The chart ranks five named accounts from the complex store fixture (regions, segments, and seasonal order volume).`;
    get("judge-demo-evidence").replaceChildren(reportResultTable({ headers: ["Customer", "Orders"], rows }));
    const chart = get("judge-demo-chart");
    chart.replaceChildren(...rows.map(([customer, count], index) => {
      const button = node("button");
      button.type = "button";
      button.setAttribute("aria-pressed", "false");
      const bar = node("meter");
      bar.max = Number(topCount);
      bar.value = Number(count);
      bar.setAttribute("aria-hidden", "true");
      button.append(node("span", String(customer)), bar, node("strong", String(count)));
      button.addEventListener("click", () => openJudgeDemoRecords(input, result.categories[index], customer, button));
      return button;
    }));
    output.hidden = false;
    status.textContent = "Live read-only query · Complex synthetic store data";
  } catch (error) {
    status.textContent = error.message;
  } finally {
    demoRunButton.disabled = false;
    demoAIButton.disabled = !judgeDemoSnapshot;
  }
});

async function openJudgeDemoRecords(input, category, customer, selected) {
  const run = ++judgeDrillRun;
  const status = get("judge-demo-drill-status");
  const records = get("judge-demo-records");
  for (const button of get("judge-demo-chart").children) button.setAttribute("aria-pressed", String(button === selected));
  get("judge-demo-drill").hidden = false;
  get("judge-demo-drill-title").textContent = `Contributing rows for ${customer}`;
  records.replaceChildren();
  status.textContent = "Loading the records behind this bar…";
  try {
    const result = await post("/dashboard-drill", { ...input, category });
    if (run !== judgeDrillRun) return;
    records.append(reportResultTable(result));
    status.textContent = `${result.rows.length} contributing records${result.limited ? " · limited preview" : ""}.`;
  } catch (error) {
    if (run === judgeDrillRun) status.textContent = error.message;
  }
}

demoAIButton.disabled = true;
demoAIButton.addEventListener("click", async () => {
  const status = get("judge-demo-status");
  demoRunButton.disabled = demoAIButton.disabled = true;
  status.textContent = "Asking the local Ollama model to analyze the store data…";
  try {
    const result = await post("/store-demo-explain", { snapshot_id: judgeDemoSnapshot });
    if (!result.evidence?.rows.length) throw new Error(result.answer);
    get("judge-demo-ai-answer").textContent = result.answer;
    get("judge-demo-ai-evidence").replaceChildren(reportResultTable(result.evidence));
    get("judge-demo-ai-output").hidden = false;
    status.textContent = `Local AI answer · ${result.evidence.rows.length} result rows${result.evidence.limited ? " · limited preview" : ""}`;
  } catch (error) {
    status.textContent = error.message;
  } finally {
    demoRunButton.disabled = demoAIButton.disabled = false;
  }
});

const documentUploadForm = get("document-upload-form");
const documentQuestionForm = get("document-question-form");

function documentDestination() {
  const { engine, model, tls, ...config } = Object.fromEntries(new FormData(documentUploadForm));
  return { engine, model: model.trim(), config: { ...config, tls: Boolean(tls) } };
}
documentUploadForm.elements.engine.addEventListener("change", () => {
  const engine = documentUploadForm.elements.engine.value;
  const local = engine === "local";
  const maria = engine === "mariadb";
  const qdrant = engine === "qdrant";
  const namespace = documentUploadForm.elements.namespace;
  namespace.disabled = maria || local || qdrant;
  get("document-namespace-label").hidden = namespace.disabled;
  get("document-database-label").textContent = qdrant ? "Collection" : "Database";
  get("document-secret-label").textContent = qdrant ? "API key (optional)" : "Password";
  for (const name of ["host", "port", "database", "user", "password"]) {
    const field = documentUploadForm.elements[name];
    if (!field) continue;
    field.disabled = local || (qdrant && name === "user");
    field.required = !field.disabled && name !== "password";
    field.closest("label")?.toggleAttribute("hidden", field.disabled);
  }
  const tls = documentUploadForm.elements.tls;
  if (tls) {
    tls.disabled = local;
    tls.closest("label")?.toggleAttribute("hidden", local);
  }
  const port = documentUploadForm.elements.port;
  if (!local && ["", "5432", "3306", "6333"].includes(port.value)) port.value = qdrant ? "6333" : maria ? "3306" : "5432";
  const fields = documentUploadForm.elements;
  if (qdrant && !fields.database.value) fields.database.value = "dbanalyzer_documents";
  if (!qdrant && fields.database.value === "dbanalyzer_documents") fields.database.value = "";
});
documentUploadForm.elements.engine.dispatchEvent(new Event("change"));
get("document-use-current").addEventListener("click", () => {
  const status = get("document-upload-status");
  const source = reportSource;
  const maria = source?.engine === "mysql" && source.connector_id === "mariadb";
  const qdrant = source?.engine === "qdrant";
  if (!source?.config || (!maria && !qdrant && source.engine !== "postgresql") || (savedAi?.local_qdrant_documents && !qdrant)) {
    status.textContent = "Inspect a supported live connection first, or enter a destination below.";
    return;
  }
  const fields = documentUploadForm.elements;
  fields.engine.value = qdrant ? "qdrant" : maria ? "mariadb" : "postgresql";
  fields.engine.dispatchEvent(new Event("change"));
  for (const name of ["host", "port", "database", "namespace", "user", "password"]) {
    if (qdrant && name === "database") continue;
    fields[name].value = source.config[name] || (name === "namespace" ? "public" : name === "port" ? (qdrant ? "6333" : maria ? "3306" : "5432") : "");
  }
  fields.tls.checked = source.config.tls !== false;
  status.textContent = "Connection copied. Supply a document-indexing account if the current account is read-only.";
});

documentUploadForm.addEventListener("submit", async event => {
  event.preventDefault();
  const status = get("document-upload-status");
  const button = documentUploadForm.querySelector('button[type="submit"]');
  const file = get("document-pdf").files[0];
  if (!file || file.size > 64 * 1024 * 1024) {
    status.textContent = "Choose a PDF up to 64 MiB.";
    return;
  }
  const { engine, config, model } = documentDestination();
  const local = engine === "local";
  const destination = engine === "qdrant" ? "the selected Qdrant collection" : "the selected database index";
  const detail = local ? "Index this PDF into the local app state directory." :
    `Create ${destination} if needed and write this PDF’s text and embeddings to it.`;
  const approved = window.AnalyzerUI?.confirmWrite
    ? await window.AnalyzerUI.confirmWrite({
      title: local ? "Confirm local document index write" : "Confirm database document index write",
      detail,
      confirmLabel: "Index PDF",
    })
    : window.confirm(detail);
  if (!approved) return;
  const payload = new FormData();
  payload.set("config", JSON.stringify(config));
  payload.set("model", model);
  payload.set("engine", engine);
  payload.set("pdf", file);
  payload.set("approve_index_write", "true");
  button.disabled = true;
  status.textContent = "Uploading and indexing. Large PDFs can take several minutes.";
  try {
    const path = local ? "/document-upload?storage=local" : "/document-upload";
    const response = await fetch(path, { method: "POST", headers: workspaceHeaders(), body: payload });
    const result = await response.json();
    if (!response.ok) throw new Error(result.error);
    documentQuestionForm.elements.id.value = result.id;
    status.textContent = `Indexed ${result.chunks} text chunks${local ? " locally" : ""}. Document ID: ${result.id}`;
    get("document-answer").hidden = true;
  } catch (error) {
    status.textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

documentQuestionForm.addEventListener("submit", async event => {
  event.preventDefault();
  const status = get("document-question-status");
  const button = documentQuestionForm.querySelector('button[type="submit"]');
  const answer = get("document-answer");
  for (const input of documentUploadForm.querySelectorAll('input:not([type="file"])')) {
    if (!input.reportValidity()) {
      status.textContent = "Enter the database connection settings and embedding model first.";
      return;
    }
  }
  button.disabled = true;
  answer.hidden = true;
  status.textContent = "Finding relevant pages and preparing an answer…";
  try {
    const destination = documentDestination();
    const payload = destination.engine === "local"
      ? { mode: "document", local_document: { ...Object.fromEntries(new FormData(documentQuestionForm)), model: destination.model } }
      : { mode: "document", document: { ...destination, ...Object.fromEntries(new FormData(documentQuestionForm)) } };
    const result = savedAi?.local_qdrant_documents
      ? await post("/document-question", payload.document)
      : await post("/ask", payload);
    const excerpts = node("ul");
    for (const excerpt of result.excerpts || []) excerpts.append(node("li", `Page ${excerpt.page}: ${excerpt.text}`));
    answer.replaceChildren(node("h3", "Answer"), node("p", result.answer), node("h4", "Retrieved excerpts"), excerpts);
    if (window.AnalyzerUI?.attachTrust) {
      window.AnalyzerUI.attachTrust(node, answer, {
        excerpts: result.excerpts, masked: result.trust?.masked, truncated: result.trust?.truncated,
        title: "Answer trust", open: true,
      });
    }
    answer.hidden = false;
    status.textContent = result.storage === "local" ? "Answered from local document index." : "";
  } catch (error) {
    status.textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

async function loadScaleResults() {
  const summary = get("scale-summary");
  const report = get("scale-results");
  const chart = get("scale-chart");
  summary.textContent = "Loading benchmark results…";
  try {
    const data = await getJSON("/scale-results");
    const number = new Intl.NumberFormat();
    const ms = (value) => `${number.format(Math.round(value))} ms`;
    const table = node("table");
    const headings = table.createTHead().insertRow();
    for (const label of ["Engine", "Rows verified", "Schema objects", "Inspect", "Index", "Lookup p95", "Report p50", "Report p95", "Excel export"]) {
      headings.append(node("th", label));
    }
    const body = table.createTBody();
    for (const item of data.engines) {
      const row = body.insertRow();
      for (const value of [item.engine, number.format(item.verified_rows), number.format(item.catalog_objects),
        ms(item.inspect_ms), ms(item.index_ms), ms(item.retrieval_p95_ms), ms(item.report_p50_ms),
        ms(item.report_p95_ms), `${number.format(item.export_rows)} rows · ${ms(item.export_ms)}`]) {
        row.insertCell().textContent = value;
      }
    }
    report.replaceChildren(table);
    const rows = data.engines.filter(item => Number.isFinite(item.report_p95_ms))
      .map(item => [item.engine, item.report_p95_ms]);
    chart.replaceChildren();
    if (rows.length) chart.append(benchmarkLatencyFigure("Measured report latency (p95, ms)", rows));
    get("download-scale-results").hidden = false;
    summary.textContent = `${data.workers} concurrent report users, ${data.rounds} reports per user. ` +
      `Measured ${new Date(data.measured_at).toLocaleString()}.`;
  } catch (error) {
    summary.textContent = error.message;
    report.replaceChildren();
    // Snapshot of the local scale demo measured on 24 Nov 2026.
    chart.replaceChildren(
      node("p", "Recorded benchmark example · Synthetic data · 5 concurrent users, 2 reports each", "demo-preview-source"),
      benchmarkLatencyFigure("Example report latency (p95, ms)", [
        ["SQLite", 2423.67], ["MySQL", 10828.95], ["PostgreSQL", 148.42], ["MongoDB", 1692.82],
      ]),
    );
    get("download-scale-results").hidden = true;
  }
}

function benchmarkLatencyFigure(label, rows) {
  return demoChartFigure({
    label,
    chart: "column",
    chart_rows: rows.length,
    total_categories: rows.length,
    rows,
  });
}

async function watchJob(initial, onStatus) {
  let job = initial;
  for (;;) {
    if (!onStatus(job)) return;
    if (!["queued", "running"].includes(job.status)) return;
    await new Promise((resolve) => setTimeout(resolve, 1000));
    job = await getJSON(`/jobs/${encodeURIComponent(job.id)}`);
  }
}

function updateAiFields() {
  const provider = aiSettings.elements.provider.value;
  const query = aiSettings.elements.query_model;
  query.placeholder = provider === "ollama" ? "Choose automatically" : "Use the default model";
  get("query-model-help").textContent = provider === "ollama"
    ? "With the default 1.5B model, automatic selection prefers Qwen2.5-Coder 7B when installed."
    : "Set a model ID from this provider or leave blank to use the default.";
  const cloud = !savedAi?.local_only && provider !== "ollama";
  const secret = aiSettings.elements.api_key;
  const hasKey = savedAi?.saved_keys.includes(provider);
  get("api-key-field").hidden = secret.disabled = !cloud;
  get("provider-disclosure").hidden = !cloud && (!savedAi || savedAi.provider === "ollama");
  secret.required = cloud && !hasKey;
  secret.placeholder = hasKey ? "Key saved. Enter a new key to replace it." : "Enter your API key";
}

function renderAiSettings(settings) {
  savedAi = settings;
  get("assistant-memory-option").hidden = chatMode !== "schema" || settings.provider !== "ollama";
  aiSettings.elements.provider.value = settings.provider;
  aiSettings.elements.model.value = settings.model;
  aiSettings.elements.query_model.value = settings.query_model ?? "";
  aiSettings.elements.analysis_model.value = settings.analysis_model ?? "";
  const managed = settings.local_only && !settings.workspace;
  aiSettings.elements.provider.disabled = aiSettings.elements.model.disabled = Boolean(managed);
  aiSettings.elements.query_model.disabled = aiSettings.elements.analysis_model.disabled = !settings.can_save;
  for (const option of aiSettings.elements.provider.options) {
    option.disabled = Boolean(settings.local_only && option.value !== "ollama");
  }
  aiSettings.querySelector("button").hidden = Boolean(managed && !settings.can_save);
  aiSettings.querySelector("button").disabled = !settings.can_save;
  get("ai-usage").hidden = Boolean(settings.local_only);
  const providerName = aiSettings.elements.provider.selectedOptions[0].textContent;
  get("ai-status").textContent = settings.local_only
    ? `Local only · ${settings.model}. Requests go to Ollama on this computer.`
    : !settings.can_save ? "Enable your OS credential store to save settings."
    : settings.model ? `Active: ${providerName} · ${settings.model}` : "Choose a provider and model to enable chat.";
  updateAiFields();
}

const localAiWelcome = get("local-ai-welcome");
const localAiForm = get("local-ai-welcome-form");
const localAiConfigure = get("local-ai-configure");
const localAiModelField = get("local-ai-model-field");
const localAiSetupButton = get("setup-local-ai");
const assistantSetupLocalAI = get("assistant-setup-local-ai");
const localAiPreference = "analyzer-local-ai-welcome-seen";

async function loadAiSettings({ offerSetup = false } = {}) {
  try {
    const settings = await getJSON("/ai-settings");
    renderAiSettings(settings);
    localAiSetupButton.hidden = !settings.local_setup_available;
    assistantSetupLocalAI.hidden = !settings.local_setup_available;
    demoAIButton.hidden = !settings.local_setup_available || settings.local_qdrant_documents;
    for (const element of document.querySelectorAll("[data-local-document]")) {
      element.hidden = !(settings.local_setup_available || settings.local_qdrant_documents) ||
        (settings.local_qdrant_documents && Boolean(element.dataset.documentEngine) && element.dataset.documentEngine !== "qdrant");
    }
    if (settings.local_qdrant_documents) {
      const fields = documentUploadForm.elements;
      for (const option of fields.engine.options) option.disabled = option.hidden = option.value !== "qdrant";
      if (fields.engine.value !== "qdrant") {
        fields.engine.value = "qdrant";
        fields.host.value = "127.0.0.1";
        fields.tls.checked = false;
        fields.engine.dispatchEvent(new Event("change"));
      }
      get("document-destination-help").textContent = "Use a local Qdrant service on port 6333 and an installed Ollama embedding model. This workspace only permits loopback Qdrant destinations.";
    }
    if (location.hash === "#tab-documents" && currentSectionTab.id === "tab-home") {
      selectWorkspaceTab(get("tab-documents"), false);
    }
    const canChangeDefault = settings.can_save && !(settings.local_only && !settings.workspace);
    localAiConfigure.hidden = !canChangeDefault;
    localAiModelField.hidden = !canChangeDefault || localAiConfigure.getAttribute("aria-expanded") !== "true";
    localAiForm.elements.model.disabled = !canChangeDefault;
    if (offerSetup && settings.local_setup_available && !localStorage.getItem(localAiPreference)) {
      localAiWelcome.showModal();
    }
  } catch (error) {
    get("ai-status").textContent = error.message;
  }
}

for (const trigger of [localAiSetupButton, assistantSetupLocalAI]) {
  trigger.addEventListener("click", () => {
    localAiModelField.hidden = true;
    localAiConfigure.setAttribute("aria-expanded", "false");
    localAiForm.elements.model.value = "";
    localAiWelcome.showModal();
    if (!localAiForm.querySelector('button[type="submit"]').disabled) localAiForm.requestSubmit();
  });
}
get("local-ai-skip").addEventListener("click", () => localAiWelcome.close());
localAiWelcome.addEventListener("close", () => localStorage.setItem(localAiPreference, "1"));
localAiConfigure.addEventListener("click", () => {
  localAiModelField.hidden = !localAiModelField.hidden;
  localAiConfigure.setAttribute("aria-expanded", String(!localAiModelField.hidden));
  if (!localAiModelField.hidden) localAiForm.elements.model.focus();
});
localAiForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const button = localAiForm.querySelector('button[type="submit"]');
  const status = get("local-ai-welcome-status");
  const download = get("download-ollama");
  button.disabled = true;
  download.hidden = true;
  status.textContent = "Starting or checking Ollama. The first model download may take several minutes.";
  try {
    const model = localAiModelField.hidden ? "" : localAiForm.elements.model.value.trim();
    const result = await post("/local-ai-setup", { model });
    if (result.needs_ollama) {
      download.hidden = false;
      status.textContent = "Install Ollama on this computer, then choose Set up model again.";
      return;
    }
    await loadAiSettings();
    status.textContent = result.model + " is ready in Ollama.";
    get("local-ai-skip").textContent = "Done";
  } catch (error) {
    status.textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

function showAIUsage(usage) {
  const form = get("ai-usage");
  form.elements.daily_limit.value = usage.daily_limit;
  form.querySelector("button").disabled = false;
  const budget = usage.daily_limit === 0 ? "unlimited" : `${usage.daily_limit} allowed`;
  get("ai-usage-count").textContent = `${usage.calls} cloud requests today (${budget}). ` +
    `Since startup: ${usage.cache_hits} cached answers, ${usage.local_answers} local answers, ` +
    `${usage.analysis_reuses} saved analysis results or steps reused.`;
}

async function loadAIUsage() {
  try {
    showAIUsage(await getJSON("/ai-usage"));
    get("ai-usage-status").textContent = "";
  } catch (error) {
    get("ai-usage-status").textContent = error.message;
  }
}

get("ai-usage").addEventListener("submit", async (event) => {
  event.preventDefault();
  const form = event.currentTarget;
  const button = form.querySelector("button");
  button.disabled = true;
  try {
    showAIUsage(await post("/ai-usage", { daily_limit: form.elements.daily_limit.valueAsNumber }));
    get("ai-usage-status").textContent = "Daily request limit saved.";
  } catch (error) {
    get("ai-usage-status").textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

aiSettings.elements.provider.addEventListener("change", () => {
  aiSettings.elements.api_key.value = "";
  aiSettings.elements.model.value = aiSettings.elements.provider.value === savedAi?.provider
    ? savedAi.model : "";
  updateAiFields();
});

aiSettings.addEventListener("submit", async (event) => {
  event.preventDefault();
  const button = aiSettings.querySelector("button");
  const entries = Object.fromEntries(new FormData(aiSettings));
  button.disabled = true;
  aiSettings.elements.provider.disabled = aiSettings.elements.model.disabled = true;
  aiSettings.elements.query_model.disabled = aiSettings.elements.analysis_model.disabled = true;
  get("ai-status").textContent = "Saving AI settings…";
  try {
    const settings = await post("/ai-settings", entries);
    if (["provider", "model", "query_model", "analysis_model"].some(key => settings[key] !== savedAi?.[key])) {
      resetChatThreads();
    }
    aiSettings.elements.api_key.value = "";
    renderAiSettings(settings);
    get("ai-status").prepend("Saved. ");
  } catch (error) {
    get("ai-status").textContent = error.message;
  } finally {
    const managed = Boolean(savedAi?.local_only && !savedAi.workspace);
    aiSettings.elements.provider.disabled = aiSettings.elements.model.disabled = managed;
    aiSettings.elements.query_model.disabled = aiSettings.elements.analysis_model.disabled = !savedAi?.can_save;
    button.disabled = !savedAi?.can_save;
  }
});

function updateEngine() {
  const connector = connectors.find((item) => item.id === engine.value);
  renderConnectorFields(get("connection-fields"), connector);
  const scope = get("connection-capability");
  const hasHost = connector?.fields?.some(field => field.name === "host");
  scope.textContent = !connector || connector.demo ? ""
    : connector.id === "pgvector"
    ? "Enter the PostgreSQL host, database, schema, and read-only credentials. Check readiness, inspect the catalog, then open native query tools for a read-only preview."
    : connector.mode === "metadata"
    ? (hasHost
      ? "Check readiness reaches the service when this form has a host and port, then reads the catalog. After inspection, open native query tools for a read-only command preview."
      : "Check readiness reads the catalog for this service. After inspection, open native query tools for a read-only command preview.")
    : connector.mode === "compatible"
      ? "Uses the " + (connector.driver === "mysql" ? "MySQL" : "PostgreSQL") + " driver for readiness, catalog inspection, and read-only SQL."
      : "Check readiness, then inspect the catalog. SQLite, MySQL, and PostgreSQL can run read-only SQL. Other engines open a native command preview.";
  scope.hidden = !scope.textContent;
}

function sourceForConnector(target) {
  const connector = connectors.find(item => item.id === target.engine);
  return connector?.driver ? { ...target, engine: connector.driver, connector_id: connector.id } : target;
}

function renderConnectorFields(fields, connector, values = {}, runner = false) {
  fields.replaceChildren();
  for (const field of connector?.fields ?? []) {
    const input = node("input");
    input.name = field.name;
    input.type = field.type ?? "text";
    input.required = Boolean(field.required);
    if (input.type === "checkbox") input.checked = values[field.name] ?? (field.default === "on");
    else input.value = values[field.name] ?? field.default ?? "";
    if (input.type === "number") {
      input.min = "1";
      input.max = "65535";
    }
    if (input.type === "password") input.autocomplete = "off";
    const label = node("label", undefined, input.type === "checkbox" ? "check" : "");
    const title = runner && field.name === "user" ? "Database user" : field.label;
    if (input.type === "checkbox") label.append(input, title);
    else label.append(title, input);
    fields.append(label);
  }
}

function connectorGroups(items) {
  const groups = new Map();
  for (const connector of items) {
    const category = connector.id.startsWith("scale-") ? "Large scale fixtures" :
      connector.demo ? "Built-in examples" : connector.category || "Other databases";
    if (!groups.has(category)) groups.set(category, []);
    groups.get(category).push(connector);
  }
  const order = ["Built-in examples", "Large scale fixtures", "Relational (SQL)", "Document / NoSQL", "Key-value",
    "Wide-column", "Search / analytics", "Graph", "Time-series", "Vector", "Other databases"];
  return [...groups].sort(([a], [b]) => {
    const position = name => order.includes(name) ? order.indexOf(name) : order.length;
    return position(a) - position(b) || a.localeCompare(b);
  });
}

function connectorModeLabel(connector) {
  const maturity = window.AnalyzerUI?.connectorMaturity?.(connector);
  if (maturity?.label) {
    if (connector.ai?.maturity_label) return `${maturity.label} · ${connector.ai.maturity_label}`;
    return maturity.label;
  }
  if (connector.mode === "compatible") return "SQL preset";
  if (connector.mode === "metadata") return "Metadata";
  return "";
}

function populateConnectorSelect(select) {
  select.replaceChildren(...connectorGroups(connectors).map(([label, items]) => {
    const group = node("optgroup");
    group.label = label;
    for (const connector of items) {
      const mode = connectorModeLabel(connector);
      const option = node("option", mode ? connector.label + " · " + mode : connector.label);
      option.value = connector.id;
      group.append(option);
    }
    return group;
  }));
}

const connectorCardDetails = {
  sqlite: { site: "https://sqlite.org/", docs: "https://sqlite.org/docs.html", logo: "/engine-sqlite.gif", description: "Open a local database file and run read-only SQL." },
  mysql: { site: "https://www.mysql.com/", docs: "https://dev.mysql.com/doc/", logo: "/engine-mysql.webp", description: "Inspect schemas, run SQL, and review updates on InnoDB." },
  postgresql: { site: "https://www.postgresql.org/", docs: "https://www.postgresql.org/docs/", logo: "/engine-postgresql.webp", description: "Inspect a schema, run SQL, and preview updates across a group." },
  mongodb: { site: "https://www.mongodb.com/", docs: "https://www.mongodb.com/docs/manual/", logo: "/engine-mongodb.ico", description: "Browse collections, build reports, and check database health." },
  redis: { site: "https://redis.io/", docs: "https://redis.io/docs/latest/", logo: "/engine-redis.webp", description: "Scan a standalone server for keys and view their types and expiration." },
  valkey: { site: "https://valkey.io/", docs: "https://valkey.io/topics/", logo: "/engine-valkey.webp", description: "Browse key metadata and check health on a standalone server." },
  sqlserver: { site: "https://www.microsoft.com/en-us/sql-server", docs: "https://learn.microsoft.com/sql/sql-server/", logo: "/engine-sqlserver.webp", description: "List tables and views in a SQL Server schema." },
  oracle: { site: "https://www.oracle.com/database/", docs: "https://docs.oracle.com/en/database/", logo: "/engine-oracle.webp", description: "List tables and views for an Oracle service and owner." },
  db2: { site: "https://www.ibm.com/products/db2", docs: "https://www.ibm.com/docs/en/db2", logo: "/engine-db2.webp", description: "Browse a Db2 schema through a Windows ODBC data source." },
  dynamodb: { site: "https://aws.amazon.com/dynamodb/", docs: "https://docs.aws.amazon.com/amazondynamodb/", logo: "/engine-dynamodb.svg", description: "List tables in an AWS region using local AWS credentials." },
  firestore: { site: "https://firebase.google.com/products/firestore", docs: "https://firebase.google.com/docs/firestore", logo: "/engine-firestore.svg", description: "List top-level collections in a Firestore database." },
  cassandra: { site: "https://cassandra.apache.org/", docs: "https://cassandra.apache.org/doc/latest/", logo: "/engine-cassandra.webp", description: "Browse tables in a Cassandra keyspace through CQL." },
  scylladb: { site: "https://www.scylladb.com/", docs: "https://docs.scylladb.com/", logo: "/engine-scylladb.svg", description: "Browse tables in a ScyllaDB keyspace through CQL." },
  hbase: { site: "https://hbase.apache.org/", docs: "https://hbase.apache.org/book.html", logo: "/engine-hbase.svg", description: "List tables through the HBase Stargate REST gateway." },
  clickhouse: { site: "https://clickhouse.com/", docs: "https://clickhouse.com/docs/", logo: "/engine-clickhouse.svg", description: "List tables and views through the ClickHouse HTTP interface." },
  snowflake: { site: "https://www.snowflake.com/", docs: "https://docs.snowflake.com/", logo: "/engine-snowflake.svg", description: "List tables and views in a schema through the SQL API." },
  bigquery: { site: "https://cloud.google.com/bigquery", docs: "https://cloud.google.com/bigquery/docs", logo: "/engine-bigquery.svg", description: "List tables and views in a BigQuery dataset." },
  redshift: { site: "https://aws.amazon.com/redshift/", docs: "https://docs.aws.amazon.com/redshift/", logo: "/engine-redshift.svg", description: "List tables and views in an Amazon Redshift schema." },
  duckdb: { site: "https://duckdb.org/", docs: "https://duckdb.org/docs/", logo: "/engine-duckdb.webp", description: "Inspect tables and views in a local file using the DuckDB CLI." },
  neo4j: { site: "https://neo4j.com/", docs: "https://neo4j.com/docs/query-api/current/", logo: "/engine-neo4j.webp", description: "List node labels through the Neo4j Query API." },
  arangodb: { site: "https://arangodb.com/", docs: "https://docs.arango.ai/", logo: "/engine-arangodb.svg", description: "List collections in an ArangoDB database." },
  influxdb: { site: "https://www.influxdata.com/", docs: "https://docs.influxdata.com/influxdb/v2/", logo: "/engine-influxdb.svg", description: "List buckets through the InfluxDB v2 API." },
  pinecone: { site: "https://www.pinecone.io/", docs: "https://docs.pinecone.io/", logo: "/engine-pinecone.ico", description: "List vector indexes in a Pinecone project." },
  milvus: { site: "https://milvus.io/", docs: "https://milvus.io/docs", logo: "/engine-milvus.webp", description: "List vector collections in a Milvus database." },
  mariadb: { site: "https://mariadb.org", docs: "https://mariadb.com/docs/", logo: "/engine-mariadb.webp", description: "Inspect a MariaDB schema and run read-only SQL." },
  tidb: { site: "https://www.pingcap.com", docs: "https://docs.pingcap.com/tidb/stable/", logo: "/engine-tidb.webp", description: "Inspect a TiDB schema and run read-only SQL." },
  cockroachdb: { site: "https://www.cockroachlabs.com", docs: "https://www.cockroachlabs.com/docs/", logo: "/engine-cockroachdb.webp", description: "Inspect a CockroachDB schema and run read-only SQL." },
  yugabytedb: { site: "https://www.yugabyte.com", docs: "https://docs.yugabyte.com/", logo: "/engine-yugabytedb.webp", description: "Inspect a YSQL schema and run read-only SQL." },
  timescaledb: { site: "https://docs.timescale.com", docs: "https://docs.tigerdata.com/", logo: "/engine-timescaledb.ico", description: "Inspect PostgreSQL tables and query time-series data." },
  pgvector: { site: "https://github.com/pgvector/pgvector", docs: "https://github.com/pgvector/pgvector", logo: "/engine-postgresql.webp", description: "Inspect PostgreSQL tables and query vector data." },
  couchdb: { site: "https://couchdb.apache.org", docs: "https://docs.couchdb.org/", logo: "/engine-couchdb.webp", description: "List CouchDB databases through its HTTP API." },
  couchbase: { site: "https://www.couchbase.com", docs: "https://docs.couchbase.com/", logo: "/engine-couchbase.svg", description: "List buckets through the Couchbase management API." },
  elasticsearch: { site: "https://www.elastic.co/elasticsearch", docs: "https://www.elastic.co/docs/", logo: "/engine-elasticsearch.webp", description: "List Elasticsearch indices through its HTTP API." },
  opensearch: { site: "https://opensearch.org", docs: "https://docs.opensearch.org/", logo: "/engine-opensearch.webp", description: "List OpenSearch indices through its HTTP API." },
  qdrant: { site: "https://qdrant.tech", docs: "https://qdrant.tech/documentation/", logo: "/engine-qdrant.webp", description: "List Qdrant collections through its HTTP API." },
  chroma: { site: "https://www.trychroma.com/", docs: "https://api.trychroma.com/docs/", description: "Browse collections in a Chroma tenant and database." },
  turbopuffer: { site: "https://turbopuffer.com/", docs: "https://turbopuffer.com/docs/namespaces", description: "Browse vector namespaces in a Turbopuffer region." },
  weaviate: { site: "https://weaviate.io", docs: "https://docs.weaviate.io/weaviate", logo: "/engine-weaviate.ico", description: "Inspect Weaviate collections through its HTTP API." },
  prometheus: { site: "https://prometheus.io", docs: "https://prometheus.io/docs/", logo: "/engine-prometheus.svg", description: "List Prometheus metric names through its HTTP API." },
};

function renderConnectorCards(items) {
  const cards = get("database-cards");
  const available = new Set(connectors.map(connector => connector.id));
  const catalog = items.filter(connector => Object.hasOwn(connectorCardDetails, connector.id));
  cards.replaceChildren();
  if (!catalog.length) cards.append(node("p", "No supported databases are available."));
  for (const [category, items] of connectorGroups(catalog)) {
    const group = node("details", undefined, "database-group");
    group.open = true;
    group.dataset.category = category;
    const summary = node("summary", undefined, "database-group-summary");
    summary.append(node("span", category), node("span", `${items.length} ${items.length === 1 ? "database" : "databases"}`, "database-group-count"));
    const grid = node("ul", undefined, "product-grid engine-grid");
    grid.setAttribute("role", "list");
    group.append(summary, grid);
    for (const connector of items) {
      const details = connectorCardDetails[connector.id];
      const card = node("li");
      if (details.logo) {
        const mark = node("a");
        mark.className = "engine-mark";
        mark.href = details.site;
        mark.setAttribute("aria-label", connector.label + " website");
        const logo = node("img");
        logo.src = details.logo;
        logo.alt = "";
        logo.loading = "lazy";
        mark.append(logo);
        card.append(mark);
      }

      const mode = connectorModeLabel(connector);
      const docs = node("a", "Documentation ↗");
      docs.className = "engine-docs";
      docs.href = details.docs;
      docs.target = "_blank";
      docs.rel = "noopener noreferrer";
      docs.setAttribute("aria-label", connector.label + " documentation");
      const actions = node("div");
      actions.className = "engine-actions";
      const configure = node("a", "Open connection workspace", "engine-connect-link");
      configure.href = "/connectors/open?connector=" + encodeURIComponent(connector.id);
      configure.setAttribute("aria-label", "Open " + connector.label + " connection workspace");
      actions.append(configure);
      actions.append(docs);
      const documentEngine = connector.id === "pgvector" ? "postgresql" : connector.id;
      if (["qdrant", "postgresql", "mariadb"].includes(documentEngine)) {
        const upload = node("button", "Upload PDF");
        upload.type = "button";
        upload.dataset.workspaceTarget = "tab-documents";
        upload.dataset.workspaceFocus = "document-pdf";
        upload.dataset.documentEngine = documentEngine;
        upload.dataset.localDocument = "";
        upload.hidden = savedAi?.local_qdrant_documents ? documentEngine !== "qdrant" : !savedAi?.local_setup_available;
        upload.setAttribute("aria-label", "Upload PDF to " + connector.label);
        actions.append(upload);
      }
      const titleRow = node("div", undefined, "engine-title-row");
      titleRow.append(node("h5", connector.label));
      if (window.AnalyzerUI?.maturityBadge) titleRow.append(window.AnalyzerUI.maturityBadge(connector, node));
      else if (mode) titleRow.append(node("small", mode, "engine-capability"));
      card.append(titleRow);
      card.append(node("p", details.description));
      if (connector.ai) {
        const capability = connector.ai;
        const runsQueries = ["full", "dialect"].includes(capability.nl_analytics) &&
          ["sql", "mongodb"].includes(capability.query_language);
        const nativeSummary = ["redis", "valkey", "elasticsearch", "opensearch"].includes(connector.id);
        const aiLabel = runsQueries ? "AI query planning and analysis" :
          nativeSummary ? "Catalog Q&A and native preview summaries" : "AI catalog Q&A after inspection";
        card.append(node("p", aiLabel, "scale-note"));
      }
      card.append(actions);
      if (!available.has(connector.id)) {
        const preview = node("details", undefined, "engine-connection-preview");
        const summary = node("summary", "View connection form");
        summary.setAttribute("aria-label", "View " + connector.label + " connection form");
        const fields = node("fieldset");
        fields.disabled = true;
        const legend = node("legend", connector.label + " connection settings");
        renderConnectorFields(fields, connector);
        fields.prepend(legend);
        preview.append(summary, node("p", "Live credentials are entered in the connector’s local workspace.", "scale-note"), fields);
        card.append(preview);
      }
      grid.append(card);
    }
    cards.append(group);
  }
}

async function loadConnectors() {
  try {
    const response = await fetch("/connectors");
    if (!response.ok) throw new Error("Could not load database connectors.");
    connectors = await response.json();
    populateConnectorSelect(engine);
    try {
      renderConnectorCards(await getJSON("/connectors?view=catalog"));
    } catch {
      get("database-cards").textContent = "Could not load the database connector catalog.";
    }
    document.dispatchEvent(new Event("database-connectors-ready"));
    engine.disabled = false;
    updateEngine();
    const destination = new URLSearchParams(location.search);
    const requested = destination.get("connector");
    if (requested) {
      selectWorkspaceTab(get("tab-connection"), false);
      if (!connectors.some(item => item.id === requested)) {
        get("connection-status").textContent = "This deployment offers built-in demo sources. Open Database Analyzer locally to set up this live connector.";
        return;
      }
      const workspace = await post("/connector-workspace", { connector: requested });
      sessionStorage.setItem("analyzer-active-workspace", workspace.id);
      sessionStorage.removeItem("analyzer-open-workspace-overview");
      location.replace(workspace.redirect_url);
      return;
    }
    const snapshot = localStorage.getItem(workspaceStorageKey("analyzer-snapshot"));
    const configured = destination.get("connection-engine");
    if (!snapshot && configured && connectors.some(item => item.id === configured)) {
      engine.value = configured;
      updateEngine();
      connection.querySelector('button[type="submit"]').disabled = false;
      get("connection-status").textContent = "Enter connection settings and run a readiness check or inspect the database.";
      return;
    }
    if (snapshot) {
      try {
        let saved;
        try {
          saved = (await getJSON("/workspace-databases")).find((item) => item.snapshot_id === snapshot);
        } catch {
          saved = undefined;
        }
        if (saved) {
          await restoreWorkspaceDatabase(saved.source);
          connection.querySelector("button").disabled = false;
          return;
        }
        let previous = await getJSON(`/catalogs/${encodeURIComponent(snapshot)}`);
        const demoAvailable = connectors.some((item) => item.id === previous.demo_id);
        const source = demoAvailable ? { engine: previous.demo_id, config: {} } : null;
        engine.value = demoAvailable ? previous.demo_id : previous.connector_id ?? previous.engine;
        updateEngine();
        if (source) {
          try {
            previous = await post("/inspect", source);
          } catch {
            // Keep the saved example available when the server cannot refresh it.
          }
        }
        applySchema(previous, source);
        connection.querySelector("button").disabled = false;
        return;
      } catch {
        localStorage.removeItem(workspaceStorageKey("analyzer-snapshot"));
      }
    }
    const first = connectors[0];
    if (first?.id === "demo") await loadSchema({ engine: first.id, config: {} });
    else connection.querySelector("button").disabled = false;
  } catch (error) {
    get("connection-status").textContent = error.message;
    const cards = get("database-cards");
    if (!cards.querySelector(".database-group")) {
      cards.textContent = "Could not load supported databases.";
    }
  }
}

const tablePageForm = get("table-page-form");
let tableBrowseRequest;
let tableBrowsePage = 1;
let tableBrowseRun = 0;

function openTableBrowser(table) {
  tableBrowseRequest = { ...reportSource, snapshot_id: schema.snapshot_id, table };
  get("table-browser-title").textContent = table + " · rows";
  setTablePagingEnabled(true);
  showTablePage(1);
}

async function showTablePage(page) {
  if (!tableBrowseRequest) return;
  const run = ++tableBrowseRun;
  const size = Number(tablePageForm.elements.size.value);
  const offset = (page - 1) * size;
  const previous = get("table-page-previous");
  const next = get("table-page-next");
  const status = get("table-browser-status");
  const output = get("table-browser-rows");
  previous.disabled = next.disabled = true;
  output.replaceChildren();
  tablePageForm.elements.page.value = String(page);
  status.textContent = "Loading page " + page + "…";
  try {
    const result = await post("/table-page", { ...tableBrowseRequest, offset, size });
    if (run !== tableBrowseRun) return;
    tableBrowsePage = page;
    if (result.rows.length) output.append(reportResultTable(result));
    const range = result.rows.length ? "Rows " + (offset + 1) + "–" + (offset + result.rows.length) : "No rows on this page";
    status.textContent = range + " · Page " + page + (result.column_limit ? " · First 24 supported columns" : "");
    next.disabled = !result.more || offset + size > 1000000;
  } catch (error) {
    if (run === tableBrowseRun) {
      tableBrowsePage = page;
      status.textContent = error.message;
    }
  } finally {
    if (run === tableBrowseRun) previous.disabled = page <= 1;
  }
}

tablePageForm.addEventListener("submit", (event) => {
  event.preventDefault();
  showTablePage(tablePageForm.elements.page.valueAsNumber);
});
tablePageForm.elements.size.addEventListener("change", () => showTablePage(1));
get("table-page-previous").addEventListener("click", () => showTablePage(tableBrowsePage - 1));
get("table-page-next").addEventListener("click", () => showTablePage(tableBrowsePage + 1));
function setTablePagingEnabled(enabled) {
  tablePageForm.elements.size.disabled = tablePageForm.elements.page.disabled =
    tablePageForm.querySelector('button[type="submit"]').disabled = get("refresh-table-rows").disabled = !enabled;
}

function resetTableRows(message = "Select a table to see its rows.") {
  clearKeyBrowser();
  get("table-browser").hidden = false;
  tableBrowseRequest = undefined;
  tableBrowseRun++;
  tableBrowsePage = 1;
  tablePageForm.elements.page.value = "1";
  get("table-browser-title").textContent = "Table rows";
  get("table-browser-rows").replaceChildren();
  get("table-browser-status").textContent = message;
  setTablePagingEnabled(false);
  get("table-page-next").disabled = get("table-page-previous").disabled = true;
  const build = get("build-table-report");
  build.disabled = true;
  build.onclick = null;
  get("object-action-status").textContent = "";
}

get("refresh-table-rows").addEventListener("click", () => showTablePage(tableBrowsePage));

function vectorType(type) {
  return /(?:^|\.)(vector|halfvec|sparsevec)(?:\((\d+)\))?$/i.exec(type ?? "");
}

function vectorIndexes(object) {
  return object.indexes.filter(index => ["hnsw", "ivfflat"].includes(index.method));
}

function relationalVectorPanel(object) {
  const source = reportSource;
  const snapshot = schema?.snapshot_id;
  if (!source || !snapshot) return;
  const existingOnly = ["sqlserver", "oracle", "mongodb", "bigquery"].includes(source.engine);
  const mongo = source.engine === "mongodb";
  if (mongo ? object.kind !== "collection" : object.kind !== "table") return;
  if (!existingOnly && !(source.engine === "postgresql" || source.connector_id === "mariadb")) return;
  const vectors = object.fields.filter(field => vectorType(field.type)?.[1].toLowerCase() === "vector");
  const texts = object.fields.filter(field => /(?:char|text)/i.test(field.type ?? "") && !field.type.endsWith("[]"));
  if (!existingOnly && (!vectors.length || !texts.length)) return;
  const panel = node("section", undefined, "workspace-card");
  panel.append(node("h3", "Hybrid vector search"),
    node("p", mongo
      ? "Search an existing MongoDB vector index. Optional keyword ranking applies to the first 100 vector matches."
      : "Search by meaning, optionally boost a keyword phrase, and filter on a relational column."));
  const form = node("form");
  const fields = node("div", undefined, "report-fields");
  const add = (label, control, name) => {
    const wrapper = node("label", label);
    control.name = name;
    wrapper.append(control);
    fields.append(wrapper);
    return control;
  };
  const select = (label, name, choices, optional) => {
    const control = add(label, node("select"), name);
    if (optional) control.append(new Option("No filter", ""));
    for (const value of choices) control.append(new Option(value.label ?? value.name, value.value ?? value.name));
    return control;
  };
  const textInput = (label, name, limit) => {
    const input = add(label, node("input"), name);
    input.maxLength = limit;
    return input;
  };
  if (existingOnly) {
    textInput(mongo ? "Vector index name" : "Record ID column", mongo ? "vector_index" : "key_column", 200).required = true;
    textInput(mongo ? "Source text field" : "Source text column", "text_column", 200).required = true;
    textInput(mongo ? "Vector field" : "Vector column", "vector_column", 200).required = true;
  } else {
    select("Source text", "text_column", texts);
    select("Vector column", "vector_column", vectors);
  }
  const generator = !existingOnly && select("Embedding source", "generator", [
    { label: "Local Ollama", value: "ollama" }, { label: "Configured database function", value: "database" },
  ]);
  const model = textInput("Ollama embedding model", "model", 150);
  model.value = "nomic-embed-text";
  if (generator) generator.addEventListener("change", () => { model.parentElement.hidden = generator.value === "database"; });
  const query = textInput("Search by meaning", "query", 600);
  textInput("Boost keyword phrase (optional)", "keyword", 50);
  const filter = existingOnly
    ? textInput(mongo ? "Indexed string filter field (optional)" : "Exact filter column (optional)", "filter_column", 200)
    : select("Exact filter (optional)", "filter_column", object.fields.filter(field => !vectorType(field.type)), true);
  const filterValue = textInput("Filter value", "filter_value", 250);
  filterValue.parentElement.hidden = true;
  filter.addEventListener("change", () => { filterValue.parentElement.hidden = !filter.value; });
  filter.addEventListener("input", () => { filterValue.parentElement.hidden = !filter.value; });
  const actions = node("div", undefined, "report-actions");
  const search = node("button", "Search");
  const generate = node("button", "Fill empty embeddings");
  generate.type = "button";
  const status = node("p");
  status.setAttribute("role", "status");
  const output = node("div", undefined, "table-wrap");
  const confirm = node("input");
  confirm.type = "checkbox";
  const approval = node("label");
  approval.append(confirm, document.createTextNode(" Allow writing up to 24 empty vector cells in this table"));
  actions.append(search);
  if (!existingOnly) actions.append(generate);
  form.append(fields, actions);
  if (!existingOnly) form.append(approval);
  form.append(node("p", existingOnly
    ? "Use the same Ollama embedding model that produced the stored vectors." + (source.engine === "bigquery" ? " BigQuery may bill for the query, with a 1 GiB scan limit." : "")
    : "Use the same model for existing vectors, generated embeddings, and searches. Embedding generation processes text up to 1,200 characters per row."), status, output);
  panel.append(form);
  const run = async (index) => {
    if (index ? !confirm.checked : !query.value.trim()) {
      status.textContent = index ? "Confirm the write before generating embeddings." : "Enter a search question.";
      return;
    }
    if (schema?.snapshot_id !== snapshot || reportSource !== source) return;
    const payload = { ...source, ...Object.fromEntries(new FormData(form)), snapshot_id: snapshot, table: object.name,
      in_database: Boolean(generator && generator.value === "database"), confirm: index && confirm.checked };
    delete payload.generator;
    search.disabled = generate.disabled = true;
    confirm.checked = false;
    status.textContent = index ? "Generating embeddings…" : "Searching vectors and relational fields…";
    output.replaceChildren();
    try {
      const result = await post(index ? "/relational-vector-index" : "/relational-vector-search", payload);
      if (index) status.textContent = `Stored ${result.indexed} embeddings from ${result.selected} eligible rows.`;
      else {
        status.textContent = `${result.rows.length} matches · up to 20 results · ${mongo ? "higher vector score" : "lower cosine distance"} is closer.`;
        if (result.rows.length) output.append(reportResultTable(result));
      }
    } catch (error) {
      status.textContent = error.message;
    } finally {
      search.disabled = generate.disabled = false;
    }
  };
  form.addEventListener("submit", event => { event.preventDefault(); void run(false); });
  generate.addEventListener("click", () => { void run(true); });
  return panel;
}

function showObject(object) {
  resetTableRows();
  get("object-title").textContent = object.name;
  const details = get("object-details");
  details.replaceChildren();
  if (object.kind === "table" || object.kind === "collection") {
    const ask = node("button", "Ask about " + object.name);
    ask.type = "button";
    ask.addEventListener("click", () => {
      chatMode = "schema";
      currentChatThread().draft = `What fields and relationships should I know about in ${object.name}?`;
      updateChatMode();
      selectWorkspaceTab(get("tab-chat"));
      get("prompt").focus();
    });
    details.append(ask);
  }
  const hybridSearch = relationalVectorPanel(object);
  if (hybridSearch) details.append(hybridSearch);
  if (schema?.snapshot_id) {
    const snapshot = schema.snapshot_id;
    const map = node("details", undefined, "workspace-card");
    const output = node("div", undefined, "table-wrap");
    const status = node("p");
    const suggest = node("button", "Generate AI descriptions");
    suggest.type = "button";
    status.setAttribute("role", "status");
    map.append(node("summary", "Semantic map"), suggest, status, output);
    let loaded = false;
    const loadMap = async generate => {
      loaded = true;
      suggest.disabled = true;
      status.textContent = generate ? "Generating descriptions from schema metadata…" : "Loading descriptions…";
      try {
        const result = await post("/semantic-map", { snapshot_id: snapshot, table: object.name, generate });
        if (schema?.snapshot_id !== snapshot) return;
        status.textContent = result.table.description + " · " + result.table.origin;
        if (result.columns.length) output.replaceChildren(reportResultTable({
          headers: ["Column", "Meaning", "Basis"],
          rows: result.columns.map(column => [column.name, column.description, column.origin]),
        }));
      } catch (error) {
        status.textContent = error.message;
        loaded = false;
      } finally {
        suggest.disabled = false;
      }
    };
    suggest.addEventListener("click", () => void loadMap(true));
    map.addEventListener("toggle", () => {
      if (map.open && !loaded) void loadMap(false);
    });
    details.append(map);
  }
  if (connectors.some(connector => connector.id === schema.engine && connector.mode === "metadata")) {
    get("table-browser").hidden = true;
    details.append(node("p", object.description || "Object type: " + object.kind));
    return;
  }
  if (object.kind === "keyspace") {
    get("table-browser").hidden = true;
    get("key-browser").hidden = false;
    details.append(node("p", "Browse key names, types, and expiration metadata. A scan can return duplicate keys if the keyspace changes."));
    keyScanForm.elements.pattern.disabled = keyScanForm.querySelector("button").disabled = !reportSource;
    if (reportSource) scanKeys();
    else get("key-scan-status").textContent = "Reconnect to scan keys.";
    return;
  }
  const columns = reportFields(object).slice(0, 8).map((field) => field.name);
  if (columns.length && reportSource) {
    openTableBrowser(object.name);
    const browse = get("build-table-report");
    browse.disabled = false;
    const run = async () => {
      browse.disabled = true;
      try {
        await applyReportPlan({ table: object.name, operation: "detail", chart: "table", columns });
        if (browse.onclick !== run) return;
        selectWorkspaceTab(get("tab-reports"));
        get("saved-report-select").value = get("saved-report-name").value = "";
        get("report-status").textContent = "Choose columns or add filters, then review the report.";
        get("report-builder").querySelector('button[type="submit"]').focus();
      } catch (error) {
        if (browse.onclick === run) get("object-action-status").textContent = error.message;
      } finally {
        if (browse.onclick === run) browse.disabled = false;
      }
    };
    browse.onclick = run;
  } else {
    get("table-browser-status").textContent = reportSource
      ? "This object has no supported fields to display."
      : "Reconnect the database to see rows.";
  }
  if (schema.engine === "mongodb") {
    details.append(node("p", object.sample_count == null
      ? "Document sampling was skipped."
      : `Field types observed in ${object.sample_count} sampled documents.`));
  }
  if (schema.engine === "postgresql") {
    const columns = object.fields.flatMap(field => {
      const type = vectorType(field.type);
      return type ? [`${field.name} · ${type[1]}${type[2] ? ` · ${type[2]} dimensions` : ""}`] : [];
    });
    const indexes = vectorIndexes(object).map(index => `${index.name} · ${index.method.toUpperCase()}`);
    if (columns.length || indexes.length) {
      const vectorInfo = node("div", undefined, "feature-block");
      const entries = node("ul");
      entries.append(...[...columns, ...indexes].map(entry => node("li", entry)));
      vectorInfo.append(node("h3", "Vector columns and indexes"), entries);
      details.append(vectorInfo);
    }
  }
  const table = node("table");
  const header = table.createTHead().insertRow();
  for (const title of ["Field", "Type", "Constraints", "Default"]) {
    header.append(node("th", title));
  }
  const body = table.createTBody();
  for (const field of object.fields) {
    const row = body.insertRow();
    const constraints = [
      field.primary_key_position || field.column_key === "PRI" ? "Primary key" : "",
      field.not_null || field.nullable === "NO" ? "NOT NULL" : "",
      field.extra,
      field.source === "sample" ? "Sampled" : "",
      field.source === "validator" ? (field.required ? "Validator requires field" : "Validator") : "",
      field.observed_type ? `Observed type: ${field.observed_type}` : "",
    ].filter(Boolean).join(", ");
    for (const value of [field.name, field.type, constraints, field.default_value]) {
      row.insertCell().textContent = value ?? "—";
    }
  }
  const tableWrap = node("div", undefined, "table-wrap");
  tableWrap.append(table);
  const columnsPanel = node("div", undefined, "inspector-columns");
  columnsPanel.append(node("h3", "Columns"), tableWrap);
  details.append(columnsPanel);
  if (schema.engine !== "mongodb" && object.kind.includes("table")) addRelationshipExplorer(details, object);
  const groups = [["Indexes", object.indexes]];
  if (schema.engine !== "mongodb") groups.unshift(["Foreign keys", object.references]);
  if (object.constraints) groups.push(["Constraints", object.constraints]);
  if (object.validator) groups.push(["Collection validator", [object.validator]]);
  for (const [title, entries] of groups) {
    const group = node("div", undefined, "feature-block");
    group.append(node("h3", `${title} (${entries.length})`));
    group.append(node("pre", JSON.stringify(entries, null, 2)));
    details.append(group);
  }
}

const schemaPageSize = 50;
let schemaPage = 0;
let matchingSchemaObjects = [];

function updateSchemaSearch() {
  schemaPage = 0;
  matchingSchemaObjects = visibleObjects();
  renderTree();
}

function visibleObjects() {
  const filter = get("search").value.trim().toLowerCase();
  const vectorOnly = get("vector-objects-only").checked;
  return schema.objects.filter(object =>
    (!vectorOnly || object.fields.some(field => vectorType(field.type)) || vectorIndexes(object).length > 0) &&
    (!filter || object.name.toLowerCase().includes(filter) ||
      object.fields.some(field => field.name.toLowerCase().includes(filter) || String(field.type ?? "").toLowerCase().includes(filter))));
}

function renderTree() {
  const tree = get("tree");
  tree.replaceChildren();
  const start = schemaPage * schemaPageSize;
  const objects = matchingSchemaObjects.slice(start, start + schemaPageSize);
  const total = matchingSchemaObjects.length;
  get("schema-previous").disabled = schemaPage === 0;
  get("schema-next").disabled = start + objects.length >= total;
  get("schema-page-status").textContent = total ? (start + 1) + "–" + (start + objects.length) + " of " + total : "0 objects";
  tree.scrollTop = 0;
  const namespace = objects[0]?.namespace;
  if (namespace) tree.append(node("p", namespace));
  for (const object of objects) {
    const branch = node("div", undefined, "schema-object-row");
    const label = node("span", object.name, "schema-object-label");
    label.append(node("small", object.kind));
    branch.append(label);
    const inspect = node("button", "View details", "tree-link");
    inspect.addEventListener("click", () => showObject(object));
    branch.append(inspect);
    tree.append(branch);
  }
  if (!objects.length) tree.append(node("p", "No matching schema objects."));
}

async function showBoundedSample(config) {
  const box = get("connection-sample");
  const object = schema?.objects?.[0]?.name;
  if (!box || !object || !schema?.snapshot_id) {
    if (box) box.hidden = true;
    return;
  }
  const snapshot = schema.snapshot_id;
  box.hidden = false;
  box.replaceChildren(node("h3", "Capped read"), node("p", "Reading up to 10 rows from " + object + "…"));
  try {
    const sample = await post("/bounded-read", { ...config, snapshot_id: snapshot, object, limit: 10 });
    if (schema?.snapshot_id !== snapshot) return;
    box.replaceChildren(node("h3", `${sample.language} · ${object}`), node("p", sample.note || sample.status), node("pre", sample.command));
    if (sample.rows?.length) box.append(sampleTable(sample.headers, sample.rows));
  } catch (error) {
    box.replaceChildren(node("p", error.message));
  }
}

function sampleTable(headers, rows) {
  const table = node("table");
  const head = node("tr");
  for (const header of headers || []) head.append(node("th", String(header)));
  table.append(head);
  for (const row of rows) {
    const line = node("tr");
    for (const cell of row) line.append(node("td", cell == null ? "" : String(cell)));
    table.append(line);
  }
  const wrap = node("div", undefined, "table-wrap");
  wrap.append(table);
  return wrap;
}

async function loadSchema(config) {
  config = sourceForConnector(config);
  const button = connection.querySelector("button");
  button.disabled = get("try-sample").disabled = true;
  get("connection-status").textContent = "Reading schema…";
  try {
    applySchema(await post("/inspect", config), config);
    void showBoundedSample(config);
  } catch (error) {
    get("connection-status").textContent = error.message;
  } finally {
    button.disabled = get("try-sample").disabled = false;
  }
}

get("try-sample").addEventListener("click", () => {
  if (connection.querySelector('button[type="submit"]').disabled) return;
  engine.value = "demo";
  updateEngine();
  loadSchema({ engine: "demo", config: {} });
});

get("browse-schema").addEventListener("click", () => selectWorkspaceTab(get("tab-schema")));

function renderCatalogPreview(catalog) {
  const format = new Intl.NumberFormat();
  get("catalog-engine").textContent = catalog.engine;
  get("catalog-object-count").textContent = format.format(catalog.objects.length);
  get("catalog-field-count").textContent = format.format(catalog.objects.reduce((total, object) => total + object.fields.length, 0));
  const entries = catalog.objects.slice(0, 4).map((object) => {
    const entry = node("button", undefined, "catalog-object");
    entry.type = "button";
    entry.append(node("code", object.name), node("span", object.kind));
    entry.addEventListener("click", () => {
      selectWorkspaceTab(get("tab-schema"));
      showObject(object);
    });
    return entry;
  });
  get("catalog-preview-objects").replaceChildren(...entries);
  get("catalog-preview").hidden = false;
}

function applySchema(catalog, source) {
  resetTableRows();
  schema = catalog;
  if (!get("panel-settings").hidden) loadDatabaseContext();
  if (schema.snapshot_id) localStorage.setItem(workspaceStorageKey("analyzer-snapshot"), schema.snapshot_id);
  setReportSource(schema, source);
  document.dispatchEvent(new Event("database-schema-ready"));
  setWorkspaceSource(schema);
  setHealthSource(source, schema);
  get("demo-description").textContent = schema.demo?.description ?? "";
  get("demo-description").hidden = !schema.demo;
  analysisJob = undefined;
  analysisReport = "";
  resetImprovements();
  get("analysis-report").hidden = true;
  get("analysis-report").textContent = "";
  get("analysis-status").textContent = "";
  get("cancel-analysis").hidden = true;
  get("analyze").disabled = schema.objects.length === 0;
  resetChatThreads();
  get("source").dataset.state = source ? "connected" : "snapshot";
  get("source").textContent = schema.demo?.label ?? `${schema.database} · ${schema.engine}`;
  get("source").title = get("source").textContent;
  get("home-connection").dataset.state = get("source").dataset.state;
  get("home-source").textContent = get("source").textContent;
  get("home-object-count").textContent = `${new Intl.NumberFormat().format(schema.objects.length)} ${schema.objects.length === 1 ? "object" : "objects"}`;
  get("home-schema-summary").hidden = false;
  get("search").value = "";
  get("vector-objects-only").checked = false;
  get("vector-filter").hidden = (schema.engine !== "postgresql" && schema.connector_id !== "mariadb") ||
    !schema.objects.some(object => object.fields.some(field => vectorType(field.type)) || vectorIndexes(object).length > 0);
  get("search").disabled = get("export").disabled = false;
  get("object-title").textContent = "Schema details";
  get("object-details").replaceChildren(node("p", "Select a schema object to inspect its fields and indexes."));
  updateSchemaSearch();
  renderCatalogPreview(catalog);
  const keyspace = schema.objects.find(object => object.kind === "keyspace");
  if (keyspace) showObject(keyspace);
  get("connection-status").textContent = source
    ? `Loaded ${schema.objects.length} schema objects.`
    : `Restored ${schema.objects.length} schema objects. Reconnect to run data reports.`;
  restoreAnalysis(schema.snapshot_id);
  void loadWorkspaceDatabases();
}

let workspaceDatabaseRequest = 0;

async function loadWorkspaceDatabases() {
  const list = get("workspace-databases-list");
  const status = get("workspace-databases-status");
  if (!list || !status) return;
  const request = ++workspaceDatabaseRequest;
  try {
    const rows = await getJSON("/workspace-databases");
    if (request !== workspaceDatabaseRequest) return;
    list.replaceChildren();
    if (!rows.length) {
      status.textContent = "Inspect a database to keep it here. Opening one leaves the others in the list.";
      return;
    }
    status.textContent = rows.length === 1
      ? "1 database in this workspace. A question can use it."
      : `${rows.length} databases in this workspace. A question can use every one.`;
    for (const item of rows) {
      const card = node("div", undefined, "report-actions");
      const openNow = item.snapshot_id && item.snapshot_id === schema?.snapshot_id;
      const button = node("button", openNow ? "In use" : "Open");
      button.type = "button";
      button.disabled = openNow;
      button.addEventListener("click", () => restoreWorkspaceDatabase(item.source).catch((error) => {
        status.textContent = error.message;
        button.disabled = false;
      }));
      const label = item.label || item.database || item.engine;
      const detail = [item.engine, item.database].filter((part) => part && part !== label).join(" · ");
      card.append(node("strong", label));
      if (detail) card.append(document.createTextNode(" · " + detail + " "));
      else card.append(document.createTextNode(" "));
      card.append(button);
      list.append(card);
    }
  } catch (error) {
    if (request === workspaceDatabaseRequest) status.textContent = error.message;
  }
}

async function restoreWorkspaceDatabase(sourceId) {
  const opened = await post("/workspace-databases/open", { source: sourceId });
  const catalog = await getJSON(`/catalogs/${encodeURIComponent(opened.snapshot_id)}`);
  const source = { engine: opened.engine, connector_id: opened.connector_id, config: opened.config || {} };
  showSavedConnection(source);
  applySchema(catalog, source);
}

function showSavedConnection(source) {
  const id = source.connector_id || source.engine;
  if ([...engine.options].some((option) => option.value === id)) {
    engine.value = id;
    updateEngine();
  }
  const config = source.config || {};
  for (const field of get("connection-fields").querySelectorAll("input")) {
    if (field.type === "password") {
      field.value = "";
      continue;
    }
    if (config[field.name] == null) continue;
    if (field.type === "checkbox") field.checked = Boolean(config[field.name]);
    else field.value = String(config[field.name]);
  }
}

function readConnectionForm() {
  const config = Object.fromEntries(new FormData(connection));
  for (const checkbox of get("connection-fields").querySelectorAll('input[type="checkbox"]')) {
    config[checkbox.name] = checkbox.checked;
  }
  delete config.engine;
  return { engine: engine.value, config };
}

const readiness = get("connection-readiness");
const readinessButton = get("connection-check");
let readinessRun = 0;
connection.addEventListener("input", () => {
  readinessRun++;
  readiness.hidden = true;
  readinessButton.disabled = false;
});
readinessButton.addEventListener("click", async () => {
  if (!connection.reportValidity() || !engine.value) return;
  const run = ++readinessRun;
  readinessButton.disabled = true;
  readiness.hidden = false;
  readiness.replaceChildren(node("li", "Checking connection readiness…"));
  try {
    const result = await post("/connection-readiness", sourceForConnector(readConnectionForm()));
    if (run !== readinessRun) return;
    readiness.replaceChildren(...result.steps.map(step => {
      const item = node("li");
      item.append(node("strong", `${step.label} · ${step.status}`), document.createTextNode(` — ${step.detail}`));
      return item;
    }));
  } catch (error) {
    if (run === readinessRun) readiness.replaceChildren(node("li", error.message));
  } finally {
    if (run === readinessRun) readinessButton.disabled = false;
  }
});

connection.addEventListener("submit", (event) => {
  event.preventDefault();
  const source = readConnectionForm();
  for (const secret of connection.querySelectorAll('input[type="password"]')) secret.value = "";
  loadSchema(source);
});
engine.addEventListener("change", updateEngine);
get("search").addEventListener("input", updateSchemaSearch);
get("vector-objects-only").addEventListener("change", updateSchemaSearch);
get("schema-previous").addEventListener("click", () => { schemaPage--; renderTree(); });
get("schema-next").addEventListener("click", () => { schemaPage++; renderTree(); });
const chatSections = [
  { id: "help", label: "Product help", description: "Find verified answers about using Database Analyzer. On a local installation, similar wording can match a stored answer without a chat model.",
    starters: () => ["How do I connect to a database?", "How do I turn a question into a chart?", "How do I share report rows with a QR code?"] },
  { id: "data", label: "Data Analysis", description: "Ask about connected data. The local Ollama model analyzes the results of a read-only report.",
    starters: (table) => [`What patterns stand out in ${table}?`, `Which categories have the most records in ${table}?`] },
  { id: "schema", label: "Schema Explorer", description: "Understand fields, keys, constraints, and data types.",
    starters: (table) => [`What fields are available in ${table}?`, `Explain the keys and constraints on ${table}.`] },
  { id: "relationships", label: "Relationships", description: "Trace declared relationships and understand join keys and cardinality.",
    starters: (table) => [`What connects to ${table}?`, `Which joins can multiply rows from ${table}?`] },
  { id: "query", label: "Query Drafting", description: "Draft a read-only SQL or MongoDB command for review.",
    starters: (table) => [`Draft a detail report showing useful fields from ${table}.`, `Draft a grouped count report for ${table}.`] },
  { id: "performance", label: "Performance", description: "Review the visible indexes and identify what to check in a query plan.",
    starters: (table) => [`What indexes are declared on ${table}?`, `What should I check in the query plan for ${table}?`] },
  { id: "quality", label: "Data Quality", description: "Design checks for missing values, duplicates, and unexpected data.",
    starters: (table) => [`Suggest data quality checks for ${table}.`, `Which fields could help check for duplicates in ${table}?`] },
  { id: "documentation", label: "Documentation", description: "Turn schema metadata into readable table and field descriptions.",
    starters: (table) => [`Write a short data dictionary for ${table}.`, `Summarize the purpose and fields of ${table}.`] },
  { id: "metrics", label: "Business Metrics", description: "Explore approved definitions and identify the fields and grain behind a metric.",
    starters: (table) => [`What is the likely reporting grain of ${table}?`, `What would I need to define a count metric for ${table}?`] },
];

function currentChatThread() {
  if (!chatThreads.has(chatMode)) chatThreads.set(chatMode, { messages: [], draft: "", status: "", pending: false });
  return chatThreads.get(chatMode);
}

function resetChatThreads() {
  for (const thread of chatThreads.values()) thread.controller?.abort();
  chatThreads.clear();
  updateChatMode();
}

function renderChatThread() {
  const thread = currentChatThread();
  const prompt = get("prompt");
  prompt.value = thread.draft;
  prompt.disabled = get("assistant-send").disabled = (!schema && chatMode !== "help") || thread.pending;
  get("assistant-stop").hidden = !thread.pending;
  get("assistant-new-chat").disabled = !thread.pending && !thread.messages.length && !thread.draft && !thread.status;
  get("assistant-source").textContent = chatMode === "help" ? "Product help" :
    schema ? (schema.demo?.label ?? schema.database ?? schema.engine) : "Inspect a database to ask about its data.";
  for (const starter of get("chat-starters").children) starter.disabled = prompt.disabled;
  get("chat-status").textContent = thread.status;
  get("messages").replaceChildren(...thread.messages.map(({ speaker, content, used, evidence, plan, rowsExamined, snapshot, cacheMatch, matchedQuestion, glossary }) => {
    const item = node("div", undefined, "message");
    item.append(node("strong", speaker), document.createTextNode(content));
    if (matchedQuestion) item.append(node("small", `${cacheMatch === "semantic" ? "Semantic cache hit" : "Exact FAQ match"} · ${matchedQuestion}`, "schema-used"));
    if (speaker !== "You") {
      if (navigator.clipboard?.writeText) {
        const copy = node("button", "Copy answer");
        copy.type = "button";
        copy.addEventListener("click", async () => {
          try {
            await navigator.clipboard.writeText(content);
            get("chat-status").textContent = "Answer copied.";
          } catch {
            get("chat-status").textContent = "Copy failed. Select the answer text to copy it.";
          }
        });
        item.append(copy);
      }
      const trustLines = [];
      if (evidence?.limited) trustLines.push("Result preview is partial — the assistant saw a bounded row set.");
      if (plan && !evidence) trustLines.push("A structured plan was returned without tabular evidence.");
      if (!evidence && !plan && used?.length) trustLines.push("Answer grounded in inspected schema objects listed below.");
      if (!evidence && !plan && !used?.length && chatMode === "help") trustLines.push("Built-in product help — no database rows were queried.");
      if (!evidence && !plan && !used?.length && chatMode !== "help") trustLines.push("No query evidence attached; verify against Explore tables or SQL Runner.");
      if (window.AnalyzerUI?.groundingPanel) {
        item.append(window.AnalyzerUI.groundingPanel(node, {
          title: "What grounded this answer?",
          used,
          glossary,
          sql: evidence?.sql || evidence?.mongosh,
          evidence,
          open: Boolean(evidence || used?.length || glossary?.length),
        }));
      } else if (window.AnalyzerUI?.trustPanel) {
        item.append(window.AnalyzerUI.trustPanel(node, { lines: trustLines, used, open: Boolean(evidence && plan) }));
      } else if (used?.length) {
        item.append(node("small", `Schema consulted: ${used.join(", ")}`, "schema-used"));
      }
    }
    if (evidence && plan) {
      const details = node("details", undefined, "ai-trust");
      details.open = true;
      details.append(node("summary", "Data evidence"), node("p",
        `${rowsExamined} report result rows examined by the assistant${evidence.limited ? " · partial preview" : ""}.`, "ai-trust-line"));
      const operators = { eq: "=", ne: "≠", gt: ">", gte: "≥", lt: "<", lte: "≤" };
      details.append(node("p", (plan.filters ?? []).length ? "Filters: " + plan.filters.map(filter =>
        `${filter.field} ${operators[filter.operator] ?? filter.operator} ${filter.value}`).join("; ") : "No filters applied.", "ai-trust-line"));
      const results = node("div", undefined, "table-wrap");
      if (evidence.rows.length) results.append(reportResultTable(evidence));
      const command = evidence.sql ?? evidence.mongosh;
      if (command) {
        const query = node("details");
        query.append(node("summary", "Inspect read-only query"), node("pre", command +
          (evidence.parameters?.length ? "\n\nParameters in order\n" + JSON.stringify(evidence.parameters) : "")));
        details.append(query);
      }
      details.append(results);
      if (evidence.categories?.length && snapshot === schema?.snapshot_id && reportSource) {
        const action = node("label", "Open contributing records ");
        const select = node("select");
        const records = node("div", undefined, "table-wrap");
        const progress = node("p");
        progress.setAttribute("role", "status");
        select.append(new Option("Choose a category", ""), ...evidence.categories.map((_, index) =>
          new Option(String(evidence.rows[index][0] ?? "(null)"), String(index))));
        let requestID = 0;
        select.addEventListener("change", async () => {
          const run = ++requestID;
          records.replaceChildren();
          progress.textContent = "";
          if (select.value === "" || snapshot !== schema?.snapshot_id) return;
          progress.textContent = "Loading contributing records…";
          try {
            const result = await post("/dashboard-drill", { ...reportSource, ...plan, snapshot_id: snapshot,
              category: evidence.categories[Number(select.value)] });
            if (run !== requestID) return;
            records.append(reportResultTable(result));
            progress.textContent = `${result.rows.length} contributing records${result.limited ? " · limited preview" : ""}.`;
          } catch (error) {
            if (run === requestID) progress.textContent = error.message;
          }
        });
        action.append(select);
        details.append(action, progress, records);
      }
      item.append(details);
    }
    return item;
  }));
}

function updateChatMode() {
  const section = chatSections.find((item) => item.id === chatMode);
  const draft = chatMode === "query";
  const table = schema?.objects.find((object) => object.kind === "table" || object.kind === "collection")?.name ?? "a table";
  const starters = section.starters(table);
  get("chat-section-title").textContent = section.label;
  get("mode-description").textContent = section.description;
  get("assistant-memory-option").hidden = chatMode !== "schema" || savedAi?.provider !== "ollama";
  const prompt = get("prompt");
  prompt.placeholder = "Ask a question or choose a starter above";
  prompt.maxLength = chatMode === "help" ? 320 : draft || chatMode === "data" ? 2000 : 4000;
  get("assistant-send").textContent = draft ? "Draft" : chatMode === "data" ? "Analyze data" : "Ask";
  get("chat-starters").replaceChildren(...starters.map((text) => {
    const button = node("button", text);
    button.type = "button";
    button.addEventListener("click", () => {
      prompt.value = currentChatThread().draft = text;
      prompt.focus();
    });
    return button;
  }));
  for (const button of get("chat-sections").children) {
    button.setAttribute("aria-pressed", String(button.dataset.mode === chatMode));
  }
  renderChatThread();
}

for (const section of chatSections) {
  const button = node("button", section.label);
  button.type = "button";
  button.dataset.mode = section.id;
  button.addEventListener("click", () => {
    chatMode = section.id;
    updateChatMode();
  });
  get("chat-sections").append(button);
}
get("prompt").addEventListener("input", (event) => {
  currentChatThread().draft = event.target.value;
  get("assistant-new-chat").disabled = !event.target.value && !currentChatThread().messages.length && !currentChatThread().status;
});
get("prompt").addEventListener("keydown", (event) => {
  if (event.key !== "Enter" || !(event.ctrlKey || event.metaKey) || event.isComposing) return;
  event.preventDefault();
  question.requestSubmit(get("assistant-send"));
});
get("assistant-stop").addEventListener("click", () => currentChatThread().controller?.abort());
get("assistant-new-chat").addEventListener("click", () => {
  currentChatThread().controller?.abort();
  chatThreads.delete(chatMode);
  renderChatThread();
  get("prompt").focus();
});
updateChatMode();

async function showAnalysisJob(initial, snapshot) {
  if (schema?.snapshot_id !== snapshot) return;
  if (analysisJob !== initial.id) resetImprovements();
  analysisJob = initial.id;
  const status = get("analysis-status");
  const report = get("analysis-report");
  try {
    await watchJob(initial, (job) => {
      if (analysisJob !== job.id || schema?.snapshot_id !== snapshot) return false;
      const pending = job.status === "queued" || job.status === "running";
      get("analyze").disabled = pending;
      get("cancel-analysis").hidden = !pending;
      const progress = job.progress;
      if (job.status === "done") {
        analysisReport = progress.report;
        get("suggest-improvements").disabled = !analysisReport;
        get("improvements-status").textContent = "Generate a change plan from this analysis.";
        report.textContent = analysisReport;
        report.hidden = false;
        status.textContent = `Reviewed ${progress.objects} objects across ${progress.total} batches.`;
      } else if (job.status === "failed" || job.status === "canceled") {
        status.textContent = job.error || "Analysis canceled. Run again to resume from saved batches.";
      } else if (progress.phase === "review") {
        status.textContent = `Reviewed ${progress.completed ?? 0} of ${progress.total} batches…`;
      } else {
        status.textContent = progress.phase === "synthesis" ? "Combining findings…" : "Analysis queued…";
      }
      return true;
    });
  } catch (error) {
    if (schema?.snapshot_id === snapshot && analysisJob === initial.id) {
      status.textContent = error.message;
      get("analyze").disabled = false;
      get("cancel-analysis").hidden = true;
    }
  }
}

let improvementRun = 0;
let improvementPlan = "";

function resetImprovements() {
  improvementRun++;
  improvementPlan = "";
  get("suggest-improvements").disabled = true;
  get("export-improvements").hidden = true;
  get("improvements-list").replaceChildren();
  get("improvements-status").textContent = "Complete a schema analysis to generate suggestions.";
}

get("suggest-improvements").addEventListener("click", async () => {
  resetImprovements();
  const run = improvementRun;
  const status = get("improvements-status");
  status.textContent = "Drafting a change plan…";
  try {
    const items = await post("/database-improvements", { snapshot_id: schema.snapshot_id, job_id: analysisJob });
    if (run !== improvementRun) return;
    const markdown = ["# Database improvement plan", "", `Source: ${schema.database} (${schema.engine})`,
      `Snapshot: ${schema.snapshot_id}`, `Analysis job: ${analysisJob}`];
    for (const item of items) {
      const heading = `${item.title} (${item.priority} priority)`;
      const entry = node("li");
      entry.append(node("h3", heading));
      markdown.push("", "## " + heading);
      for (const [label, value] of [["Evidence", item.evidence], ["Proposed change", item.change],
        ["Verification", item.verification], ["Rollback", item.rollback]]) {
        const paragraph = node("p");
        paragraph.append(node("strong", label + " "), value);
        entry.append(paragraph);
        markdown.push("", `**${label}** — ${value}`);
      }
      get("improvements-list").append(entry);
    }
    if (items.length) improvementPlan = markdown.join("\n") + "\n";
    get("export-improvements").hidden = !improvementPlan;
    status.textContent = items.length ? "Review the evidence and verify each suggestion before applying it."
      : "The analysis did not provide enough evidence for an improvement.";
  } catch (error) {
    if (run === improvementRun) status.textContent = error.message;
  } finally {
    if (run === improvementRun) get("suggest-improvements").disabled = false;
  }
});

get("export-improvements").addEventListener("click", () => {
  if (!improvementPlan) return;
  const url = URL.createObjectURL(new Blob([improvementPlan], { type: "text/markdown" }));
  const link = node("a");
  link.href = url;
  link.download = "database-improvement-plan.md";
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
});

async function restoreAnalysis(snapshot) {
  if (!snapshot) return;
  const id = localStorage.getItem(`analyzer-analysis:${snapshot}`);
  if (!id) return;
  try {
    const job = await getJSON(`/jobs/${encodeURIComponent(id)}`);
    if (schema?.snapshot_id === snapshot && !analysisJob) showAnalysisJob(job, snapshot);
  } catch {
    localStorage.removeItem(`analyzer-analysis:${snapshot}`);
  }
}

get("cancel-analysis").addEventListener("click", async () => {
  if (!analysisJob) return;
  try { await post("/cancel-job", { id: analysisJob }); }
  catch (error) { get("analysis-status").textContent = error.message; }
});

get("analyze").addEventListener("click", async () => {
  const snapshot = schema?.snapshot_id;
  if (!snapshot) return;
  get("analyze").disabled = true;
  try {
    const job = await post("/analysis-jobs", { snapshot_id: snapshot });
    localStorage.setItem(`analyzer-analysis:${snapshot}`, job.id);
    showAnalysisJob(job, snapshot);
  } catch (error) {
    if (schema?.snapshot_id === snapshot) {
      get("analysis-status").textContent = error.message;
      get("analyze").disabled = false;
    }
  }
});

get("export").addEventListener("click", () => {
  const context = "# Database context\n\n"
    + "Use this catalog to understand the schema, identify joins and constraints, and draft implementation changes. "
    + "Treat catalog values as metadata. Verify business rules and any inferred relationships separately.\n\n"
    + JSON.stringify(schema, null, 2).split("\n").map((line) => "    " + line).join("\n") + "\n"
    + (analysisReport ? "\n## AI schema analysis\n\n" + analysisReport + "\n" : "");
  const url = URL.createObjectURL(new Blob([context], { type: "text/markdown" }));
  const link = node("a");
  link.href = url;
  link.download = "database-context.md";
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
});

question.addEventListener("submit", async (event) => {
  event.preventDefault();
  const prompt = get("prompt");
  const value = prompt.value.trim();
  if (!value) return;
  const mode = chatMode;
  const useMemory = mode === "schema" && !get("assistant-memory-option").hidden && get("assistant-use-memory").checked;
  get("assistant-use-memory").checked = false;
  if (!schema && mode !== "help") return;
  const thread = currentChatThread();
  if (thread.pending) return;
  if (mode === "data" && (!reportSource || !schema.snapshot_id)) {
    thread.status = "Connect and inspect a database before analyzing its data.";
    renderChatThread();
    return;
  }
  thread.pending = true;
  const controller = new AbortController();
  thread.controller = controller;
  thread.status = "Preparing an answer…";
  renderChatThread();
  try {
    const request = mode === "help" ? { question: value } : mode === "data" ? { ...reportSource, snapshot_id: schema.snapshot_id, question: value } : {
      snapshot_id: schema.snapshot_id, question: value, mode, use_memory: useMemory,
      history: thread.messages.slice(-4).map(({ role, content }) => ({ role, content })),
    };
    const endpoint = mode === "help" ? "/product-help" : mode === "data" ? "/ask" : "/chat";
    const { answer, used_objects: used, local, evidence, evidence_plan: plan, rows_examined: rowsExamined,
      cache_match: cacheMatch, matched_question: matchedQuestion, glossary } = await post(endpoint, mode === "data" ? { mode, data: request } : request, controller.signal);
    if (controller.signal.aborted) throw controller.signal.reason;
    const label = local ? "Catalog facts" : chatSections.find((section) => section.id === mode).label;
    thread.messages.push({ role: "user", speaker: "You", content: value },
      { role: "assistant", speaker: label, content: answer, used, evidence, plan, rowsExamined, snapshot: request.snapshot_id, cacheMatch, matchedQuestion, glossary });
    thread.draft = "";
    thread.status = "";
  } catch (error) {
    thread.status = controller.signal.aborted ? "Stopped waiting. Your draft is ready to retry." : error.message;
  } finally {
    thread.pending = false;
    thread.controller = undefined;
    if (chatMode === mode && chatThreads.get(mode) === thread) {
      renderChatThread();
      if (!get("panel-chat").hidden) prompt.focus();
    }
  }
});

const memoryPanel = get("assistant-memory");
const memoryForm = get("assistant-memory-form");
const memoryCancel = get("assistant-memory-cancel");
const memoryStatus = get("assistant-memory-status");
let editingMemory = "";

function resetMemoryForm() {
  editingMemory = "";
  memoryForm.reset();
  memoryCancel.hidden = true;
}

async function updateAssistantMemory(input) {
  const submit = memoryForm.querySelector('button[type="submit"]');
  const list = get("assistant-memory-items");
  submit.disabled = true;
  for (const button of list.querySelectorAll("button")) button.disabled = true;
  memoryStatus.textContent = "Updating memory…";
  try {
    const items = await post("/agent-memory", input);
    if (input.action === "save" || (input.action === "delete" && editingMemory === input.id)) resetMemoryForm();
    list.replaceChildren(...items.map(item => {
      const row = node("li");
      const actions = node("div", undefined, "report-actions");
      const edit = node("button", "Edit");
      const remove = node("button", "Delete");
      edit.type = remove.type = "button";
      edit.addEventListener("click", () => {
        editingMemory = item.id;
        memoryForm.elements.title.value = item.title;
        memoryForm.elements.text.value = item.text;
        memoryForm.elements.kind.value = item.kind;
        memoryCancel.hidden = false;
        memoryForm.elements.title.focus();
      });
      remove.addEventListener("click", () => {
        if (window.confirm("Delete this memory note?")) void updateAssistantMemory({ action: "delete", id: item.id });
      });
      actions.append(edit, remove);
      row.append(node("strong", item.title), node("p", item.text),
        node("p", "Expires " + new Date(item.expires * 1000).toLocaleString()), actions);
      return row;
    }));
    memoryStatus.textContent = items.length ? `${items.length} saved notes` : "No saved memory.";
  } catch (error) {
    memoryStatus.textContent = error.message;
  } finally {
    submit.disabled = false;
    for (const button of list.querySelectorAll("button")) button.disabled = false;
  }
}

memoryPanel.addEventListener("toggle", () => {
  if (memoryPanel.open) void updateAssistantMemory({ action: "list" });
});
memoryForm.addEventListener("submit", event => {
  event.preventDefault();
  void updateAssistantMemory({ action: "save", id: editingMemory, ...Object.fromEntries(new FormData(memoryForm)) });
});
memoryCancel.addEventListener("click", resetMemoryForm);

loadAiSettings({ offerSetup: true });
loadConnectors();
const homeSectionMenu = get("home-section-menu");
homeSectionMenu.addEventListener("click", (event) => {
  const link = event.target.closest("a[href^='#']");
  if (!link || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
  const target = get(link.hash.slice(1));
  if (!target) return;
  if (target instanceof HTMLDetailsElement) target.open = true;
  homeSectionMenu.open = false;
  const focusTarget = target.matches("details") ? target.querySelector("summary") : target;
  if (!focusTarget.matches("summary") && !focusTarget.hasAttribute("tabindex")) focusTarget.tabIndex = -1;
  focusTarget.focus({ preventScroll: true });
});
if (location.hash.startsWith("#tab-")) selectWorkspaceTab(get(location.hash.slice(1)), false);
restoreExport();

const contextForm = get("context-form");
const contextStatus = get("context-status");
const contextDocuments = get("context-documents");
const contextControls = get("context-controls");
let contextRefresh = 0;
let contextSource;

async function loadDatabaseContext(message = "") {
  const refresh = ++contextRefresh;
  const snapshot = schema?.snapshot_id;
  if (contextSource !== schema?.source_id) {
    contextSource = schema?.source_id;
    contextForm.reset();
  }
  get("context-source").textContent = snapshot && schema.source_id
    ? "Database · " + (schema.demo?.label ?? schema.database)
    : "Inspect a database to enable context.";
  contextDocuments.replaceChildren();
  contextControls.disabled = true;
  contextStatus.textContent = "";
  if (!snapshot || !schema.source_id) return;
  try {
    const docs = await getJSON("/database-context?snapshot_id=" + encodeURIComponent(snapshot));
    if (refresh !== contextRefresh) return;
    for (const doc of docs) {
      const item = node("li", undefined, "context-document");
      const title = node("strong", doc.name);
      const preview = node("p", doc.text.length > 200 ? doc.text.slice(0, 200) + "…" : doc.text);
      const remove = node("button", "Remove");
      remove.type = "button";
      remove.setAttribute("aria-label", "Remove " + doc.name);
      remove.addEventListener("click", () => changeDatabaseContext(snapshot, { action: "remove", id: doc.id }, "Context removed."));
      item.append(title, preview, remove);
      contextDocuments.append(item);
    }
    contextStatus.textContent = message || (docs.length ? "" : "No context saved for this database yet.");
    contextControls.disabled = false;
  } catch (error) {
    if (refresh === contextRefresh) contextStatus.textContent = error.message;
  }
}

async function changeDatabaseContext(snapshot, request, message) {
  const refresh = contextRefresh;
  contextControls.disabled = true;
  contextDocuments.querySelectorAll("button").forEach(button => { button.disabled = true; });
  try {
    await post("/database-context", { snapshot_id: snapshot, ...request });
    if (refresh !== contextRefresh) return;
    if (request.action === "save") contextForm.reset();
    await loadDatabaseContext(message);
  } catch (error) {
    if (refresh !== contextRefresh) return;
    contextStatus.textContent = error.message;
    contextControls.disabled = false;
    contextDocuments.querySelectorAll("button").forEach(button => { button.disabled = false; });
  }
}

contextForm.addEventListener("submit", async event => {
  event.preventDefault();
  const snapshot = schema?.snapshot_id;
  if (!snapshot) return;
  const refresh = contextRefresh;
  const fields = contextForm.elements;
  let name = fields.title.value;
  let text = fields.notes.value;
  try {
    if (event.submitter?.value === "file") {
      const file = fields.document.files[0];
      if (!file || !/\.(txt|md|markdown|csv|tsv|json|ya?ml|sql|xml|log|rst)$/i.test(file.name)) {
        throw new Error("Choose a supported text file.");
      }
      if (file.size > 64 * 1024) throw new Error("Choose a file up to 64 KiB.");
      name = file.name;
      text = new TextDecoder("utf-8", { fatal: true }).decode(await file.arrayBuffer());
    }
    if (!name.trim() || !text.trim()) throw new Error("Enter a title and notes, or choose a nonempty file.");
  } catch (error) {
    if (refresh === contextRefresh) contextStatus.textContent = error instanceof TypeError ? "Choose a file encoded as UTF-8." : error.message;
    return;
  }
  if (refresh === contextRefresh) await changeDatabaseContext(snapshot, { action: "save", name, text }, "Context saved.");
});

const localWorkspacePicker = get("local-workspace-picker");
const localProfileForm = get("local-profile-form");
const localWorkspaceForm = get("local-workspace-form");
const localWorkspaceStatus = get("local-workspace-status");
let workspaceDirectoryRequest;

async function loadLocalWorkspaces(preferredProfile = "") {
  const request = getJSON("/local-workspaces");
  workspaceDirectoryRequest = request;
  try {
    const directory = await request;
    if (workspaceDirectoryRequest !== request) return;
    if (directory.managed && !directory.workspaces.some(workspace => workspace.id === activeLocalWorkspace) &&
        !new URLSearchParams(location.search).has("connector")) {
      openLocalWorkspace(directory.default_workspace);
      return;
    }
    localProfileForm.hidden = localWorkspaceForm.hidden = Boolean(directory.managed);
    get("workspace-access-guide").textContent = directory.managed
      ? "Choose from the workspaces assigned to this account."
      : "Create a local profile to record who created a workspace. Each workspace has its own AI settings and its own list of databases.";
    const owners = new Map(directory.profiles.map(profile => [profile.id, profile.name]));
    const option = (value, name) => {
      const entry = node("option", name);
      entry.value = value;
      return entry;
    };
    localWorkspacePicker.replaceChildren(
      ...(directory.managed ? [] : [option("", "Default workspace")]),
      ...directory.workspaces.map(workspace => option(workspace.id, workspace.name)),
    );
    const active = directory.workspaces.find(workspace => workspace.id === activeLocalWorkspace);
    localWorkspacePicker.value = active?.id ?? "";
    const owner = localWorkspaceForm.elements.owner;
    const chosenProfile = preferredProfile || owner.value;
    owner.replaceChildren(option("", "Choose a profile"), ...directory.profiles.map(profile => option(profile.id, profile.name)));
    owner.value = owners.has(chosenProfile) ? chosenProfile : "";
    get("local-workspace-owner").textContent = directory.managed ? "Access is managed by the server operator."
      : active ? "Created by " + owners.get(active.owner_id) : "Default workspace uses the application-wide AI settings.";
    get("ai-workspace-scope").textContent = active ? "AI settings for " + active.name : "Application-wide AI settings · Default workspace";
    for (const id of ["console-workspace", "home-workspace"]) {
      get(id).textContent = active?.name ?? "Default workspace";
    }
    const shortcut = get("active-workspace-shortcut");
    shortcut.title = `Open Workspaces · ${active?.name ?? "Default workspace"}`;
    shortcut.setAttribute("aria-label", shortcut.title);
    if (activeLocalWorkspace && !active && !new URLSearchParams(location.search).has("connector")) openLocalWorkspace("");
  } catch (error) {
    if (workspaceDirectoryRequest === request) localWorkspaceStatus.textContent = error.message;
  }
}

function openLocalWorkspace(id) {
  sessionStorage.setItem("analyzer-active-workspace", id);
  sessionStorage.setItem("analyzer-open-workspace-overview", "1");
  window.location.assign("/app");
}

localWorkspacePicker.addEventListener("change", () => openLocalWorkspace(localWorkspacePicker.value));
for (const [form, action] of [[localProfileForm, "profile"], [localWorkspaceForm, "workspace"]]) {
  form.addEventListener("submit", async event => {
    event.preventDefault();
    const data = Object.fromEntries(new FormData(form));
    const button = form.querySelector("button");
    button.disabled = true;
    try {
      const entry = await post("/local-workspaces", { ...data, action });
      if (action === "workspace") {
        openLocalWorkspace(entry.id);
        return;
      }
      form.reset();
      await loadLocalWorkspaces(entry.id);
      localWorkspaceStatus.textContent = "Local profile created. You can use it to create a workspace.";
    } catch (error) {
      localWorkspaceStatus.textContent = error.message;
    } finally {
      button.disabled = false;
    }
  });
}

if (sessionStorage.getItem("analyzer-open-workspace-overview") === "1") {
  sessionStorage.removeItem("analyzer-open-workspace-overview");
  selectWorkspaceTab(get("tab-local-workspaces"));
} else {
  loadLocalWorkspaces();
}

const keyScanForm = get("key-scan-form");
const keyScanNext = get("key-scan-next");
let keyScanSequence = 0;
let keyScanCursor = "0";
let keyScanPattern = "";

function clearKeyBrowser() {
  keyScanSequence++;
  keyScanCursor = "0";
  keyScanPattern = "";
  get("key-browser").hidden = true;
  keyScanForm.reset();
  keyScanNext.disabled = true;
  get("key-scan-results").replaceChildren();
  get("key-scan-status").textContent = "";
}

async function scanKeys(continueScan = false) {
  if (!reportSource || get("key-browser").hidden) return;
  const run = ++keyScanSequence;
  const status = get("key-scan-status");
  const output = get("key-scan-results");
  const scanButton = keyScanForm.querySelector('button[type="submit"]');
  if (!continueScan) {
    keyScanCursor = "0";
    keyScanPattern = keyScanForm.elements.pattern.value;
  }
  scanButton.disabled = keyScanNext.disabled = true;
  status.textContent = "Scanning keys…";
  output.replaceChildren();
  try {
    const page = await post("/key-scan", {
      ...reportSource, snapshot_id: schema.snapshot_id, pattern: keyScanPattern, cursor: keyScanCursor,
    });
    if (run !== keyScanSequence) return;
    keyScanCursor = page.cursor;
    if (page.rows.length) output.append(reportResultTable(page));
    status.textContent = `${page.rows.length} ${page.rows.length === 1 ? "key" : "keys"} on this scan page. ` +
      (page.cursor === "0" ? "Scan complete." : "More pages are available.") +
      (page.omitted ? " Some keys exceeded the preview limits." : "");
    keyScanNext.disabled = page.cursor === "0" || keyScanForm.elements.pattern.value !== keyScanPattern;
  } catch (error) {
    if (run === keyScanSequence) status.textContent = error.message;
  } finally {
    if (run === keyScanSequence) scanButton.disabled = false;
  }
}

keyScanForm.addEventListener("submit", event => {
  event.preventDefault();
  scanKeys();
});
keyScanForm.elements.pattern.addEventListener("input", () => {
  keyScanNext.disabled = keyScanForm.elements.pattern.value !== keyScanPattern || keyScanCursor === "0";
});
keyScanNext.addEventListener("click", () => scanKeys(true));

const advisorForm = get("advisor-form");
const advisorDownload = get("advisor-download");
let currentAdvisorPlan;

get("advisor-example").addEventListener("click", () => {
  advisorForm.elements.use_case.value =
    "We are building an online store. Orders, payments, and stock reservations must stay consistent. " +
    "Customers need fast product search, and the business wants daily sales and inventory dashboards.";
  advisorForm.elements.notes.value =
    "The team runs a small Go service and prefers managed infrastructure. Start with 3,000 orders per day. " +
    "Product search can lag by one minute. Order recovery must be tested before launch.";
  advisorForm.elements.use_case.focus();
});

advisorForm.addEventListener("submit", async event => {
  event.preventDefault();
  const controls = advisorForm.querySelector("fieldset");
  const status = get("advisor-status");
  const { use_case, notes, documents } = advisorForm.elements;
  const files = [...documents.files];
  if (files.length > 4 || files.reduce((total, file) => total + file.size, 0) > 24 * 1024) {
    status.textContent = "Choose up to four files totaling 24 KiB.";
    return;
  }
  controls.disabled = true;
  advisorDownload.disabled = true;
  currentAdvisorPlan = undefined;
  get("advisor-output").replaceChildren();
  get("advisor-empty").hidden = true;
  status.textContent = "Preparing the use case and attachments…";
  try {
    const attachments = await Promise.all(files.map(file => loadAdvisorAttachment(file)));
    status.textContent = "Generating a plan with your workspace’s AI model…";
    currentAdvisorPlan = await post("/database-advisor", {
      use_case: use_case.value, notes: notes.value, documents: attachments,
    });
    renderAdvisorPlan(currentAdvisorPlan);
    status.textContent = "Integration plan ready.";
    advisorDownload.disabled = false;
    if (!get("panel-advisor").hidden) get("advisor-results-title").focus();
  } catch (error) {
    status.textContent = error.message;
    get("advisor-empty").hidden = false;
  } finally {
    controls.disabled = false;
  }
});

async function loadAdvisorAttachment(file) {
  if (!/\.(txt|md|markdown|csv|tsv|json|ya?ml|sql|xml|log|rst)$/i.test(file.name)) {
    throw new Error("Choose a supported text document.");
  }
  try {
    const text = new TextDecoder("utf-8", { fatal: true }).decode(await file.arrayBuffer());
    if (!text.trim() || text.includes("\0")) throw new Error();
    return { name: file.name, text };
  } catch {
    throw new Error("Choose a nonempty UTF-8 text document.");
  }
}

function renderAdvisorPlan(plan) {
  const table = node("div", undefined, "table-wrap");
  table.tabIndex = 0;
  table.setAttribute("aria-label", "Database choices by data type");
  table.append(reportResultTable({
    headers: ["Data", "Database", "Role", "Why", "Trade-off", "App support"],
    rows: plan.choices.map(choice => [choice.data, choice.database, choice.role, choice.why, choice.tradeoff, choice.app_support]),
  }));
  const phases = node("ol", undefined, "advisor-phases");
  for (const phase of plan.phases) {
    const item = node("li");
    const actions = node("ul");
    actions.append(...phase.actions.map(action => node("li", action)));
    item.append(node("h5", phase.name), actions);
    phases.append(item);
  }
  const output = get("advisor-output");
  output.replaceChildren(node("p", plan.summary), node("h4", "Database choices by data type"), table,
    node("h4", "Integration plan"), phases);
  if (plan.questions?.length) {
    const questions = node("ul");
    questions.append(...plan.questions.map(question => node("li", question)));
    output.append(node("h4", "Open questions"), questions);
  }
}

advisorDownload.addEventListener("click", () => {
  const plan = currentAdvisorPlan;
  if (!plan) return;
  const lines = [
    "Database integration plan", "", plan.summary, "", "Database choices",
    ...plan.choices.flatMap(choice => [
      "", choice.data + " → " + choice.database, "Role: " + choice.role, "Why: " + choice.why,
      "Trade-off: " + choice.tradeoff, "App support: " + choice.app_support,
    ]),
    "", "Integration plan",
    ...plan.phases.flatMap((phase, index) => ["", (index + 1) + ". " + phase.name, ...phase.actions.map(action => "   - " + action)]),
  ];
  if (plan.questions?.length) lines.push("", "Open questions", ...plan.questions.map(question => "- " + question));
  const url = URL.createObjectURL(new Blob([lines.join("\n")], { type: "text/plain;charset=utf-8" }));
  const link = node("a");
  link.href = url;
  link.download = "database-integration-plan.txt";
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
});
