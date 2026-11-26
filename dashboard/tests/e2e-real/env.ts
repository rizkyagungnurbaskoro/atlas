// Settings for the real-controller E2E, all from the environment that
// scripts/dashboard-e2e-test.sh sets. Nothing secret is hard-coded: the
// password is generated per run, and the API token never reaches the
// test process (only the controller and the dashboard get it).

function required(name: string): string {
  const v = process.env[name];
  if (!v) throw new Error(`${name} is not set; run this suite only through scripts/dashboard-e2e-test.sh`);
  return v;
}

export const REAL = {
  baseURL: process.env.ATLAS_E2E_DASHBOARD_URL ?? "http://[::1]:3000",
  /** Proxy published by atlas init (appaddr.DefaultProxyAddr). */
  proxyURL: "http://127.0.0.1:8080/",
  get password() {
    return required("ATLAS_E2E_PASSWORD");
  },
  /** Random app name owned by this run (atlas-e2e-<hex>). */
  get app() {
    const v = required("ATLAS_E2E_APP");
    if (!/^atlas-e2e-[0-9a-f]{8}$/.test(v)) throw new Error("ATLAS_E2E_APP must look like atlas-e2e-<8 hex>");
    return v;
  },
  get hostPort() {
    return required("ATLAS_E2E_APP_PORT");
  },
  /** The pinned image of scripts/e2e-test.sh. */
  get image() {
    return required("ATLAS_E2E_IMAGE");
  },
};
