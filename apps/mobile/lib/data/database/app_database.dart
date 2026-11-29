import 'package:drift/drift.dart';
import 'package:drift_flutter/drift_flutter.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:uuid/uuid.dart';

import '../../domain/models/finance.dart';
import '../../domain/period.dart';
import 'seed.dart';
import 'sync.dart';

part 'app_database.g.dart';

const _uuid = Uuid();

/// UUID IDs and timestamps on every table support future sync, including
/// soft-deleted rows. See mvp.md.
mixin SyncColumns on Table {
  TextColumn get id => text().clientDefault(_uuid.v4)();
  DateTimeColumn get createdAt => dateTime().clientDefault(DateTime.now)();
  DateTimeColumn get updatedAt => dateTime().clientDefault(DateTime.now)();
  DateTimeColumn get deletedAt => dateTime().nullable()();

  @override
  Set<Column> get primaryKey => {id};
}

@DataClassName('ProfileRow')
class Profiles extends Table with SyncColumns {
  IntColumn get payday =>
      integer()(); // 1–31; 31 means month end, capped at the last day.
  IntColumn get hideAmounts =>
      intEnum<HideAmounts>().withDefault(const Constant(0))(); // 0 = none
  DateTimeColumn get onboardedAt => dateTime().nullable()();
  TextColumn get recentSearches =>
      text().withDefault(const Constant(''))(); // newline-separated, ≤ 5
  // 03.1l pocket intro: shown until dismissed with "oke".
  BoolColumn get pocketsIntroSeen =>
      boolean().withDefault(const Constant(false))();
}

@DataClassName('CategoryRow')
class Categories extends Table with SyncColumns {
  TextColumn get emoji => text()();
  TextColumn get name => text()();
  TextColumn get kind => textEnum<CategoryKind>()();
  IntColumn get sortOrder => integer().withDefault(const Constant(0))();
  // Marks salary income used to resolve payday cycles.
  BoolColumn get isPayday => boolean().withDefault(const Constant(false))();
}

@DataClassName('TransactionRow')
@TableIndex(name: 'transactions_at', columns: {#at})
@TableIndex(name: 'transactions_category', columns: {#categoryId})
class Transactions extends Table with SyncColumns {
  IntColumn get amount => integer()(); // Negative = expense.
  TextColumn get categoryId =>
      text().nullable().references(Categories, #id)(); // Null = uncategorized.
  TextColumn get place => text().withDefault(const Constant(''))();
  TextColumn get note => text().withDefault(const Constant(''))();
  TextColumn get tags =>
      text().withDefault(const Constant(''))(); // comma-separated, ≤ 3
  DateTimeColumn get at => dateTime()();
}

/// Monthly budget by period (00.16). The row with the latest [periodStart]
/// at or before a period's start is in force; periods without their own row
/// keep the previous value without changing historical rows. Null [amount] removes the
/// budget from that period onward.
@DataClassName('BudgetRow')
class Budgets extends Table with SyncColumns {
  DateTimeColumn get periodStart => dateTime()(); // date-only
  DateTimeColumn get periodEnd => dateTime()(); // exclusive
  IntColumn get amount => integer().nullable()();
}

/// A category's monthly limit by period, resolved like [Budgets]. A category
/// with an active limit is a pocket. Null [amount] removes the limit.
@DataClassName('LimitRow')
@TableIndex(name: 'limits_category', columns: {#categoryId})
class Limits extends Table with SyncColumns {
  TextColumn get categoryId => text().references(Categories, #id)();
  DateTimeColumn get periodStart => dateTime()();
  DateTimeColumn get periodEnd => dateTime()();
  IntColumn get amount => integer().nullable()();
}

/// Append-only period rules: changes start at the end of the running period,
/// preserving past periods. Empty means calendar months (v1). See
/// [SegmentedResolver].
@DataClassName('PeriodRuleRow')
class PeriodRules extends Table with SyncColumns {
  DateTimeColumn get effectiveFrom => dateTime()(); // date-only
  TextColumn get mode => textEnum<PeriodMode>()();
  IntColumn get paydayDay => integer()(); // as Profiles.payday
  TextColumn get shift =>
      textEnum<PaydayShift>().withDefault(Constant(PaydayShift.none.name))();
}

/// Pending local mutations written by SQLite triggers on synced tables.
/// Removed only once the server acknowledges them.
@DataClassName('OutboxRow')
@TableIndex(name: 'outbox_entity_record', columns: {#entity, #recordId})
class Outbox extends Table {
  @override
  String get tableName => 'outbox';

  IntColumn get seq => integer().autoIncrement()();
  TextColumn get mutationId => text().unique()();
  TextColumn get groupId => text().nullable()();
  TextColumn get entity => text()();
  TextColumn get recordId => text()();
  TextColumn get fields => text()();
  DateTimeColumn get createdAt => dateTime().clientDefault(DateTime.now)();
}

/// Single-row sync metadata read by outbox triggers (`applying`,
/// `current_group`) and per-account binding (`account_id`, `last_sync_id`).
@DataClassName('SyncStateRow')
class SyncState extends Table {
  @override
  String get tableName => 'sync_state';

  IntColumn get id => integer().withDefault(const Constant(1))();
  TextColumn get accountId => text().nullable()();
  IntColumn get lastSyncId => integer().withDefault(const Constant(0))();
  BoolColumn get applying => boolean().withDefault(const Constant(false))();
  TextColumn get currentGroup => text().nullable()();

  @override
  Set<Column> get primaryKey => {id};

  @override
  List<String> get customConstraints => const ['CHECK (id = 1)'];
}

@DriftDatabase(
  tables: [
    Profiles,
    Categories,
    Transactions,
    PeriodRules,
    Budgets,
    Limits,
    Outbox,
    SyncState,
  ],
)
class AppDatabase extends _$AppDatabase {
  AppDatabase([
    QueryExecutor? executor,
    this._now = DateTime.now,
    this._seed = seedFixture,
    this._reset = false,
  ]) : super(executor ?? driftDatabase(name: legacyDatabaseName));

  final DateTime Function() _now;

  // Sample data, debug only (see MIBU_SEED below); a release build starts
  // empty and completes setup in 01.4.
  final Seed _seed;

  // Debug: wipe every row on open, then seed again (MIBU_RESET below).
  final bool _reset;

  // v1 is released and has real user data (tag release-baseline). Table
  // changes require a version bump, an onUpgrade step, and a migration
  // test with the old schema. Never edit a released schema in place.
  @override
  int get schemaVersion => 2;

  /// Permanently remove rows soft-deleted over a day ago whose delete has been
  /// acknowledged (no pending outbox entry). Keep categories still referenced
  /// by any transaction or by a limit with a pending outbox entry.
  Future<void> purgeDeleted() async {
    final cutoff = _now().subtract(const Duration(days: 1));
    JoinedSelectStatement<HasResultSet, dynamic> pending(String entity) =>
        selectOnly(outbox)
          ..addColumns([outbox.recordId])
          ..where(outbox.entity.equals(entity));

    await (delete(transactions)..where(
          (t) =>
              t.deletedAt.isSmallerThanValue(cutoff) &
              t.id.isNotInQuery(pending('transactions')),
        ))
        .go();

    final usedByTx = selectOnly(transactions)
      ..addColumns([transactions.categoryId])
      ..where(transactions.categoryId.isNotNull());
    final usedByPendingLimit = selectOnly(limits)
      ..addColumns([limits.categoryId])
      ..where(limits.id.isInQuery(pending('limits')));
    final pendingCategories = pending('categories');

    final gone = selectOnly(categories)
      ..addColumns([categories.id])
      ..where(
        categories.deletedAt.isSmallerThanValue(cutoff) &
            categories.id.isNotInQuery(usedByTx) &
            categories.id.isNotInQuery(usedByPendingLimit) &
            categories.id.isNotInQuery(pendingCategories),
      );

    await (delete(limits)..where((l) => l.categoryId.isInQuery(gone))).go();
    await (delete(categories)..where(
          (c) =>
              c.deletedAt.isSmallerThanValue(cutoff) &
              c.id.isNotInQuery(usedByTx) &
              c.id.isNotInQuery(usedByPendingLimit) &
              c.id.isNotInQuery(pendingCategories),
        ))
        .go();
  }

  Future<void> _initSyncV2() async {
    await into(syncState).insert(
      const SyncStateCompanion(id: Value(1)),
      mode: InsertMode.insertOrIgnore,
    );
    for (final sql in syncTriggerStatements()) {
      await customStatement(sql);
    }
  }

  @override
  MigrationStrategy get migration => MigrationStrategy(
    onCreate: (m) async {
      await m.createAll();
      await _initSyncV2();
    },
    onUpgrade: (m, from, to) async {
      if (from < 2) {
        await m.createTable(outbox);
        await m.createIndex(outboxEntityRecord);
        await m.createTable(syncState);
        await _initSyncV2();
      }
    },
    beforeOpen: (details) async {
      await customStatement('PRAGMA foreign_keys = ON');
      if (!details.wasCreated) await purgeDeleted();
      if (!kDebugMode || !(details.wasCreated || _reset)) return;
      if (!details.wasCreated) {
        await transaction(() async {
          await delete(transactions).go(); // FK order: entries first
          await delete(limits).go();
          await delete(categories).go();
          await delete(budgets).go();
          await delete(profiles).go();
          await delete(periodRules).go();
          await delete(outbox).go();
        });
      }
      await _seed(this, _now());
    },
  );
}

/// Debug sample data: `--dart-define=MIBU_SEED=demo|fixture|none`
/// (none = a real first run through 01.1 → 01.4).
/// `--dart-define=MIBU_RESET=true` wipes the data on every launch first, so
/// a dev device behaves like a fresh install (see `make fresh`).
const _seedMode = String.fromEnvironment('MIBU_SEED', defaultValue: 'demo');
const _resetOnOpen = bool.fromEnvironment('MIBU_RESET');

final appDatabaseProvider = Provider<AppDatabase>((ref) {
  final db = AppDatabase(null, DateTime.now, switch (_seedMode) {
    'fixture' => seedFixture,
    'none' => (_, _) async {},
    _ => seedDemo,
  }, _resetOnOpen);
  ref.onDispose(db.close);
  return db;
});
