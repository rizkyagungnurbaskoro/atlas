# Licence and distribution options (for owner decision)

Status: **proposal, not a decision**. Atlas currently has no licence
(README: "To be determined"), so nobody else may legally use, modify or
redistribute it. This page lays out the options. It is not legal
advice; have a lawyer confirm the choice, especially because the
project goal includes commercialization.

Nothing in the repository changes until the owner picks an option.
After that, add `LICENSE` at the repository root with the licence's
official text, update the README "License" section, and (for a
copyleft or source-available licence) add a header policy.

## What the choice has to serve

- **Portfolio demonstration:** recruiters and reviewers can read and run
  the code.
- **Commercialization later:** the owner may sell hosting, support or a
  commercial edition.
- **Self-hosting users:** they need clear permission to run Atlas on
  their own hosts.
- **Dependencies:** Atlas links the Moby Docker client (Apache-2.0) and
  the Go standard library (BSD-3-Clause). All options below are
  compatible with them. Apache-2.0 requires keeping their NOTICE and
  licence texts with binary distributions.

## Options

| Option | Licence | What others may do | Effect on commercialization | Typical fit |
|---|---|---|---|---|
| A | **Apache-2.0** | Use, modify, redistribute and sell, including as a hosted service, with attribution; explicit patent grant | Anyone, including competitors, can offer Atlas as a paid service. The owner competes on hosting, support and features | Maximum adoption; portfolio; companies are comfortable with it |
| B | **AGPL-3.0** (optionally dual-licensed with a commercial licence) | Use and modify freely, but anyone who offers a modified Atlas over a network must publish their changes under AGPL | Discourages closed SaaS forks. Dual licensing lets the owner sell exceptions. Contributors must sign a CLA for dual licensing to work | Open source with protection against hosted forks; some companies avoid AGPL |
| C | **Functional Source License (FSL-1.1, converting to Apache-2.0 or MIT after 2 years)** or **Business Source License 1.1** | Read, modify and self-host for most purposes; competing commercial hosting is not allowed until the change date | Strongest protection for a commercial hosting business. **Not open source** by the OSI definition | Source-available, commercial-first products |
| D | **No licence (status quo)** | Nothing beyond viewing on GitHub | Keeps every option open, but blocks any public or beta use | Only while the repository stays private |

**For consideration:** if the near-term goal is a portfolio project and
a public self-hosted MVP, **Apache-2.0** (A) is the simplest and most
widely accepted. If protecting a future hosted offering matters more
than adoption, consider **FSL-1.1-Apache-2.0** (C), which becomes
Apache-2.0 automatically after two years. For a private invited beta
before a decision, a short written evaluation agreement (option D plus
usage terms) is enough. Either way, decide before inviting anyone.

## Distribution for v0.1.0 (proposal)

| Item | Proposal | Why |
|---|---|---|
| Channel | GitHub Releases on the (then public) repository, tag `v0.1.0` | Already where the code lives; no extra infrastructure |
| Artifacts | `atlas` and `atlas-controller` for linux/amd64 and linux/arm64 (darwin builds for development only), built by `scripts/build.sh` with the version stamped, plus `SHA256SUMS` | Matches the existing build workflow |
| Integrity and origin | Sign `SHA256SUMS` with **Sigstore cosign keyless signing** from the release workflow (GitHub OIDC; no long-lived key) and publish the bundle; optionally add GitHub artifact attestations (SLSA provenance) | Checksums alone prove integrity, not origin (R-4) |
| SBOM | Generate an SPDX or CycloneDX SBOM from `go version -m` / the module graph and attach it | Lets users run their own vulnerability scans |
| Source build | Keep the documented source build (Go version from `go.mod`) as a first-class install path | Users who do not trust binaries can build |
| Container image of the controller | **Not for v0.1.0** | ADR-0010 left it open; the controller needs the Docker socket, and a container adds a second install model to document and secure |
| Release workflow permissions | A separate `release.yml`, triggered only by a tag, with `contents: write` and `id-token: write` only in that job | Keeps today's read-only workflows unchanged |

Publishing, making the repository public and enabling signing all need
owner approval. None of it has been done.
