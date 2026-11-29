import 'dart:convert';
import 'dart:io';

import 'package:drift/drift.dart' hide isNull, isNotNull;
import 'package:drift/native.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mibu/data/database/app_database.dart';
import 'package:mibu/data/database/sync.dart';
import 'package:mibu/data/repositories/finance_repository.dart';
import 'package:mibu/domain/csv.dart';
import 'package:mibu/domain/models/finance.dart';
import 'package:mibu/domain/period.dart';

import 'migration_test.dart' show v1;

final _uuidV4Pattern = RegExp(
  r'^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$',
);

const _deviceLocalProfileFields = {'hide_amounts', 'recent_searches'};

AppDatabase _memoryDb([DateTime? now]) => AppDatabase(
  DatabaseConnection(NativeDatabase.memory(), closeStreamsSynchronously: true),
  () => now ?? DateTime(2026, 10, 14, 14, 50),
  (_, _) async {},
);

List<String> _decodeFields(OutboxRow row) =>
    (jsonDecode(row.fields) as List).cast<String>();

/// Minimal v1 database helper to materialize an un-upgraded v1 SQLite file on
/// disk (user_version = 1) for testing `bindLegacyDatabase`.
class _LegacyV1Db extends GeneratedDatabase {
  _LegacyV1Db(super.e);

  @override
  int get schemaVersion => 1;

  @override
  Iterable<TableInfo<Table, Object?>> get allTables => const [];

  @override
  MigrationStrategy get migration => MigrationStrategy(
    onCreate: (_) async {
      for (final sql in v1) {
        await customStatement(sql);
      }
    },
  );
}

void main() {
  group('contracts/sync fixtures', () {
    test(
      'entity contracts match SQLite tables and synced trigger columns',
      () async {
        final db = _memoryDb();
        addTearDown(db.close);

        final contractsDir = Directory('../../contracts/sync');
        expect(contractsDir.existsSync(), isTrue);

        final entityFiles = [
          for (final entity in syncedTableColumns.keys)
            File('${contractsDir.path}/$entity.json'),
        ];

        for (final file in entityFiles) {
          final json =
              jsonDecode(file.readAsStringSync()) as Map<String, dynamic>;
          final entity = json['entity'] as String;
          final contractFields = (json['fields'] as Map<String, dynamic>).keys
              .toSet();

          final tableCols = {
            for (final row
                in await db.customSelect('PRAGMA table_info("$entity")').get())
              row.read<String>('name'),
          };
          expect(tableCols, containsAll(contractFields), reason: entity);

          final expectedSynced = entity == 'profiles'
              ? contractFields.difference(_deviceLocalProfileFields)
              : contractFields;
          expect(
            syncedTableColumns[entity]!.toSet(),
            expectedSynced,
            reason: entity,
          );
        }

        // Verify push & pull example payloads reference known entities and fields.
        final push = jsonDecode(
          File('${contractsDir.path}/push.example.json').readAsStringSync(),
        ) as Map<String, dynamic>;
        final mutations =
            (push['request'] as Map<String, dynamic>)['mutations'] as List;
        for (final m in mutations.cast<Map<String, dynamic>>()) {
          final entity = m['entity'] as String;
          final patchKeys = (m['patch'] as Map<String, dynamic>).keys.toSet();
          expect(syncedTableColumns, contains(entity));
          expect(
            syncedTableColumns[entity]!.toSet(),
            containsAll(patchKeys),
            reason: 'push.example.json $entity',
          );
        }

        final pull = jsonDecode(
          File('${contractsDir.path}/pull.example.json').readAsStringSync(),
        ) as Map<String, dynamic>;
        final records =
            (pull['response'] as Map<String, dynamic>)['records'] as List;
        for (final r in records.cast<Map<String, dynamic>>()) {
          final entity = r['entity'] as String;
          final dataKeys = (r['data'] as Map<String, dynamic>).keys.toSet();
          final tableCols = {
            for (final row
                in await db.customSelect('PRAGMA table_info("$entity")').get())
              row.read<String>('name'),
          };
          expect(
            tableCols,
            containsAll(dataKeys),
            reason: 'pull.example.json $entity',
          );
        }
      },
    );
  });

  group('outbox triggers', () {
    late AppDatabase db;
    final now = DateTime(2026, 10, 14, 14, 50);

    setUp(() {
      db = _memoryDb(now);
    });
    tearDown(() => db.close());

    Future<List<OutboxRow>> outboxRows() =>
        (db.select(db.outbox)..orderBy([(o) => OrderingTerm.asc(o.seq)])).get();

    test(
      'insert and update on every synced table emit exact changed fields',
      () async {
        final t1 = DateTime(2026, 10, 1, 8, 0);
        final t2 = DateTime(2026, 10, 2, 9, 0);

        // 1. profiles
        await db
            .into(db.profiles)
            .insert(
              ProfilesCompanion.insert(
                id: const Value('p1'),
                createdAt: Value(t1),
                updatedAt: Value(t1),
                payday: 25,
              ),
            );
        var rows = await outboxRows();
        expect(rows, hasLength(1));
        expect(rows.last.entity, 'profiles');
        expect(rows.last.recordId, 'p1');
        expect(rows.last.groupId, isNull);
        expect(rows.last.mutationId, matches(_uuidV4Pattern));
        expect(_decodeFields(rows.last), syncedTableColumns['profiles']);

        await (db.update(db.profiles)..where((p) => p.id.equals('p1'))).write(
          ProfilesCompanion(
            payday: const Value(10),
            onboardedAt: Value(t2),
            pocketsIntroSeen: const Value(true),
          ),
        );
        rows = await outboxRows();
        expect(rows, hasLength(2));
        expect(_decodeFields(rows.last), [
          'payday',
          'onboarded_at',
          'pockets_intro_seen',
        ]);

        // 2. categories
        await db
            .into(db.categories)
            .insert(
              CategoriesCompanion.insert(
                id: const Value('c1'),
                createdAt: Value(t1),
                updatedAt: Value(t1),
                emoji: '🍜',
                name: 'makan',
                kind: CategoryKind.expense,
              ),
            );
        rows = await outboxRows();
        expect(rows, hasLength(3));
        expect(rows.last.entity, 'categories');
        expect(rows.last.recordId, 'c1');
        expect(_decodeFields(rows.last), syncedTableColumns['categories']);

        await (db.update(db.categories)..where((c) => c.id.equals('c1'))).write(
          const CategoriesCompanion(
            name: Value('kuliner'),
            sortOrder: Value(2),
          ),
        );
        rows = await outboxRows();
        expect(rows, hasLength(4));
        expect(_decodeFields(rows.last), ['name', 'sort_order']);

        // 3. transactions (including NULL <-> value transitions)
        await db
            .into(db.transactions)
            .insert(
              TransactionsCompanion.insert(
                id: const Value('tx1'),
                createdAt: Value(t1),
                updatedAt: Value(t1),
                amount: -25000,
                categoryId: const Value('c1'),
                at: t1,
              ),
            );
        rows = await outboxRows();
        expect(rows, hasLength(5));
        expect(rows.last.entity, 'transactions');
        expect(rows.last.recordId, 'tx1');
        expect(_decodeFields(rows.last), syncedTableColumns['transactions']);

        await (db.update(
          db.transactions,
        )..where((t) => t.id.equals('tx1'))).write(
          TransactionsCompanion(
            categoryId: const Value(null),
            deletedAt: Value(t2),
          ),
        );
        rows = await outboxRows();
        expect(rows, hasLength(6));
        expect(_decodeFields(rows.last), ['deleted_at', 'category_id']);

        await (db.update(db.transactions)..where((t) => t.id.equals('tx1')))
            .write(const TransactionsCompanion(deletedAt: Value(null)));
        rows = await outboxRows();
        expect(rows, hasLength(7));
        expect(_decodeFields(rows.last), ['deleted_at']);

        // 4. budgets
        await db
            .into(db.budgets)
            .insert(
              BudgetsCompanion.insert(
                id: const Value('b1'),
                createdAt: Value(t1),
                updatedAt: Value(t1),
                periodStart: t1,
                periodEnd: t2,
                amount: const Value(5000000),
              ),
            );
        rows = await outboxRows();
        expect(rows, hasLength(8));
        expect(rows.last.entity, 'budgets');
        expect(rows.last.recordId, 'b1');
        expect(_decodeFields(rows.last), syncedTableColumns['budgets']);

        await (db.update(db.budgets)..where((b) => b.id.equals('b1'))).write(
          const BudgetsCompanion(amount: Value(null)),
        );
        rows = await outboxRows();
        expect(rows, hasLength(9));
        expect(_decodeFields(rows.last), ['amount']);

        // 5. limits
        await db
            .into(db.limits)
            .insert(
              LimitsCompanion.insert(
                id: const Value('l1'),
                createdAt: Value(t1),
                updatedAt: Value(t1),
                categoryId: 'c1',
                periodStart: t1,
                periodEnd: t2,
                amount: const Value(1500000),
              ),
            );
        rows = await outboxRows();
        expect(rows, hasLength(10));
        expect(rows.last.entity, 'limits');
        expect(rows.last.recordId, 'l1');
        expect(_decodeFields(rows.last), syncedTableColumns['limits']);

        await (db.update(db.limits)..where((l) => l.id.equals('l1'))).write(
          const LimitsCompanion(amount: Value(2000000)),
        );
        rows = await outboxRows();
        expect(rows, hasLength(11));
        expect(_decodeFields(rows.last), ['amount']);

        // 6. period_rules
        await db
            .into(db.periodRules)
            .insert(
              PeriodRulesCompanion.insert(
                id: const Value('r1'),
                createdAt: Value(t1),
                updatedAt: Value(t1),
                effectiveFrom: t1,
                mode: PeriodMode.payday,
                paydayDay: 25,
              ),
            );
        rows = await outboxRows();
        expect(rows, hasLength(12));
        expect(rows.last.entity, 'period_rules');
        expect(rows.last.recordId, 'r1');
        expect(_decodeFields(rows.last), syncedTableColumns['period_rules']);

        await (db.update(
          db.periodRules,
        )..where((r) => r.id.equals('r1'))).write(
          const PeriodRulesCompanion(
            paydayDay: Value(1),
            shift: Value(PaydayShift.previousWorkday),
          ),
        );
        rows = await outboxRows();
        expect(rows, hasLength(13));
        expect(_decodeFields(rows.last), ['payday_day', 'shift']);

        // Every mutation_id is a unique UUID v4 and seq is strictly increasing.
        expect(rows.map((r) => r.mutationId).toSet(), hasLength(rows.length));
        for (final r in rows) {
          expect(r.mutationId, matches(_uuidV4Pattern));
        }
        for (var i = 1; i < rows.length; i++) {
          expect(rows[i].seq, greaterThan(rows[i - 1].seq));
        }
      },
    );

    test('no-op updates produce zero outbox rows', () async {
      await db
          .into(db.categories)
          .insert(
            CategoriesCompanion.insert(
              id: const Value('c1'),
              emoji: '🍜',
              name: 'makan',
              kind: CategoryKind.expense,
            ),
          );
      await db.delete(db.outbox).go();

      await (db.update(db.categories)..where((c) => c.id.equals('c1'))).write(
        const CategoriesCompanion(
          emoji: Value('🍜'),
          name: Value('makan'),
          deletedAt: Value(null),
        ),
      );
      expect(await outboxRows(), isEmpty);
    });

    test('device-local profile columns (hide_amounts, recent_searches) produce no outbox row', () async {
      final repo = FinanceRepository(db);
      await db
          .into(db.profiles)
          .insert(ProfilesCompanion.insert(id: const Value('p1'), payday: 25));
      await db.delete(db.outbox).go();

      await repo.setHideAmounts(HideAmounts.all);
      await repo.setRecentSearches(['kopi', 'bensin']);
      await (db.update(db.profiles)..where((p) => p.id.equals('p1'))).write(
        const ProfilesCompanion(
          hideAmounts: Value(HideAmounts.income),
          recentSearches: Value('makan'),
        ),
      );
      expect(await outboxRows(), isEmpty);

      // Changing a synced column alongside a local column emits only the synced column.
      await (db.update(db.profiles)..where((p) => p.id.equals('p1'))).write(
        const ProfilesCompanion(
          hideAmounts: Value(HideAmounts.none),
          payday: Value(15),
        ),
      );
      final rows = await outboxRows();
      expect(rows, hasLength(1));
      expect(_decodeFields(rows.single), ['payday']);
    });

    test(
      'applyingRemote suppresses triggers and restores flag after',
      () async {
        await applyingRemote(db, () async {
          await db
              .into(db.categories)
              .insert(
                CategoriesCompanion.insert(
                  id: const Value('c1'),
                  emoji: '🍜',
                  name: 'makan',
                  kind: CategoryKind.expense,
                ),
              );
          await applyingRemote(db, () async {
            await (db.update(db.categories)..where((c) => c.id.equals('c1')))
                .write(const CategoriesCompanion(name: Value('kuliner')));
          });
          // Still applying in outer block.
          await db
              .into(db.transactions)
              .insert(
                TransactionsCompanion.insert(
                  id: const Value('tx1'),
                  amount: -15000,
                  categoryId: const Value('c1'),
                  at: now,
                ),
              );
        });
        expect(await outboxRows(), isEmpty);
        expect((await db.select(db.syncState).getSingle()).applying, isFalse);

        // Errors inside applyingRemote roll back and leave applying = false.
        await expectLater(
          applyingRemote(db, () async {
            await db
                .into(db.budgets)
                .insert(
                  BudgetsCompanion.insert(
                    id: const Value('b1'),
                    periodStart: now,
                    periodEnd: now,
                  ),
                );
            throw StateError('boom');
          }),
          throwsStateError,
        );
        expect((await db.select(db.syncState).getSingle()).applying, isFalse);
        expect(await db.select(db.budgets).get(), isEmpty);

        // Subsequent local write emits normally.
        await (db.update(db.transactions)..where((t) => t.id.equals('tx1')))
            .write(const TransactionsCompanion(amount: Value(-20000)));
        final rows = await outboxRows();
        expect(rows, hasLength(1));
        expect(_decodeFields(rows.single), ['amount']);
      },
    );

    test('deleteCategory with moveTo groups moved transactions and category delete under one group_id', () async {
      final repo = FinanceRepository(db);
      final period = const CalendarMonthResolver().periodOf(now);
      final src = await repo.addCategory(
        emoji: '🐶',
        name: 'anabul',
        kind: CategoryKind.expense,
        monthlyLimit: 500000,
        period: period,
      );
      final dst = await repo.addCategory(
        emoji: '🍜',
        name: 'makan',
        kind: CategoryKind.expense,
        monthlyLimit: null,
        period: period,
      );
      await repo.addTransaction(
        amount: -100000,
        categoryId: src,
        place: 'petshop',
        note: '',
        tags: const [],
        at: now,
      );
      await repo.addTransaction(
        amount: -200000,
        categoryId: src,
        place: 'vet',
        note: '',
        tags: const [],
        at: now,
      );
      await db.delete(db.outbox).go();

      final moved = await repo.deleteCategory(src, moveTo: dst);
      expect(moved, hasLength(2));

      final rows = await outboxRows();
      expect(rows, hasLength(3));
      final groups = rows.map((r) => r.groupId).toSet();
      expect(groups, hasLength(1));
      expect(groups.single, isNotNull);
      expect(groups.single, matches(_uuidV4Pattern));
      expect(rows.where((r) => r.entity == 'transactions'), hasLength(2));
      expect(
        rows.where((r) => r.entity == 'categories' && r.recordId == src),
        hasLength(1),
      );
      expect((await db.select(db.syncState).getSingle()).currentGroup, isNull);

      // undoDeleteCategory also groups restore + moves back.
      await db.delete(db.outbox).go();
      await repo.undoDeleteCategory(src, moved);
      final undoRows = await outboxRows();
      expect(undoRows, hasLength(3));
      expect(undoRows.map((r) => r.groupId).toSet(), hasLength(1));
      expect(undoRows.first.groupId, isNotNull);
      expect(undoRows.first.groupId, isNot(groups.single));
    });

    test(
      'other multi-row FinanceRepository operations share a group_id',
      () async {
        final repo = FinanceRepository(db);
        final period = const CalendarMonthResolver().periodOf(now);

        // completeSetup
        await repo.completeSetup(
          budget: 5000000,
          payday: 25,
          pockets: {'makan'},
          now: now,
        );
        var rows = await outboxRows();
        expect(rows.length, greaterThan(3));
        expect(rows.map((r) => r.groupId).toSet(), hasLength(1));
        expect(rows.first.groupId, isNotNull);
        await db.delete(db.outbox).go();

        // setPayday (profile + period_rules)
        final periods = await repo.watchPeriods().first;
        await repo.setPayday(10, periods: periods, now: now);
        rows = await outboxRows();
        expect(rows.map((r) => r.entity).toSet(), {'profiles', 'period_rules'});
        expect(rows.map((r) => r.groupId).toSet(), hasLength(1));
        expect(rows.first.groupId, isNotNull);
        await db.delete(db.outbox).go();

        // addCategory with limit (categories + limits)
        final gym = await repo.addCategory(
          emoji: '🏋️',
          name: 'gym',
          kind: CategoryKind.expense,
          monthlyLimit: 300000,
          period: period,
        );
        rows = await outboxRows();
        expect(rows.map((r) => r.entity).toSet(), {'categories', 'limits'});
        expect(rows.map((r) => r.groupId).toSet(), hasLength(1));
        expect(rows.first.groupId, isNotNull);
        await db.delete(db.outbox).go();

        // updateCategory changing limit (categories + limits)
        await repo.updateCategory(
          gym,
          emoji: '🧘',
          name: 'yoga',
          kind: CategoryKind.expense,
          monthlyLimit: 400000,
          period: period,
        );
        rows = await outboxRows();
        expect(rows.map((r) => r.entity).toSet(), {'categories', 'limits'});
        expect(rows.map((r) => r.groupId).toSet(), hasLength(1));
        expect(rows.first.groupId, isNotNull);
        await db.delete(db.outbox).go();

        // reorderCategories
        final catIds = [
          for (final c in await repo.watchCategories(period).first) c.id,
        ];
        await repo.reorderCategories(catIds.reversed.toList());
        rows = await outboxRows();
        expect(rows, hasLength(catIds.length));
        expect(rows.map((r) => r.groupId).toSet(), hasLength(1));
        expect(rows.first.groupId, isNotNull);
        await db.delete(db.outbox).go();

        // importCsv + undoImport
        final cats = await repo.watchCategories(period).first;
        final plan = planImport(
          parseTransactionsCsv(
            '$csvHeader\r\n'
            '2026-10-03,08:00,pengeluaran,30000,boba,🧋,kopken,,manis\r\n'
            '2026-10-03,12:00,pengeluaran,25000,makan,🍜,,,\r\n',
          )!,
          existing: const [],
          categories: cats,
        );
        final imported = await repo.importCsv(plan);
        rows = await outboxRows();
        expect(rows.map((r) => r.entity).toSet(), {
          'categories',
          'transactions',
        });
        expect(rows.map((r) => r.groupId).toSet(), hasLength(1));
        expect(rows.first.groupId, isNotNull);
        await db.delete(db.outbox).go();

        await repo.undoImport(imported.txIds, imported.categoryIds);
        rows = await outboxRows();
        expect(rows.map((r) => r.entity).toSet(), {
          'categories',
          'transactions',
        });
        expect(rows.map((r) => r.groupId).toSet(), hasLength(1));
        expect(rows.first.groupId, isNotNull);
        expect(
          (await db.select(db.syncState).getSingle()).currentGroup,
          isNull,
        );
      },
    );

    test('withSyncGroup nests cleanly and rolls back on error', () async {
      await withSyncGroup(db, () async {
        await db
            .into(db.categories)
            .insert(
              CategoriesCompanion.insert(
                id: const Value('c1'),
                emoji: '🍜',
                name: 'makan',
                kind: CategoryKind.expense,
              ),
            );
        await withSyncGroup(db, () async {
          await db
              .into(db.transactions)
              .insert(
                TransactionsCompanion.insert(
                  id: const Value('tx1'),
                  amount: -10000,
                  categoryId: const Value('c1'),
                  at: now,
                ),
              );
        });
      });
      final rows = await outboxRows();
      expect(rows, hasLength(2));
      expect(rows.map((r) => r.groupId).toSet(), hasLength(1));
      expect(rows.first.groupId, isNotNull);
      expect((await db.select(db.syncState).getSingle()).currentGroup, isNull);

      await db.delete(db.outbox).go();
      await expectLater(
        withSyncGroup(db, () async {
          await db
              .into(db.budgets)
              .insert(
                BudgetsCompanion.insert(
                  id: const Value('b1'),
                  periodStart: now,
                  periodEnd: now,
                ),
              );
          throw StateError('rollback');
        }),
        throwsStateError,
      );
      expect(await db.select(db.budgets).get(), isEmpty);
      expect(await outboxRows(), isEmpty);
      expect((await db.select(db.syncState).getSingle()).currentGroup, isNull);
    });
  });

  group('per-account database & legacy bind', () {
    late Directory dir;

    setUp(() async {
      dir = await Directory.systemTemp.createTemp('mibu_accounts_');
    });
    tearDown(() async {
      if (await dir.exists()) await dir.delete(recursive: true);
    });

    test('openAccountDatabase isolates mibu_<accountId> files', () async {
      final dbA = openAccountDatabase('acc-a', directory: dir);
      final dbB = openAccountDatabase('acc-b', directory: dir);
      addTearDown(dbA.close);
      addTearDown(dbB.close);

      await dbA
          .into(dbA.categories)
          .insert(
            CategoriesCompanion.insert(
              emoji: '🍜',
              name: 'makan',
              kind: CategoryKind.expense,
            ),
          );

      expect(await dbA.select(dbA.categories).get(), hasLength(1));
      expect(await dbB.select(dbB.categories).get(), isEmpty);
      expect(File('${dir.path}/mibu_acc-a.sqlite').existsSync(), isTrue);
      expect(File('${dir.path}/mibu_acc-b.sqlite').existsSync(), isTrue);
    });

    test('bindLegacyDatabase upgrades raw v1 mibu.sqlite, renames with sidecars, sets account_id, and is idempotent', () async {
      final legacyFile = File('${dir.path}/mibu.sqlite');
      // Materialize an un-upgraded v1 database on disk (user_version = 1).
      final legacyV1 = _LegacyV1Db(NativeDatabase(legacyFile));
      await legacyV1.customStatement(
        "INSERT INTO categories (id, created_at, updated_at, emoji, name, kind) "
        "VALUES ('c1', 1790000000, 1790000000, '🍜', 'makan', 'expense')",
      );
      await legacyV1.customStatement(
        "INSERT INTO transactions (id, created_at, updated_at, amount, "
        "category_id, at) VALUES ('t1', 1790000000, 1790000000, -45000, "
        "'c1', 1790000000)",
      );
      await legacyV1.close();

      // Simulate persistent -wal and -shm sidecars next to mibu.sqlite.
      final legacyWal = File('${legacyFile.path}-wal')..writeAsBytesSync([]);
      final legacyShm = File('${legacyFile.path}-shm')..writeAsBytesSync([]);

      final bound = await bindLegacyDatabase('acc-1', directory: dir);
      expect(bound, isTrue);

      expect(legacyFile.existsSync(), isFalse);
      expect(legacyWal.existsSync(), isFalse);
      expect(legacyShm.existsSync(), isFalse);
      expect(File('${dir.path}/mibu_acc-1.sqlite').existsSync(), isTrue);
      expect(File('${dir.path}/mibu_acc-1.sqlite-wal').existsSync(), isTrue);
      expect(File('${dir.path}/mibu_acc-1.sqlite-shm').existsSync(), isTrue);

      final accountDb = openAccountDatabase('acc-1', directory: dir);
      addTearDown(accountDb.close);
      final state = await accountDb.select(accountDb.syncState).getSingle();
      expect(state.accountId, 'acc-1');
      final tx = await accountDb.select(accountDb.transactions).getSingle();
      expect((tx.id, tx.amount), ('t1', -45000));

      // Second call is a no-op because legacy file is already gone.
      expect(await bindLegacyDatabase('acc-1', directory: dir), isFalse);
      expect(await bindLegacyDatabase('acc-2', directory: dir), isFalse);
    });

    test('bindLegacyDatabase refuses when legacy file is already bound to another account', () async {
      final legacyFile = File('${dir.path}/mibu.sqlite');
      final db = AppDatabase(
        NativeDatabase(legacyFile),
        DateTime.now,
        (_, _) async {},
      );
      await (db.update(db.syncState)..where((s) => s.id.equals(1))).write(
        const SyncStateCompanion(accountId: Value('acc-1')),
      );
      await db.close();

      await expectLater(
        bindLegacyDatabase('acc-2', directory: dir),
        throwsA(
          isA<LegacyDatabaseBoundException>()
              .having((e) => e.existingAccountId, 'existingAccountId', 'acc-1')
              .having(
                (e) => e.requestedAccountId,
                'requestedAccountId',
                'acc-2',
              ),
        ),
      );

      // Legacy file remains untouched; no acc-2 database was created.
      expect(legacyFile.existsSync(), isTrue);
      expect(File('${dir.path}/mibu_acc-2.sqlite').existsSync(), isFalse);

      // Original account can still finish binding & renaming it.
      expect(await bindLegacyDatabase('acc-1', directory: dir), isTrue);
      expect(legacyFile.existsSync(), isFalse);
      expect(File('${dir.path}/mibu_acc-1.sqlite').existsSync(), isTrue);
    });

    test('bindLegacyDatabase refuses when target account file already exists and validates accountId', () async {
      final legacyFile = File('${dir.path}/mibu.sqlite');
      final legacy = AppDatabase(
        NativeDatabase(legacyFile),
        DateTime.now,
        (_, _) async {},
      );
      await legacy.select(legacy.syncState).getSingle();
      await legacy.close();

      final existing = openAccountDatabase('acc-1', directory: dir);
      await existing.select(existing.syncState).getSingle();
      await existing.close();

      await expectLater(
        bindLegacyDatabase('acc-1', directory: dir),
        throwsStateError,
      );
      expect(legacyFile.existsSync(), isTrue);

      expect(
        () => openAccountDatabase('', directory: dir),
        throwsArgumentError,
      );
      expect(
        () => openAccountDatabase('../escape', directory: dir),
        throwsArgumentError,
      );
      await expectLater(
        bindLegacyDatabase('../escape', directory: dir),
        throwsArgumentError,
      );
    });
  });
}
