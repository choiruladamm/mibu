import 'dart:convert';
import 'dart:io';

import 'package:drift/drift.dart';
import 'package:drift/native.dart';
import 'package:drift_flutter/drift_flutter.dart';
import 'package:path_provider/path_provider.dart';
import 'package:uuid/uuid.dart';

import 'app_database.dart';
import 'seed.dart';

const _uuid = Uuid();
final _accountIdPattern = RegExp(r'^[A-Za-z0-9_-]+$');

/// Legacy single-file Drift database name shipped in v1 (`mibu.sqlite`).
const legacyDatabaseName = 'mibu';

/// Synced tables and their synced SQL column names (matching `contracts/sync`).
/// Device-local profile columns (`hide_amounts`, `recent_searches`) are omitted
/// so local-only toggles never produce outbox rows.
const syncedTableColumns = <String, List<String>>{
  'profiles': [
    'id',
    'created_at',
    'updated_at',
    'deleted_at',
    'payday',
    'onboarded_at',
    'pockets_intro_seen',
  ],
  'categories': [
    'id',
    'created_at',
    'updated_at',
    'deleted_at',
    'emoji',
    'name',
    'kind',
    'sort_order',
    'is_payday',
  ],
  'transactions': [
    'id',
    'created_at',
    'updated_at',
    'deleted_at',
    'amount',
    'category_id',
    'place',
    'note',
    'tags',
    'at',
  ],
  'budgets': [
    'id',
    'created_at',
    'updated_at',
    'deleted_at',
    'period_start',
    'period_end',
    'amount',
  ],
  'limits': [
    'id',
    'created_at',
    'updated_at',
    'deleted_at',
    'category_id',
    'period_start',
    'period_end',
    'amount',
  ],
  'period_rules': [
    'id',
    'created_at',
    'updated_at',
    'deleted_at',
    'effective_from',
    'mode',
    'payday_day',
    'shift',
  ],
};

/// RFC 4122 UUID v4 generated in SQLite using `randomblob` and bitmasking
/// (avoids `abs(random())` overflow on INT64_MIN).
const _sqlUuidV4 =
    "lower("
    "hex(randomblob(4)) || '-' || "
    "hex(randomblob(2)) || '-' || "
    "'4' || substr(hex(randomblob(2)), 2) || '-' || "
    "substr('89ab', 1 + (random() & 3), 1) || substr(hex(randomblob(2)), 2) || '-' || "
    "hex(randomblob(6))"
    ")";

/// `CREATE TRIGGER` statements for every synced table (AFTER INSERT and AFTER
/// UPDATE). Executed in both `onCreate` and the v2 `onUpgrade` step.
///
/// These reflect the current columns. When a later schema version changes a
/// synced table, freeze the v2 column list for the `from < 2` step (a v1 → vN
/// upgrade runs it before the new columns exist), then drop and recreate the
/// triggers in the new version's step. See `.claude/rules/database.md`.
List<String> syncTriggerStatements() {
  final statements = <String>[];
  for (final MapEntry(key: table, value: columns)
      in syncedTableColumns.entries) {
    final allFieldsJson = jsonEncode(columns);
    final anyChanged = [for (final col in columns) 'NEW.$col IS NOT OLD.$col']
        .join(' OR ');
    final changedFieldsExpr = [
      for (final col in columns)
        "CASE WHEN NEW.$col IS NOT OLD.$col THEN ',\"$col\"' ELSE '' END",
    ].join(' || ');

    statements.add(
      'CREATE TRIGGER outbox_${table}_insert '
      'AFTER INSERT ON "$table" '
      'WHEN (SELECT applying FROM sync_state) = 0 '
      'BEGIN '
      'INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) '
      'VALUES ('
      '$_sqlUuidV4, '
      '(SELECT current_group FROM sync_state), '
      "'$table', "
      'NEW.id, '
      "'$allFieldsJson', "
      "CAST(strftime('%s', 'now') AS INTEGER)"
      '); '
      'END',
    );

    statements.add(
      'CREATE TRIGGER outbox_${table}_update '
      'AFTER UPDATE ON "$table" '
      'WHEN (SELECT applying FROM sync_state) = 0 '
      'AND ($anyChanged) '
      'BEGIN '
      'INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) '
      'VALUES ('
      '$_sqlUuidV4, '
      '(SELECT current_group FROM sync_state), '
      "'$table', "
      'NEW.id, '
      "'[' || substr($changedFieldsExpr, 2) || ']', "
      "CAST(strftime('%s', 'now') AS INTEGER)"
      '); '
      'END',
    );
  }
  return statements;
}

/// Runs [action] in a Drift transaction with a fresh `sync_state.current_group`
/// so every outbox row emitted inside it shares one `group_id`. Nested calls
/// reuse the active group.
Future<T> withSyncGroup<T>(AppDatabase db, Future<T> Function() action) =>
    db.transaction(() async {
      final prev = (await db.select(db.syncState).getSingle()).currentGroup;
      if (prev != null) return action();
      await (db.update(db.syncState)..where((s) => s.id.equals(1))).write(
        SyncStateCompanion(currentGroup: Value(_uuid.v4())),
      );
      try {
        return await action();
      } finally {
        await (db.update(db.syncState)..where((s) => s.id.equals(1))).write(
          const SyncStateCompanion(currentGroup: Value(null)),
        );
      }
    });

/// Runs [action] in a Drift transaction with `sync_state.applying = 1` so
/// outbox triggers skip writes made while applying pulled server records.
Future<T> applyingRemote<T>(AppDatabase db, Future<T> Function() action) =>
    db.transaction(() async {
      final already = (await db.select(db.syncState).getSingle()).applying;
      if (already) return action();
      await (db.update(db.syncState)..where((s) => s.id.equals(1))).write(
        const SyncStateCompanion(applying: Value(true)),
      );
      try {
        return await action();
      } finally {
        await (db.update(db.syncState)..where((s) => s.id.equals(1))).write(
          const SyncStateCompanion(applying: Value(false)),
        );
      }
    });

/// Thrown by [bindLegacyDatabase] when the legacy `mibu` database is already
/// bound to a different account.
class LegacyDatabaseBoundException implements Exception {
  LegacyDatabaseBoundException({
    required this.existingAccountId,
    required this.requestedAccountId,
  });

  final String existingAccountId;
  final String requestedAccountId;

  @override
  String toString() =>
      'Legacy database is already bound to account "$existingAccountId", '
      'cannot bind to "$requestedAccountId".';
}

String _validateAccountId(String accountId) {
  if (!_accountIdPattern.hasMatch(accountId)) {
    throw ArgumentError.value(
      accountId,
      'accountId',
      'Must be non-empty and contain only letters, digits, "_", or "-".',
    );
  }
  return accountId;
}

/// Returns the Drift database name (`mibu_<accountId>`) for [accountId].
String accountDatabaseName(String accountId) =>
    'mibu_${_validateAccountId(accountId)}';

Future<void> _noSeed(AppDatabase _, DateTime _) async {}

/// Opens the per-account Drift database (`mibu_<accountId>`).
///
/// Pass [directory] in tests to store the file inside a temporary directory
/// instead of the platform documents directory.
AppDatabase openAccountDatabase(
  String accountId, {
  Directory? directory,
  DateTime Function() now = DateTime.now,
  Seed seed = _noSeed,
  bool reset = false,
}) {
  final name = accountDatabaseName(accountId);
  final executor = directory != null
      ? NativeDatabase(File('${directory.path}/$name.sqlite'))
      : driftDatabase(name: name);
  return AppDatabase(executor, now, seed, reset);
}

/// Binds the legacy `mibu` database file (and its `-wal`/`-shm` sidecars if
/// present) to [accountId] once by setting `sync_state.account_id` and renaming
/// the files to `mibu_<accountId>`.
///
/// Close any open [AppDatabase] pointing at `mibu` before calling this.
///
/// Returns `true` if a legacy database was bound and renamed, or `false` if no
/// legacy `mibu.sqlite` file exists. Throws [LegacyDatabaseBoundException] if
/// the legacy file is already bound to a different account, and [StateError] if
/// `mibu_<accountId>.sqlite` already exists alongside a legacy file.
Future<bool> bindLegacyDatabase(
  String accountId, {
  Directory? directory,
}) async {
  final targetName = accountDatabaseName(accountId);
  final dir = directory ?? await getApplicationDocumentsDirectory();
  final legacy = File('${dir.path}/$legacyDatabaseName.sqlite');
  if (!await legacy.exists()) return false;

  final target = File('${dir.path}/$targetName.sqlite');
  if (await target.exists()) {
    throw StateError(
      'Cannot bind legacy database: target "${target.path}" already exists.',
    );
  }

  final db = AppDatabase(NativeDatabase(legacy), DateTime.now, _noSeed);
  try {
    final state = await db.select(db.syncState).getSingle();
    if (state.accountId != null && state.accountId != accountId) {
      throw LegacyDatabaseBoundException(
        existingAccountId: state.accountId!,
        requestedAccountId: accountId,
      );
    }
    if (state.accountId == null) {
      await (db.update(db.syncState)..where((s) => s.id.equals(1))).write(
        SyncStateCompanion(accountId: Value(accountId)),
      );
    }
  } finally {
    await db.close();
  }

  await legacy.rename(target.path);
  for (final suffix in const ['-wal', '-shm']) {
    final sidecar = File('${legacy.path}$suffix');
    if (await sidecar.exists()) {
      await sidecar.rename('${target.path}$suffix');
    }
  }
  return true;
}
