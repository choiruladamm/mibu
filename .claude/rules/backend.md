---
paths:
  - "apps/backend/**"
  - "contracts/**"
---

# Go backend

Spec: `docs/backend.md`. Work tracked under #48; each child issue lists the skills it needs on its **Skills** line. Load them with the Skill tool before writing code, and pass the same names to any subagent you delegate to.

| Task | Skills |
| --- | --- |
| Any Go code | `golang-code-style`, `golang-naming`, `golang-error-handling`, `golang-context` |
| Layout, modules, wiring `cmd/` → `internal/` | `golang-project-layout`, `golang-dependency-injection` |
| pgx, sqlc queries, transactions | `golang-database` |
| Auth, sessions, passwords, input validation | `golang-security` |
| Goroutines, WebSocket hubs, shared state | `golang-safety`, `golang-context` |
| Types for entities and handlers | `golang-structs-interfaces` |
| Tests (integration against real PostgreSQL) | `golang-testing` |
| Lint and CI | `golang-lint` |
| Load or latency work | `golang-performance` |

- No skill covers GoFiber v3, pgx v5, sqlc, goose, or go-oidc: fetch their docs with ctx7 before using an API.
- Skip `golang-swagger`: the contract lives in `contracts/sync/` fixtures, not OpenAPI.
- Database: local Homebrew `postgresql@17` (`brew services run postgresql@17`), databases `mibu_dev` and `mibu_test` from `make db-create`. No Docker locally.
- Layout per feature, not per layer (no `delivery/`, `usecase/`, `repository/`): `internal/<feature>/handler.go` parses the request, calls the service, writes JSON, and never runs SQL; `service.go` holds the rules, never touches `fiber.Ctx`, takes `db.DBTX` (pool or tx), and opens transactions; sqlc in `internal/db` is the repository layer. Pure logic (e.g. sync field merge) stays in plain functions tested without a database. Add an interface only when a second implementation exists.
- Keep it boring: no ORM, no DI framework, no interface with one implementation. Handlers call `internal/*` functions that take a `pgx` pool or transaction.
