# Atlas — Engineering Instructions

## Project
Atlas is a self-hosted Platform-as-a-Service (PaaS)
written in Go, Docker Engine, and Nginx.

Repository:
github.com/rizkyagungnurbaskoro/atlas

## Architecture
Atlas CLI
  -> Go REST Controller
  -> Docker Manager
  -> Docker Engine
  -> Nginx Reverse Proxy

## Existing capabilities
- Deploy, list, inspect, start, stop, restart, delete
- Container logs and image pulling
- NDJSON deployment progress streaming
- Docker bridge networking
- Nginx hostname routing
- Nginx configuration validation and synchronization
- Infrastructure initialization

Verify implementations against actual source code.

## Engineering Standards
- Prefer idiomatic, maintainable Go.
- Favor a modular monolith.
- Preserve existing API and CLI contracts.
- Apply SOLID principles pragmatically.
- Avoid unnecessary abstractions and dependencies.
- Propagate context and handle errors correctly.
- Consider security, reliability, and failure recovery.
- Optimize performance using benchmarks and profiling.
- Never modify unrelated modules.

## Agent Responsibilities
The main Claude session is the Lead Engineer.

- architect: Architecture and system design
- go-engineer: Go implementation and optimization
- platform-engineer: Docker and Nginx infrastructure
- reviewer: Independent security and quality review

Delegate only when relevant.

## Development Workflow
1. Inspect existing code and tests.
2. Identify requirements and acceptance criteria.
3. Consult architect for significant design decisions.
4. Propose an implementation plan.
5. Implement the smallest appropriate change.
6. Add or update tests.
7. Run formatting, vet, tests, and build.
8. Request independent review for significant changes.
9. Document architectural or behavioral changes.
10. Present evidence and request approval before Git push.

## Verification
Use applicable commands:

- gofmt -l ./cmd ./internal
- go vet ./...
- go test ./...
- go test -race ./...
- go build ./...

Never claim a check passed unless executed successfully.

## Security
- Never commit secrets or credentials.
- Do not expose the Docker socket publicly.
- Do not delete unrelated Docker resources.
- Require approval for destructive operations.
- Preserve secure defaults and input validation.

## Git Policy
- Use the repository owner's configured Git identity.
- Do not include AI co-author trailers.
- Do not add AI-generated attribution footers.
- Request approval before committing or pushing.
- Never force-push without explicit permission.
- Prefer feature branches and pull requests.

## Project Goal
Deliver a reliable, secure, maintainable PaaS suitable
for portfolio demonstration and commercialization.
