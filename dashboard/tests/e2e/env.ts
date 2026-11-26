// Test-only credentials. The hash is of E2E.password with N=16384.
export const E2E = {
  dashboardPort: 13100,
  controllerPort: 19100,
  // Browsers resolve *.localhost to loopback; Node on macOS does not, so
  // API-level checks use loopbackURL with an explicit Host header.
  host: "atlas_dashboard.localhost:13100",
  baseURL: "http://atlas_dashboard.localhost:13100",
  loopbackURL: "http://127.0.0.1:13100",
  token: "e2e-test-token-0123456789abcdef0123456789abcdef",
  password: "e2e-operator-password",
  passwordHash: "scrypt$N=16384,r=8,p=1$VK5Mvf9CwCYYsKu8u+EQHw==$RY0INkoI8S9Uk6taUgxBn9PxP8rSvAUs0kWda11tKqA=",
};
