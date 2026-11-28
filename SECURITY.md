# Security policy

## Supported versions

| Version | Supported |
|---|---|
| `0.2.x` (latest release) | Yes, security fixes |
| Older releases and unreleased builds | No; upgrade to the latest release |

Atlas is maintained by one person on a best-effort basis.

## Reporting a vulnerability

**Please do not open a public issue, pull request or discussion for a
security problem.**

Report it privately through GitHub: open the repository's **Security**
tab and choose **Report a vulnerability**
([GitHub's guide](https://docs.github.com/en/code-security/security-advisories/guidance-on-reporting-and-writing-information-about-vulnerabilities/privately-reporting-a-security-vulnerability)).
Only the maintainer can see the report.

Please include:

- the Atlas version (`atlas version` and `atlas-controller --version`)
  or the commit;
- the host OS and Docker Engine version;
- the component (CLI, Controller, proxy configuration, dashboard);
- steps to reproduce, and the impact you observed.

Do not include real secrets, tokens or personal data in the report.

## What to expect

- An acknowledgement within 7 days.
- An assessment, and if confirmed, a planned fix, discussed in the
  private advisory.
- A fix released as a patch version, with a GitHub security advisory
  and credit to the reporter unless they prefer to stay anonymous.
- Coordinated disclosure: please keep details private until a fix is
  released, or for 90 days after your report, whichever comes first.

## Scope

In scope: the `atlas` CLI, `atlas-controller`, the generated Nginx
configuration, the web dashboard in `dashboard/`, and the install and
operation guidance in `docs/`.

Out of scope, by design (see [docs/security.md](docs/security.md)):

- A user who already has Docker access on the host (Docker access is
  root-equivalent), or who holds the API token or the dashboard
  password.
- Hosts with more than one operator, or untrusted local users.
- Isolation between apps on the shared bridge network, and missing disk
  quotas (documented residual risks).
- Running with `ATLAS_API_AUTH=disabled`.
- Exposing the Controller, the dashboard or the proxy beyond loopback,
  which Atlas does not support.

## Security model summary

The Controller, the dashboard and the app proxy listen on loopback
only. The Controller requires a bearer token and rejects browser and
foreign-host requests. The dashboard keeps the token on the server,
uses a password login with a host-only session cookie and CSRF
protection. App containers run with dropped capabilities,
`no-new-privileges` and a process limit. Details:
[docs/security.md](docs/security.md) and
[docs/security-audit.md](docs/security-audit.md).
