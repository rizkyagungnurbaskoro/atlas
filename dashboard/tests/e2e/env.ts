// Test-only credentials. The hash is of E2E.password with N=16384.
export const E2E = {
  dashboardPort: 13100,
  /** A second dashboard with a custom base domain and proxy address. */
  customPort: 13101,
  customBaseURL: "http://[::1]:13101",
  controllerPort: 19100,
  // The dashboard serves on [::1] only (ADR-0012 section 4).
  host: "[::1]:13100",
  baseURL: "http://[::1]:13100",
  loopbackURL: "http://[::1]:13100",
  token: "e2e-test-token-0123456789abcdef0123456789abcdef",
  password: "e2e-operator-password",
  passwordHash: "scrypt$N=16384,r=8,p=1$VK5Mvf9CwCYYsKu8u+EQHw==$RY0INkoI8S9Uk6taUgxBn9PxP8rSvAUs0kWda11tKqA=",
};
