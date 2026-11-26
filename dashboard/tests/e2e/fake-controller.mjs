// Deterministic stand-in for atlas-controller used by the browser E2E
// tests. It enforces the controller's own rules that matter to the BFF:
// bearer token, loopback Host, and no Origin / Sec-Fetch-Site headers.
// GET /__mode?down=1 makes it answer 500 for /apps (error-state tests);
// delay=<ms> delays the /apps answer (loading-state tests).
import http from "node:http";

const token = process.env.ATLAS_API_TOKEN;
const port = Number(process.env.FAKE_CONTROLLER_PORT ?? 19100);
let failApps = false;
let appsDelayMs = 0;
// The last deploy stream: whether the client closed it before the end.
let lastStream = { name: null, completed: false, closedEarly: false };
const initialApps = () => [
  { id: "a1b2c3d4e5f6a1b2c3d4e5f6", name: "/hello", image: "nginx:1.30-alpine", state: "running", status: "Up 5 minutes" },
  { id: "b1b2c3d4e5f6a1b2c3d4e5f6", name: "/worker", image: "busybox:1.37", state: "exited", status: "Exited (0) 1 hour ago" },
  { id: "c1b2c3d4e5f6a1b2c3d4e5f6", name: "/hello_previous", image: "nginx:1.29-alpine", state: "exited", status: "Exited (0) 2 minutes ago" },
];
let apps = initialApps();

function send(res, status, body) {
  res.writeHead(status, { "Content-Type": "application/json" });
  res.end(JSON.stringify(body));
}

const find = (name) => apps.find((x) => x.name === `/${name}`);

function lifecycle(res, name, action) {
  const a = find(name);
  if (!a) return send(res, 404, { error: "Not Found" });
  if (action === "logs") {
    return send(res, 200, { app: name, logs: "2026-11-26T10:00:01.000000000Z \u001b[32mlistening\u001b[0m on :80\n<script>alert(1)</script>\n" });
  }
  if (action === "stop") {
    a.state = "exited";
    a.status = "Exited (0) just now";
    return send(res, 200, { status: "stopped", container_id: name, proxy_sync: "synced" });
  }
  a.state = "running";
  a.status = "Up 1 second";
  return send(res, 200, {
    status: action === "start" ? "running" : "restarted",
    container_id: name,
    proxy_sync: "synced",
    readiness: "not_ready",
    readiness_reason: "http_status",
  });
}

function deployStream(req, res) {
  let body = "";
  req.on("data", (c) => (body += c));
  req.on("end", () => {
    if (req.headers["content-type"] !== "application/json") return send(res, 415, { error: "content type must be application/json" });
    const spec = JSON.parse(body);
    if (find(spec.name)) return send(res, 409, { error: "Application operation in progress" });
    res.writeHead(200, { "Content-Type": "application/x-ndjson", "Cache-Control": "no-cache" });
    const events = [
      { type: "progress", stage: "deployment", message: "Deployment accepted" },
      { type: "progress", stage: "image", message: `Checking image: ${spec.image}` },
      { type: "progress", stage: "container", message: `Container started: ${spec.name}` },
      { type: "progress", stage: "readiness", message: "Application is ready" },
      { type: "progress", stage: "proxy", message: "Proxy routes synchronized" },
    ];
    if (spec.image === "missing:latest") {
      events.splice(2);
      events.push({ type: "error", stage: "deployment", message: "Docker image not found in registry" });
    } else if (spec.image === "dropped:latest") {
      events.splice(2);
    } else if (spec.image === "slow:latest") {
      // Long enough to observe incremental delivery and navigation.
    } else {
      apps.push({ id: "d".repeat(24), name: `/${spec.name}`, image: spec.image, state: "running", status: "Up 1 second" });
      events.push({ type: "success", stage: "deployment", message: "Application deployed successfully", container_id: "d".repeat(64), readiness: "ready" });
    }
    const slow = spec.image === "slow:latest";
    const stream = { name: spec.name, completed: false, closedEarly: false };
    lastStream = stream;
    res.on("close", () => {
      if (!stream.completed) stream.closedEarly = true;
    });
    let i = 0;
    const tick = () => {
      if (res.destroyed) return;
      if (i >= events.length) {
        if (slow) {
          apps.push({ id: "e".repeat(24), name: `/${spec.name}`, image: spec.image, state: "running", status: "Up 1 second" });
          res.write(JSON.stringify({ type: "success", stage: "deployment", message: "Application deployed successfully", container_id: "e".repeat(64), readiness: "ready" }) + "\n");
        }
        stream.completed = true;
        return res.end();
      }
      res.write(JSON.stringify(events[i++]) + "\n");
      setTimeout(tick, slow ? 700 : 50);
    };
    tick();
  });
}

http
  .createServer((req, res) => {
    if (req.url === "/__last-stream") return send(res, 200, lastStream);
    // Simulates an app on another loopback port: reports any cookie the
    // browser sent to it.
    if (req.url === "/__echo-cookie") return send(res, 200, { cookie: req.headers.cookie ?? null });
    if (req.url?.startsWith("/__attacker")) {
      res.writeHead(200, { "Content-Type": "text/html" });
      // Navigates to the dashboard host on this app's own port, then the
      // page there (if it loads) fetches same-site: the second hop.
      return res.end(`<a id="go" href="http://[::1]:${port}/__hop">go</a>`);
    }
    if (req.url === "/__hop") {
      res.writeHead(200, { "Content-Type": "text/html" });
      return res.end(`<pre id="r"></pre><script>fetch("/__echo-cookie").then((r) => r.text()).then((t) => (document.getElementById("r").textContent = t));</script>`);
    }
    if (req.url?.startsWith("/__mode")) {
      const q = new URL(req.url, "http://x").searchParams;
      failApps = q.get("down") === "1";
      appsDelayMs = Math.min(Number(q.get("delay") ?? 0) || 0, 10_000);
      if (q.get("reset") === "1") apps = initialApps();
      return send(res, 200, { failApps });
    }
    if (req.headers.origin !== undefined || (req.headers["sec-fetch-site"] ?? "none") !== "none") {
      return send(res, 403, { error: "forbidden" });
    }
    if (req.headers.authorization !== `Bearer ${token}`) return send(res, 401, { error: "unauthorized" });
    const url = req.url ?? "/";
    if (url === "/health") return send(res, 200, { service: "atlas-controller", status: "ok" });
    if (url === "/proxy/status") {
      return send(res, 200, {
        syncing: false,
        last_trigger: "periodic",
        last_attempt: "2026-11-26T10:00:05Z",
        last_success: "2026-11-26T10:00:05Z",
        consecutive_failures: 0,
        last_error_class: "",
        routes: 1,
        skipped: 0,
        skipped_routes: [],
      });
    }
    if (url === "/deploy/stream" && req.method === "POST") return deployStream(req, res);
    const action = /^\/apps\/([a-z][a-z0-9_-]*)\/(stop|start|restart|logs)$/.exec(url);
    if (action) return lifecycle(res, action[1], action[2]);
    const del = /^\/apps\/([a-z][a-z0-9_-]*)$/.exec(url);
    if (del && req.method === "DELETE") {
      const a = find(del[1]);
      if (!a) return send(res, 404, { error: "Not Found" });
      if (a.state === "running") return send(res, 409, { error: "Conflict" });
      apps = apps.filter((x) => x !== a);
      return send(res, 200, { status: "deleted", container_id: del[1], proxy_sync: "synced" });
    }
    if (url === "/apps") {
      const answer = () => (failApps ? send(res, 500, { error: "failed to list applications" }) : send(res, 200, apps));
      return appsDelayMs > 0 ? void setTimeout(answer, appsDelayMs) : answer();
    }
    const m = /^\/apps\/([^/]+)$/.exec(url);
    if (m && req.method === "GET") {
      const a = apps.find((x) => x.name === `/${m[1]}`);
      if (!a) return send(res, 404, { error: "Not Found" });
      return send(res, 200, { id: a.id, name: a.name, image: a.image, state: a.state, running: a.state === "running", restart_count: 0, exit_code: 0 });
    }
    res.writeHead(404, { "Content-Type": "text/plain; charset=utf-8" });
    res.end("404 page not found\n");
  })
  .listen(port, "127.0.0.1", () => console.log(`fake controller on 127.0.0.1:${port}`));
