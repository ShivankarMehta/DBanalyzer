const sharedStatus = document.getElementById("shared-status");
const sharedContent = document.getElementById("shared-content");
function sharedElement(tag, text) {
  const element = document.createElement(tag);
  if (text !== undefined) element.textContent = text;
  return element;
}

function renderSharedTable(headers, rows) {
  const wrap = sharedElement("div");
  wrap.className = "table-wrap";
  const table = sharedElement("table");
  const heading = table.createTHead().insertRow();
  for (const title of headers) heading.append(sharedElement("th", title));
  const body = table.createTBody();
  for (const values of rows) {
    const row = body.insertRow();
    for (const value of values) row.insertCell().textContent = value ?? "—";
  }
  wrap.append(table);
  sharedContent.append(wrap);
}

async function readSharedSnapshot() {
  const fragment = location.hash.slice(1);
  if (!/^v1\.[a-zA-Z0-9_-]{1,1596}$/.test(fragment)) throw new Error("This share link is missing or invalid.");
  const encoded = fragment.slice(3).replaceAll("-", "+").replaceAll("_", "/");
  const bytes = Uint8Array.from(atob(encoded), (char) => char.charCodeAt(0));
  const reader = new Blob([bytes]).stream().pipeThrough(new DecompressionStream("gzip")).getReader();
  const decoder = new TextDecoder();
  let size = 0, json = "";
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    size += value.length;
    if (size > 131072) {
      await reader.cancel();
      throw new Error("This snapshot exceeds the viewer size limit.");
    }
    json += decoder.decode(value, { stream: true });
  }
  return JSON.parse(json + decoder.decode());
}

async function showSharedSnapshot() {
  const snapshot = await readSharedSnapshot();
  document.getElementById("shared-title").textContent = typeof snapshot.title === "string" ? snapshot.title : "Shared database snapshot";
  if (typeof snapshot.sql === "string") {
    sharedStatus.textContent = "Shared SQL snippet";
    sharedContent.append(sharedElement("pre", snapshot.sql));
    return;
  }
  const { headers, rows, group } = snapshot;
  const scalar = (value) => value == null || ["string", "number", "boolean"].includes(typeof value);
  if (!Array.isArray(headers) || !headers.length || headers.length > 8 || !headers.every((title) => typeof title === "string") ||
      !Array.isArray(rows) || rows.length > 100 || !rows.every((row) => Array.isArray(row) && row.length === headers.length && row.every(scalar))) {
    throw new Error("This snapshot does not contain a supported table.");
  }
  sharedStatus.textContent = rows.length + " shared rows";
  if (!Number.isInteger(group) || group < 0 || group >= headers.length) {
    renderSharedTable(headers, rows);
    return;
  }
  const groups = new Map();
  for (const row of rows) {
    const key = row[group];
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push(row);
  }
  for (const [value, entries] of groups) {
    sharedContent.append(sharedElement("h2", headers[group] + " · " + (value ?? "(empty)")));
    renderSharedTable(headers, entries);
  }
}

showSharedSnapshot().catch(() => { sharedStatus.textContent = "This share link could not be opened. Check that you have the full link."; });
