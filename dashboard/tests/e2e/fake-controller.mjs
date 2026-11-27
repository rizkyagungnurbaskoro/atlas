// Deterministic stand-in for atlas-controller used by the browser E2E
// tests. It enforces the controller's own rules that matter to the BFF:
// bearer token, loopback Host, and no Origin / Sec-Fetch-Site headers.
// GET /__mode?down=1 makes it answer 500 for /apps (error-state tests);
// delay=<ms> delays the /apps answer (loading-state tests).
// Overview switches (docs/design/polish-v0.2.1.md, acceptance fixture;
// test harness only, the API is unchanged): health=down drops every
// controller connection; proxy=<error class> with failures=N,
// success=null, attempt=null, trigger=<t>, syncing=1 and
// skipped=<reason> (for hello's container) shape /proxy/status, and
// proxy=down makes it answer 500; state=<name>:<state> (repeatable) sets
// an app's state; previous=0 removes the _previous apps. Every /__mode
// call resets the switches it does not name, except app changes, which
// last until reset=1.
import http from "node:http";

const token = process.env.ATLAS_API_TOKEN;
const port = Number(process.env.FAKE_CONTROLLER_PORT ?? 19100);
let failApps = false;
let appsDelayMs = 0;
// "", "conflict" or "missing": the answer of the next rollbacks.
let rollbackMode = "";
// The last deploy stream: whether the client closed it before the end.
let lastStream = { name: null, completed: false, closedEarly: false };
const initialApps = () => [
  { id: "a1b2c3d4e5f6a1b2c3d4e5f6", name: "/hello", image: "nginx:1.30-alpine", state: "running", status: "Up 5 minutes" },
  { id: "b1b2c3d4e5f6a1b2c3d4e5f6", name: "/worker", image: "busybox:1.37", state: "exited", status: "Exited (0) 1 hour ago" },
  { id: "c1b2c3d4e5f6a1b2c3d4e5f6", name: "/hello_previous", image: "nginx:1.29-alpine", state: "exited", status: "Exited (0) 2 minutes ago" },
];
let apps = initialApps();
const defaultProxyMode = () => ({ healthDown: false, cls: "", failures: 0, success: true, attempt: true, trigger: "periodic", syncing: false, skipped: "", down: false });
let proxyMode = defaultProxyMode();

const STATUS_FOR = { running: "Up 5 minutes", exited: "Exited (0) 1 hour ago", created: "Created", dead: "Dead", restarting: "Restarting (1) 4 seconds ago", paused: "Up 5 minutes (Paused)" };

function proxyStatus() {
  const now = Date.now();
  const iso = (ms) => new Date(Math.floor(ms / 1000) * 1000).toISOString().replace(".000Z", "Z");
  const m = proxyMode;
  const failing = m.cls !== "" || m.failures > 0;
  const failures = failing ? Math.max(1, m.failures) : 0;
  const lastAttempt = m.attempt ? now - 25_000 : null;
  const lastSuccess = !m.success || lastAttempt === null ? null : lastAttempt - failures * 30_000;
  const hello = apps.find((a) => a.name === "/hello");
  const skippedRoutes = m.skipped ? [{ container: (hello?.id ?? "0123456789ab").slice(0, 12), reason: m.skipped }] : [];
  return {
    syncing: m.syncing,
    last_trigger: lastAttempt === null ? "" : m.trigger,
    last_attempt: lastAttempt === null ? null : iso(lastAttempt),
    last_success: lastSuccess === null ? null : iso(lastSuccess),
    consecutive_failures: lastAttempt === null ? 0 : failures,
    last_error_class: lastAttempt === null || !failing ? "" : m.cls || "sync_failed",
    routes: apps.filter((a) => a.state === "running" && !a.name.endsWith("_previous")).length,
    skipped: skippedRoutes.length,
    skipped_routes: skippedRoutes,
  };
}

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

// POST /redeploy/stream (docs/api.md, "Redeploy stream"). The scenario
// is selected by the image: kept:* (success, previous version kept),
// missing:* (error before the current version was touched: nothing
// changed), unready:* (rollback restored), broken:* (rollback failed:
// leaves <name>_previous), slow:* (slow success; closing the stream early
// cancels it and the app is unchanged), shutdown:* (503 before the
// stream); any other image succeeds.
function redeployStream(req, res) {
  let body = "";
  req.on("data", (c) => (body += c));
  req.on("end", () => {
    if (req.headers["content-type"] !== "application/json") return send(res, 415, { error: "content type must be application/json" });
    const spec = JSON.parse(body);
    const scenario = String(spec.image ?? "").split(":")[0];
    if (scenario === "shutdown") return send(res, 503, { error: "Controller is shutting down; retry after it restarts" });
    const current = find(spec.name);
    if (!current) return send(res, 404, { error: "Not Found" });
    if (find(`${spec.name}_previous`)) {
      return send(res, 409, { error: "Application has a previous version from an incomplete redeploy; roll it back or delete it first" });
    }
    res.writeHead(200, { "Content-Type": "application/x-ndjson", "Cache-Control": "no-cache" });
    const n = spec.name;
    const p = (stage, message) => ({ type: "progress", stage, message });
    const head = [p("redeploy", `Redeploying application: ${n}`), p("image", `Checking image: ${spec.image}`), p("image", `Using cached image: ${spec.image}`)];
    const swap = [p("redeploy", `Keeping current version as ${n}_previous`), p("redeploy", `Stopping current version: ${n}`), p("container", `Creating container: ${n}`), p("container", `Starting container: ${n}`)];
    const newId = "f".repeat(64);
    let events;
    let apply = () => {};
    if (scenario === "missing") {
      events = [...head.slice(0, 2), { type: "error", stage: "redeploy", message: "Docker image not found in registry" }];
    } else if (scenario === "unready") {
      events = [
        ...head,
        ...swap,
        p("readiness", "Application not ready: HTTP status 503"),
        p("rollback", "New version did not pass the readiness check; rolling back"),
        p("rollback", `Removing new version: ${n}`),
        p("rollback", `Starting previous version: ${n}`),
        p("rollback", `Restoring container name: ${n}`),
        p("rollback", `Previous version restored: ${n}`),
        p("readiness", "Previous version: Application is ready"),
        p("proxy", "Proxy routes already up to date"),
        { type: "error", stage: "rollback", message: "Redeploy failed; the previous version was restored", container_id: current.id.padEnd(64, "0"), readiness: "ready", rollback: "restored" },
      ];
    } else if (scenario === "broken") {
      events = [
        ...head,
        ...swap,
        p("readiness", "Application not ready: HTTP status 503"),
        p("rollback", "New version did not pass the readiness check; rolling back"),
        p("rollback", `Removing new version: ${n}`),
        { type: "error", stage: "rollback", message: `Redeploy failed and the previous version was not restored; run: atlas apps rollback ${n} --yes`, rollback: "failed" },
      ];
      apply = () => {
        current.name = `/${n}_previous`;
        current.state = "exited";
        current.status = "Exited (0) just now";
        apps.push({ id: "9".repeat(24), name: `/${n}`, image: spec.image, state: "exited", status: "Exited (1) just now" });
      };
    } else {
      const kept = scenario === "kept";
      events = [
        ...head,
        ...swap,
        p("readiness", "Application is ready"),
        p("redeploy", kept ? `Warning: previous version kept; remove it with: atlas apps delete ${n}_previous --yes` : "Previous version removed"),
        p("proxy", "Proxy routes synchronized"),
        { type: "success", stage: "redeploy", message: "Application redeployed successfully", container_id: newId, previous_container_id: current.id.padEnd(64, "0"), readiness: "ready" },
      ];
      apply = () => {
        if (kept) apps.push({ ...current, name: `/${n}_previous`, state: "exited", status: "Exited (0) just now" });
        current.id = newId.slice(0, 24);
        current.image = spec.image;
        current.state = "running";
        current.status = "Up 1 second";
      };
    }
    const slow = scenario === "slow";
    const stream = { name: n, completed: false, closedEarly: false };
    lastStream = stream;
    res.on("close", () => {
      // A canceled redeploy rolls back: the app stays as it was.
      if (!stream.completed) stream.closedEarly = true;
    });
    let i = 0;
    const tick = () => {
      if (res.destroyed) return;
      if (i >= events.length) {
        apply();
        stream.completed = true;
        return res.end();
      }
      res.write(JSON.stringify(events[i++]) + "\n");
      setTimeout(tick, slow ? 700 : 40);
    };
    tick();
  });
}

// POST /apps/{name}/rollback (docs/api.md). /__mode?rollback=conflict
// answers the 409 "resolve it manually" case, rollback=missing the 404.
function rollback(res, name) {
  if (rollbackMode === "conflict") return send(res, 409, { error: "Both versions exist and the previous one is running; nothing changed; resolve it manually" });
  const previous = name.endsWith("_previous") ? undefined : find(`${name}_previous`);
  if (rollbackMode === "missing" || !previous) return send(res, 404, { error: "No previous version to roll back to" });
  const current = find(name);
  apps = apps.filter((x) => x !== current);
  previous.name = `/${name}`;
  previous.state = "running";
  previous.status = "Up 1 second";
  return send(res, 200, {
    status: "rolled_back",
    container_id: previous.id.padEnd(64, "0"),
    removed_container_id: current ? current.id.padEnd(64, "0") : "",
    proxy_sync: "synced",
    readiness: "not_ready",
    readiness_reason: "timeout",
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
      rollbackMode = q.get("rollback") ?? "";
      if (q.get("reset") === "1") apps = initialApps();
      proxyMode = {
        healthDown: q.get("health") === "down",
        cls: q.get("proxy") && q.get("proxy") !== "down" ? q.get("proxy") : "",
        failures: Math.max(0, Number(q.get("failures") ?? 0) || 0),
        success: q.get("success") !== "null",
        attempt: q.get("attempt") !== "null",
        trigger: q.get("trigger") ?? "periodic",
        syncing: q.get("syncing") === "1",
        skipped: q.get("skipped") ?? "",
        down: q.get("proxy") === "down",
      };
      if (q.get("previous") === "0") apps = apps.filter((a) => !a.name.endsWith("_previous"));
      for (const spec of q.getAll("state")) {
        const [name, state] = spec.split(":");
        const a = find(name);
        if (a && state) {
          a.state = state;
          a.status = STATUS_FOR[state] ?? state;
        }
      }
      return send(res, 200, { failApps });
    }
    if (req.headers.origin !== undefined || (req.headers["sec-fetch-site"] ?? "none") !== "none") {
      return send(res, 403, { error: "forbidden" });
    }
    if (req.headers.authorization !== `Bearer ${token}`) return send(res, 401, { error: "unauthorized" });
    // An unreachable controller: the connection drops without an answer.
    if (proxyMode.healthDown) return void req.socket.destroy();
    const url = req.url ?? "/";
    if (url === "/health") return send(res, 200, { service: "atlas-controller", status: "ok" });
    if (url === "/proxy/status") {
      if (proxyMode.down) return send(res, 500, { error: "proxy status failed" });
      return send(res, 200, proxyStatus());
    }
    if (url === "/deploy/stream" && req.method === "POST") return deployStream(req, res);
    if (url === "/redeploy/stream" && req.method === "POST") return redeployStream(req, res);
    const rb = /^\/apps\/([a-z][a-z0-9_-]*)\/rollback$/.exec(url);
    if (rb && req.method === "POST") return rollback(res, rb[1]);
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
