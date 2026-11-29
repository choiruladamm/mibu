<h1 align="center">mibu</h1>

<p align="center">A personal finance app for iOS and Android, made for everyday life in Indonesia.</p>

<div align="center">
  <img src="docs/images/showcase-4.png" alt="mibu screens showing the home page, transaction entry, pockets, and statistics" width="100%">
  <details>
    <summary>More screens</summary>
    <img src="docs/images/showcase-1.png" alt="Home, remaining budget, pockets, transaction entry, and statistics" width="100%">
    <img src="docs/images/showcase-2.png" alt="Transaction entry: keypad, category, and receipt" width="100%">
    <img src="docs/images/showcase-3.png" alt="Transactions, settings, and pockets" width="100%">
  </details>
</div>

Track income and expenses, plan spending around payday, and set limits for the things that matter to you. mibu shows how much is left in your budget and what you can safely spend each day.

Your data stays on your device. No account or internet connection required.

## Development

Monorepo layout:

- `apps/mobile` — Flutter app (iOS and Android, Drift, Riverpod)
- `apps/backend` — Go API server (GoFiber v3, PostgreSQL, pgx v5, sqlc, goose)
- `contracts/sync` — Shared sync protocol fixtures

Run `make help` at the repository root to list targets:

```sh
make db-create     # create mibu_dev and mibu_test on local PostgreSQL 17
make backend-run   # start the Go API server on :8080
make backend-test  # run Go backend tests
make check         # run mobile and backend checks
```

`apps/backend` environment variables: `DATABASE_URL` (required), `PORT` (default `8080`), `APP_ENV` (default `development`), `GOOGLE_CLIENT_IDS` (comma-separated Google OAuth client IDs), and `MIN_APP_VERSION` (optional semver minimum for `X-App-Version`).
