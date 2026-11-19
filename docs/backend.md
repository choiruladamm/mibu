# Backend release specification

This specification covers the first backend release of Mibu. Development and integration happen on `dev` from `main`. The release includes accounts, offline-first sync for core finance data, and daily snapshots with in-app restore. Validate the full scope on `dev` before releasing to production.

## Stack and deployment

- `apps/backend` is a Go module using GoFiber v3 for the HTTP API and PostgreSQL with `pgx` for persistence. Deploy the API and database on the project's VPS through Coolify.
- GoFiber owns Mibu accounts, sessions, and authorization. Google verifies the user's identity at sign-in. Use maintained Go OAuth/OIDC libraries for code exchange and token verification.
- Flutter keeps Drift as its local database and uses the backend to replicate account data across devices. Keep existing UUIDs, integer rupiah amounts, and the rules in the [MVP data model](mvp.md#data-model). Continue calculating derived values from the underlying records.
- Keep dev and production data, credentials, and sessions separate. A dev session cannot authenticate to the production API.

## Accounts and sign-in

- **Public accounts.** Google Sign-In is the only public sign-in method in the first release. The API maps Google's verified issuer and subject to a stable Mibu user ID. Use that ID for account ownership. Sign in with Apple and linking Apple and Google identities are deferred until the owner requests them. When enabled, linking starts from an authenticated Mibu account and requires proving control of the provider identity being added.
- **Internal QA.** Dev supports email/password for testing. On production, password sign-in is restricted on the server to individually provisioned QA accounts. The internal build exposes the password form and can connect to the production API. QA accounts use test data and have ordinary user permissions. The public app exposes Google Sign-In. Public signup and recovery flows do not issue passwords. Store QA passwords with Argon2id, throttle sign-in attempts, and allow individual credentials and sessions to be revoked. [OWASP guidance on authentication](https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html) · [OWASP guidance on password storage](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html)
- **First launch or upgrade.** All users must sign in online before accessing the first backend-enabled version, including existing users who upgrade while offline. Preserve the existing on-device data while sign-in is pending. Tell existing users on the sign-in screen that their local data will upload automatically to the signed-in account.
- **Sessions.** Issue a revocable session per device and keep credentials in platform-secure storage. Once signed in, users can reopen the app and read, create, edit, or delete records offline. When a cloud session needs reauthentication, keep local work available and pause sync until the same account signs in again.
- **Logout and switching accounts.** Lock the original account's local data and queued changes on logout. Keep them available to resume when that account signs in again. A different account gets its own local data and queue and cannot read or upload the original account's records.

## Offline-first sync

- Sync transactions, categories and pockets, budgets, limits, and payday rules plus the profile fields needed for those features. Keep device-local settings, such as the app lock, on the device.
- Automatically import the existing device ledger after the first successful sign-in. Preserve row IDs and relationships. Make the import safe to resume or retry without duplicating records. Bind the imported ledger to that account so later account switches cannot import it into another account.
- Commit a local edit and its entry in a persistent outgoing queue together. On reconnect, send pending changes and fetch committed account changes using a server cursor. Acknowledge a local change only after the server commits it. Keep deletion entries until acknowledged even if the local row is cleaned up.
- The last change the server accepts for a record wins, using server-assigned order. This also applies to a delete racing with an edit. A retry of the same mutation keeps its original outcome and does not become a newer change. Apply operations that change related records together, such as moving a category's transactions and deleting the category, in a single transaction.
- Scope every read, mutation, cursor, and snapshot to the authenticated account. Apply pulled changes without re-enqueueing them as local edits.

## Backup and restore

- Save a consistent snapshot of each account's committed finance data daily and retain it for 30 days. The app lists available snapshots and shows their timestamp and contents summary before asking the user to confirm a restore.
- Restore replaces the account's full synced finance dataset with the selected snapshot. Before committing, save a snapshot of the current server state so the user can reverse the restore. Both the safety snapshot and the dataset replacement must succeed for the restore to take effect.
- After restore, devices pull the restored dataset. Keep unsent changes based on the prior state on their original devices for review. Users can choose which changes to reapply under the restored state.
- Store the first release's snapshots on the VPS. The restore feature covers accidental data changes and deletion while the storage is intact. Losing the VPS storage would also lose these snapshots.

## Release checks

- Upgrade a released Drift database with existing finance records. Keep the database intact while sign-in is pending and verify that repeated or interrupted uploads produce one complete ledger in the correct account.
- Verify public Google sign-in on iOS and Android and internal password sign-in on the QA build. Check that ordinary accounts cannot authenticate with a password and that revoked sessions cannot sync.
- Test editing offline across an app restart, retrying writes after a lost response, handling concurrent edits and deletions from two devices, and switching accounts with pending changes.
- Restore a snapshot on one device while another holds unsent changes. Verify the restored state survives reconnect, the pending changes can be reviewed, and the safety snapshot can reverse the restore.
- Validate sync and backup together under staging load on the VPS before deploying to production.
- Resolve public iOS distribution before App Store submission. Guideline 4.8 generally requires an equivalent privacy-preserving option when a third-party login authenticates the primary account. Sign in with Apple is deferred, so Google-only iOS development and testing can proceed while the public release requirement remains open. Apps that support account creation must also offer in-app account deletion. [App Review Guidelines](https://developer.apple.com/app-store/review/guidelines/#login-services) · [Apple account deletion guidance](https://developer.apple.com/help/app-review/guideline-reference/5-1-1-account-deletion)
