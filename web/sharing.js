const shareForm = document.getElementById("share-form");
const smtpForm = document.getElementById("share-smtp-form");
let shareSource;
let shareRevision = 0;
const shareViewAddress = shareForm.elements.viewer;
shareViewAddress.value = localStorage.getItem("analyzer-share-viewer") || new URL("/shared", location.origin).href;

function clearShareResult() {
  shareRevision++;
  get("share-result").hidden = true;
  get("share-empty").hidden = false;
  get("share-status").textContent = "";
}

function updateShareKind() {
  const sql = shareForm.elements.kind.value === "sql";
  get("share-row-options").hidden = sql;
  get("share-sql-label").hidden = !sql;
  shareForm.elements.sql.required = sql;
}
shareForm.addEventListener("input", clearShareResult);
shareForm.elements.kind.addEventListener("change", updateShareKind);
updateShareKind();

function fillShareChoices(fieldset, labels) {
  fieldset.replaceChildren(fieldset.querySelector("legend"));
  labels.forEach((text, index) => {
    const input = node("input");
    input.type = "checkbox";
    input.value = String(index);
    input.checked = true;
    const label = node("label");
    label.append(input, node("span", text));
    fieldset.append(label);
  });
}

function openReportShare(report, rows) {
  shareSource = { headers: report.headers, rows };
  const controls = shareForm.elements;
  controls.kind.value = "rows";
  controls.title.value = String(report.title).slice(0, 100) || "Database snapshot";
  controls.group.replaceChildren(new Option("No grouping", ""), ...report.headers.map((title, i) => new Option(title, String(i))));
  fillShareChoices(get("share-columns"), report.headers);
  fillShareChoices(get("share-rows"), rows.map((row, i) => {
    const values = row.slice(0, 3).map((value) => String(value ?? "∅").slice(0, 45));
    return (i + 1) + " · " + values.join(" · ");
  }));
  get("share-selection-status").textContent = rows.length + " rows from the report page. Uncheck any rows or columns to exclude.";
  updateShareKind();
  clearShareResult();
  selectWorkspaceTab(get("tab-sharing"));
  controls.title.focus();
}

function shareSnapshot() {
  const controls = shareForm.elements;
  const title = controls.title.value.trim();
  if (controls.kind.value === "sql") {
    const sql = controls.sql.value.trim();
    if (!sql) throw new Error("Enter the SQL you want to share.");
    return { title, sql };
  }
  if (!shareSource) throw new Error("Run a report and choose Share rows on this page.");
  const checked = (id) => Array.from(get(id).querySelectorAll("input:checked"), (input) => Number(input.value));
  const columns = checked("share-columns");
  const selected = checked("share-rows");
  if (!columns.length || !selected.length) throw new Error("Select at least one column and one row.");
  const grouped = controls.group.value !== "";
  const groupIndex = Number(controls.group.value);
  if (grouped && !columns.includes(groupIndex)) throw new Error("Include the grouping column in the share.");
  const rows = selected.map((index) => columns.map((column) => shareSource.rows[index][column]));
  return { title, headers: columns.map((column) => shareSource.headers[column]), rows,
    group: grouped ? columns.indexOf(groupIndex) : undefined };
}

async function encodeShare(snapshot) {
  const bytes = new TextEncoder().encode(JSON.stringify(snapshot));
  if (bytes.length > 131072) throw new Error("The selection is too large. Choose fewer rows or columns.");
  const compressed = new Blob([bytes]).stream().pipeThrough(new CompressionStream("gzip"));
  const data = new Uint8Array(await new Response(compressed).arrayBuffer());
  if (data.length > 1180) throw new Error("This selection is too large for a QR code. Choose fewer rows or columns, or shorten the SQL.");
  return btoa(String.fromCharCode(...data)).replaceAll("+", "-").replaceAll("/", "_").replace(/=+$/, "");
}

shareForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  clearShareResult();
  const revision = shareRevision;
  const status = get("share-status");
  status.textContent = "Generating QR code…";
  try {
    const viewer = new URL(shareViewAddress.value);
    const loopback = ["127.0.0.1", "localhost", "[::1]"].includes(viewer.hostname);
    if (viewer.username || viewer.password || viewer.hash || (viewer.protocol !== "https:" && !(loopback && viewer.protocol === "http:"))) {
      throw new Error("Enter the share viewer’s HTTPS address or a localhost address.");
    }
    const viewerAddress = viewer.href;
    viewer.hash = "v1." + await encodeShare(shareSnapshot());
    if (viewer.href.length > 1600) throw new Error("The link exceeds the QR size limit. Select less data.");
    const result = await post("/share-qr", { link: viewer.href });
    if (revision !== shareRevision) return;
    localStorage.setItem("analyzer-share-viewer", viewerAddress);
    const png = "data:image/png;base64," + result.png;
    get("share-qr").src = png;
    get("download-share-qr").href = png;
    get("share-link").value = viewer.href;
    get("open-share-link").href = viewer.href;
    get("share-result").hidden = false;
    get("share-empty").hidden = true;
    status.textContent = loopback ? "Share created. This localhost link only opens on a device running the viewer at this address." : "Share created.";
  } catch (error) {
    if (revision === shareRevision) status.textContent = error.message;
  }
});

get("copy-share-link").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText(get("share-link").value);
    get("share-status").textContent = "Link copied.";
  } catch {
    get("share-link").select();
    get("share-status").textContent = "Copy the selected link.";
  }
});

const mailStatus = document.getElementById("share-email-status");
function fillMailSettings(settings) {
  for (const field of ["host", "port", "security", "from", "username"]) smtpForm.elements[field].value = settings[field];
  smtpForm.elements.password.value = "";
  smtpForm.elements.password.placeholder = settings.password_saved ? "Saved password" : "";
}
let loadedMailSettings = false;
async function loadShareEmailSettings() {
  if (loadedMailSettings) return;
  try {
    fillMailSettings(await getJSON("/share-email-settings"));
    loadedMailSettings = true;
  } catch (error) { mailStatus.textContent = error.message; }
}
smtpForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const button = smtpForm.querySelector("button");
  button.disabled = true;
  try {
    const settings = Object.fromEntries(new FormData(smtpForm));
    settings.port = Number(settings.port);
    fillMailSettings(await post("/share-email-settings", settings));
    loadedMailSettings = true;
    mailStatus.textContent = "Email settings saved.";
  } catch (error) { mailStatus.textContent = error.message; }
  finally { button.disabled = false; }
});
document.getElementById("share-email-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const form = event.currentTarget;
  const to = form.elements.to.value.trim();
  const link = get("share-link").value;
  if (!link || get("share-result").hidden) return;
  const loopback = ["127.0.0.1", "localhost", "[::1]"].includes(new URL(link).hostname);
  if (loopback) {
    mailStatus.textContent = "Use an HTTPS viewer address that the recipient can reach, then generate the share again.";
    return;
  }
  const button = form.querySelector("button");
  button.disabled = true;
  mailStatus.textContent = "Sending the link and QR code…";
  try {
    await post("/share-email", { to, link });
    mailStatus.textContent = "The SMTP server accepted the email.";
  } catch (error) { mailStatus.textContent = error.message; }
  finally { button.disabled = false; }
});
