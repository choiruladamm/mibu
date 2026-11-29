# Backend release specification

This specification covers the first backend release of Mibu: accounts and real-time offline-first sync for core finance data. Snapshots and in-app restore are deferred to a later release (see [Deferred](#deferred)). Development happens on feature branches from `main` and builds only the dev app; validate the full scope against the dev API before releasing to production.

## Repository layout

The repository is a monorepo. Each app owns its toolchain; the root `Makefile` is the single entry point, and no workspace tool (Melos, Turborepo) is added until a shared package exists.

```
mibu/
├── apps/
│   ├── mobile/                 Flutter app (Drift, Riverpod)
│   └── backend/                Go module
│       ├── cmd/api/            HTTP + WebSocket server
│       ├── cmd/admin/          CLI: provision QA accounts, revoke sessions
│       ├── internal/auth/      Google ID tokens, QA passwords, sessions
│       ├── internal/sync/      push, pull, merge, entity validation, realtime
│       ├── internal/db/        goose migrations, sqlc queries and generated code
│       ├── internal/server/    Fiber app, middleware, config
│       ├── sqlc.yaml
│       └── Dockerfile
├── contracts/sync/             JSON fixtures of the sync protocol, read by Go and Dart tests
├── docs/
└── Makefile                    mobile targets plus backend-* targets
```

- **Contract.** The sync protocol is shared through fixture files in `contracts/sync/`: one file per entity listing its fields and types, plus request and response examples for push and pull. Go tests decode them into the server types and Dart tests into the client types, so a field change that is missing on either side fails CI. No code generation crosses the language boundary.
- **Make targets.** `make backend-run`, `backend-test`, `backend-gen` (sqlc), `backend-migrate`, and `db-create`, which creates the `mibu_dev` and `mibu_test` databases on the local PostgreSQL 17 (Homebrew `postgresql@17`, started with `brew services`). Local development needs no Docker. `make check` runs the mobile and backend checks.
- **CI.** One GitHub Actions workflow per app with path filters (`apps/mobile/**`, `apps/backend/**`, `contracts/**`). A contract change runs both. Backend CI runs PostgreSQL 17 as a GitHub Actions service.

## Stack and deployment

- `apps/backend` is a Go module using GoFiber v3 for HTTP and WebSocket, PostgreSQL with `pgx` v5, `sqlc` for queries, and `goose` for migrations. No ORM and no hosted auth service.
- Deploy the API and database on the project's VPS through Coolify, from the backend Dockerfile.
- Flutter keeps Drift as its local database. Keep existing UUIDs, integer rupiah amounts, and the rules in the [MVP data model](mvp.md#data-model). Derived values stay calculated from the underlying records, on device.
- Dev and production have separate databases, Google OAuth clients, and sessions. A dev session or dev Google token cannot authenticate to the production API.

## Accounts and sign-in

- **Public accounts.** Google Sign-In is the only public sign-in method. The app sends Google's ID token; the API verifies its signature against Google's JWKS and checks `iss`, `aud`, `exp`, and `email_verified` with `go-oidc`. The verified issuer and subject map through an `identities` table to a stable Mibu user ID, which owns all account data. Sign in with Apple and identity linking are deferred.
- **Internal QA.** Password sign-in exists only for QA accounts provisioned with `cmd/admin`. There is no public signup, reset, or verification flow for passwords. The server rejects password sign-in for any account without the QA flag, on dev and production. Store QA passwords with Argon2id, throttle attempts per IP and per email, and allow credentials and sessions to be revoked individually. The internal build shows the password form; the public build shows only Google. [OWASP authentication](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html) · [OWASP password storage](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html)
- **Sign-in is required.** All users sign in online before using the first backend-enabled version, including existing users who upgrade while offline. Keep the on-device data untouched while sign-in is pending, and tell existing users on the sign-in screen that their local data will upload to the signed-in account.
- **Sessions.** Each device gets an opaque random session token. The server stores only its SHA-256 hash, with `last_seen_at` and `revoked_at`. The app keeps the token in platform-secure storage. Signed-in users can read and edit offline indefinitely. When the API rejects a session, sync pauses, local work stays available, and the app asks the same account to sign in again.
- **Logout and switching accounts.** Each account has its own Drift database file. Logout closes and locks that file with its queued changes, to resume when the same account signs in again. A different account opens its own file and cannot read or upload the original account's records.
- **Account deletion.** Settings offers in-app account deletion, which deletes the account's server data and sessions.

## Offline-first sync

The design follows Linear's sync model: the server assigns one global, increasing sync ID to every accepted change; clients keep the last sync ID they applied, push local changes from a persistent queue, and pull everything after their sync ID. Realtime notifications only tell clients to pull, so a dropped connection never loses data.

### Scope

Sync transactions, categories and pockets, budgets, limits, period rules, and the profile fields those features need. Synced profile fields are `payday`, `onboarded_at`, and `pockets_intro_seen`. Device-local settings stay on the device: the app lock, `hide_amounts`, and `recent_searches`. The profile row uses the user ID as its ID, so an account has one profile across devices.

### Server storage

- `records(user_id, entity, id, data jsonb, field_sync jsonb, sync_id)`, primary key `(user_id, entity, id)`. `data` holds the merged row; `field_sync` holds the sync ID of each field's last change.
- `mutations(user_id, mutation_id, sync_id, result)` records every applied mutation for idempotency.
- Deletes are soft: `deletedAt` is an ordinary field. Records are never removed while the account exists, so tombstones double as the change log.

### Push

- A local edit and its outbox entry commit in the same Drift transaction. SQLite triggers on each synced table write the outbox entry with the names of the changed fields, so repository code does not enqueue by hand. At push time the client builds each patch from the row's current values for those fields, and coalesces entries for the same record.
- `POST /sync/push` sends a batch of `{mutation_id, group_id, entity, id, patch}`. The server applies a batch in one PostgreSQL transaction and assigns each accepted mutation the next sync ID.
- Operations that change related records together, such as moving a category's transactions and deleting the category, share a `group_id`. The client never splits a group across batches.
- A mutation ID the server has already applied returns its original result and does not become a newer change.
- The server validates each patch against its entity: known fields, integer amounts, valid enums, and references to records owned by the same account. A rejected mutation returns a per-mutation error and does not block the rest of the batch; the client keeps it for review.
- The client removes an outbox entry only after the server acknowledges it. Local purging of soft-deleted rows waits until their delete is acknowledged.

### Pull and realtime

- `GET /sync/pull?after=<sync_id>` returns the account's records changed after that sync ID, in pages. A new device or account pulls from zero.
- Pulled records are written with an applying flag that the outbox triggers skip, so they are not re-enqueued. A pulled change never overwrites a field that still has a pending local change; that local value is pushed later and wins by server order.
- The server serializes pushes per account (row lock on the user), so sync IDs become visible to that account's pulls in increasing order and a cursor never skips a late commit.
- Clients keep a WebSocket open at `/sync/ws` while the app is in the foreground. After a commit the server runs `NOTIFY` for the account; every API instance holding that account's sockets sends `poke {sync_id}`, and clients pull.
- The socket uses the same `Authorization: Bearer` session as other requests. The server only sends `{"type":"poke","sync_id":N}`: one on connect with the account's latest sync ID (0 if none), then one per committed push (pokes for a slow socket coalesce to the latest), and one to every socket after the server's listener reconnects. It pings every 30 seconds and drops a socket that answers no ping for 60 seconds. Clients never send messages.
- Clients also sync on app start, resume, reconnect, and one second after a local write.

### Conflicts

- **Field-level last writer wins, by server order.** For each field, the change with the higher sync ID wins. Concurrent edits to different fields of the same record both survive.
- **Delete beats a concurrent edit.** An edit that does not touch `deletedAt` leaves a deleted record deleted. Undo is an explicit change of `deletedAt` back to null.
- **Same-period rows.** If two devices create budget or limit rows for the same period, every device picks the same row: the latest `created_at`, then the greater ID.
- **Older app versions.** Patches carry only changed fields, so an older app never overwrites fields it does not know. Clients send their app version; the API answers `426` below the minimum supported version and the app asks the user to update.
- Client clocks (`createdAt`, `updatedAt`) are kept for display and never decide ordering.

### First sign-in import

- After the first successful sign-in, the existing device ledger uploads through the normal push path. Row IDs and relationships are preserved, and the import is safe to retry or resume because every mutation is idempotent.
- The legacy database file is bound to that account and renamed to the account's file, so a later account switch cannot import it into another account.
- When a second device that already has local data signs in to the same account, both ledgers merge. Before its first push, the device pulls the account and merges its local categories into server categories with the same name and kind: local transactions and limits are repointed and the duplicate local category is deleted locally without ever being pushed. The server never rewrites IDs.

## Release checks

- Upgrade a released Drift database with existing finance records. Keep it intact while sign-in is pending and verify that repeated or interrupted uploads produce one complete ledger in the correct account.
- Verify Google sign-in on iOS and Android, and QA password sign-in on the internal build. Check that ordinary accounts cannot sign in with a password and that revoked sessions cannot sync.
- Test editing offline across an app restart, retrying a push after a lost response, concurrent field edits and edit-versus-delete from two devices, realtime delivery to a second device, and switching accounts with pending changes.
- Run the contract fixtures in both test suites and verify an older app version cannot overwrite newer fields.
- Validate sync under staging load on the VPS before deploying to production.

## Deferred

- **Snapshots and restore.** Daily snapshots kept for 30 days, with an in-app restore that saves a safety snapshot first and keeps unsent changes for review. Planned for the release after this one (#13).
- **Sign in with Apple.** App Store Guideline 4.8 generally requires an equivalent privacy-preserving option when a third-party login authenticates the primary account. Google-only iOS development and testing can proceed; resolve this before App Store submission (#58). Apps that support account creation must also offer in-app account deletion, which this release includes. [App Review Guidelines](https://developer.apple.com/app-store/review/guidelines/#login-services) · [Apple account deletion guidance](https://developer.apple.com/help/app-review/guideline-reference/5-1-1-account-deletion)
