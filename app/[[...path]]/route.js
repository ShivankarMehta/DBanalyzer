import { createReadStream } from "node:fs";
import { join } from "node:path";
import { Readable } from "node:stream";

export const runtime = "nodejs";
export const dynamic = "force-dynamic";

const staticFiles = new Map([
  ["sqlite-scale-benchmark.json", "sqlite-scale-benchmark.json"],
  ["app", "index.html"], ["shared", "shared.html"], ["runner.js", "runner.js"], ["transfer.js", "transfer.js"],
  ["login-theme.js", "login-theme.js"], ["login-tour.js", "login-tour.js"],
  ...["app.webmanifest", "pwa.js", "service-worker.js", "offline.html", "app-icon-192.png", "app-icon-512.png", "database-assistant.webp"].map(name => [name, name]),
  ...["app.js", "reports.js", "health.js", "workspace.js", "dashboard.js", "financial.js", "quality.js", "business.js", "sharing.js", "share-view.js", "style.css", "database-art.webp", "schema-art.webp", "database-logo.webp",
    "product-dashboard.webp", "product-dashboard-light.webp", "engine-sqlite.gif", "engine-mysql.png", "engine-postgresql.png", "engine-mongodb.ico", "engine-redis.png", "engine-valkey.png",
    "home-reports.webp", "home-quality.webp", "home-dashboards.webp", "home-health.webp",
    "home-connections-light.webp", "home-relationships-light.webp", "home-reports-light.webp", "home-quality-light.webp", "home-dashboards-light.webp", "home-health-light.webp",
    "engine-sqlserver.png", "engine-oracle.png", "engine-db2.png", "engine-dynamodb.svg", "engine-firestore.svg", "engine-cassandra.png",
    "engine-scylladb.svg", "engine-hbase.svg", "engine-clickhouse.svg", "engine-snowflake.svg", "engine-bigquery.svg", "engine-redshift.svg",
    "engine-duckdb.png", "engine-neo4j.png", "engine-arangodb.svg", "engine-influxdb.svg", "engine-pinecone.ico", "engine-milvus.png",
    "engine-mariadb.png", "engine-tidb.png", "engine-cockroachdb.png", "engine-yugabytedb.png", "engine-timescaledb.ico", "engine-couchdb.png",
    "engine-couchbase.svg", "engine-elasticsearch.png", "engine-opensearch.webp", "engine-qdrant.png", "engine-weaviate.ico", "engine-prometheus.svg",
    "vendor/echarts.min.js", "vendor/tabulator.min.js", "vendor/tabulator_midnight.min.css",
    "vendor/echarts.LICENSE", "vendor/echarts.NOTICE", "vendor/tabulator.LICENSE"].map((name) => [name, name]),
]);
const getRoutes = new Set(["account-profile", "local-workspaces", "database-context", "workspace", "schema-versions", "schema-diff", "report-joins", "health-history", "health-events",
  "scale-results", "ai-usage", "metrics", "share-email-settings", "ai-settings", "connectors", "transfer-runs"]);
const postRoutes = new Set(["account-profile", "database-advisor", "key-scan", "local-workspaces", "database-context", "database-runner", "database-improvements", "financial-dashboard-draft", "financial-dashboard-save",
  "financial-dashboard-explain", "dashboard-xlsx", "workspace", "report-explain", "health", "health-policy",
  "health-explain", "ai-usage", "analysis-jobs", "export-jobs", "cancel-job", "report-command", "transfer-tables", "transfer-preview", "transfer-runs",
  "report-draft", "report", "table-page", "dashboard-drill", "quality-check", "health-monitor", "report-xlsx", "analyze", "inspect", "ai-settings", "local-ai-setup", "chat", "chat-data", "store-demo-explain", "document-upload", "document-question", "share-qr", "share-email", "share-email-settings"]);
const securityHeaders = {
  "cache-control": "no-store",
  "x-content-type-options": "nosniff",
  "content-security-policy": "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
};

function error(status, message) {
  return Response.json({ error: message }, { status, headers: securityHeaders });
}

async function route(request, { params }) {
  const { path = [] } = await params;
  const port = process.env.PORT || "3000";
  const hosts = new Set([`127.0.0.1:${port}`, `localhost:${port}`]);
  const host = request.headers.get("host");
  const publicOrigin = process.env.ANALYZER_PUBLIC_ORIGIN ?? "";
  const publicRequest = publicOrigin !== "" && publicOrigin === `https://${host}`;
  if (!hosts.has(host) && !publicRequest) return error(403, "Open the app on localhost.");

  const name = path.join("/");
  const tourImage = /^tour\/[0-9]{2}\.jpg$/.test(name);
  const emailAuthRoute = ["auth/register", "auth/email", "auth/verify"].includes(name);
  const loginPage = name === "login";
  const entryPage = request.method === "GET" && name === "";
  const authRoute = emailAuthRoute || ["auth/login", "auth/callback", "auth/token", "auth/logout"].includes(name);
  const post = request.method === "POST";
  const hostedPage = publicOrigin && (name === "app" || name === "shared");
  if (!post && staticFiles.has(name) && !hostedPage) {
    const file = staticFiles.get(name);
    const type = file.endsWith(".webmanifest") ? "application/manifest+json"
      : file.endsWith(".html") ? "text/html" : file.endsWith(".js") ? "text/javascript"
      : file.endsWith(".css") ? "text/css" : file.endsWith(".json") ? "application/json" : "text/plain";
    const imageType = { webp: "image/webp", png: "image/png", gif: "image/gif", ico: "image/x-icon", svg: "image/svg+xml" }[file.split(".").pop()];
    const contentType = imageType ?? `${type}; charset=utf-8`;
    return new Response(Readable.toWeb(createReadStream(join(process.cwd(), "web", file))), {
      headers: { ...securityHeaders, "content-type": contentType },
    });
  }
  const contentType = request.headers.get("content-type") ?? "";
  const multipartPDF = name === "document-upload" && contentType.startsWith("multipart/form-data;");
  if (post && (request.headers.get("origin") !== (publicRequest ? publicOrigin : `http://${host}`)
      || (contentType !== "application/json" && !multipartPDF && name !== "auth/logout"
        && !((emailAuthRoute || loginPage) && contentType === "application/x-www-form-urlencoded")))) {
    return error(403, "Request must come from the local app.");
  }

  const allowed = post ? postRoutes.has(name)
    : hostedPage || getRoutes.has(name) || /^(?:catalogs\/[a-f0-9]+|jobs\/[a-f0-9]+(?:\/download)?)$/.test(name);
  if (!allowed && !(publicRequest && authRoute) && !entryPage && !loginPage && !(!post && (name === "login.css" || tourImage))) {
    return error(404, "Page not found.");
  }
  const backendPort = process.env.ANALYZER_BACKEND_PORT || "8766";
  if (!/^\d{1,5}$/.test(backendPort) || Number(backendPort) < 1 || Number(backendPort) > 65535 || backendPort === port) {
    return error(503, "Configure a separate local analyzer service port.");
  }
  const upstream = `http://127.0.0.1:${backendPort}`;
  try {
    const response = await fetch(`${upstream}/${name}${new URL(request.url).search}`, {
      method: request.method,
      ...(post && (!authRoute || emailAuthRoute) ? { body: request.body, duplex: "half" } : {}),
      headers: {
        ...(post ? { origin: upstream, "content-type": contentType } : {}),
        ...(publicOrigin ? { "x-analyzer-hosted": "1" } : {}),
        ...(publicRequest && request.headers.has("cookie") ? { cookie: request.headers.get("cookie") } : {}),
        ...(request.headers.has("authorization") ? { authorization: request.headers.get("authorization") } : {}),
        "x-analyzer-workspace": request.headers.get("x-analyzer-workspace") ?? "",
      },
      signal: request.signal,
      cache: "no-store",
      redirect: authRoute || entryPage || hostedPage ? "manual" : "error",
    });
    if (publicOrigin && response.headers.get("x-analyzer-hosted") !== "1") {
      return error(503, "The analyzer backend is not configured for hosted authentication.");
    }
    const headers = new Headers(securityHeaders);
    for (const name of ["content-type", "content-disposition", "www-authenticate", "referrer-policy",
      ...(authRoute || entryPage || hostedPage ? ["location"] : [])]) {
      const value = response.headers.get(name);
      if (value) headers.set(name, value);
    }
    if (authRoute) {
      for (const cookie of response.headers.getSetCookie()) headers.append("set-cookie", cookie);
    }
    return new Response(response.body, { status: response.status, headers });
  } catch {
    return error(503, "The local analyzer service is unavailable.");
  }
}

export const GET = route;
export const POST = route;
