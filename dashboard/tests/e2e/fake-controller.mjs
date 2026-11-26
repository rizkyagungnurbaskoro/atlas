// Deterministic stand-in for atlas-controller used by the browser E2E
// tests. It enforces the controller's own rules that matter to the BFF:
// bearer token, loopback Host, and no Origin / Sec-Fetch-Site headers.
// GET /__mode?down=1 makes it answer 500 for /apps (error-state tests).
import http from "node:http";

const token = process.env.ATLAS_API_TOKEN;
const port = Number(process.env.FAKE_CONTROLLER_PORT ?? 19100);
let failApps = false;

const apps = [
  { id: "a1b2c3d4e5f6a1b2c3d4e5f6", name: "/hello", image: "nginx:1.30-alpine", state: "running", status: "Up 5 minutes" },
  { id: "b1b2c3d4e5f6a1b2c3d4e5f6", name: "/worker", image: "busybox:1.37", state: "exited", status: "Exited (0) 1 hour ago" },
  { id: "c1b2c3d4e5f6a1b2c3d4e5f6", name: "/hello_previous", image: "nginx:1.29-alpine", state: "exited", status: "Exited (0) 2 minutes ago" },
];

function send(res, status, body) {
  res.writeHead(status, { "Content-Type": "application/json" });
  res.end(JSON.stringify(body));
}

http
  .createServer((req, res) => {
    if (req.url?.startsWith("/__mode")) {
      failApps = new URL(req.url, "http://x").searchParams.get("down") === "1";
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
    if (url === "/apps") return failApps ? send(res, 500, { error: "failed to list applications" }) : send(res, 200, apps);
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
