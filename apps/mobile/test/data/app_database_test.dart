import 'dart:io';

import 'package:drift/drift.dart' show Value;
import 'package:drift/native.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mibu/data/database/app_database.dart';
import 'package:mibu/data/database/seed.dart';
import 'package:mibu/domain/models/finance.dart';

void main() {
  test(
    'MIBU_RESET: an existing database is wiped, then seeded again',
    () async {
      final dir = await Directory.systemTemp.createTemp('mibu');
      addTearDown(() => dir.delete(recursive: true));
      final file = File('${dir.path}/mibu.sqlite');
      final now = DateTime(2026, 10, 14, 14, 50);

      final seeded = AppDatabase(NativeDatabase(file), () => now, seedFixture);
      expect(await seeded.select(seeded.transactions).get(), isNotEmpty);
      await seeded.close();

      // Reopened with reset + no seed: a fresh install.
      final fresh = AppDatabase(
        NativeDatabase(file),
        () => now,
        (_, _) async {},
        true,
      );
      addTearDown(fresh.close);
      expect(await fresh.select(fresh.transactions).get(), isEmpty);
      expect(await fresh.select(fresh.categories).get(), isEmpty);
      expect(await fresh.select(fresh.profiles).get(), isEmpty);
    },
  );

  test('reopen purges rows soft-deleted over a day ago, keeps referenced '
      'categories', () async {
    final dir = await Directory.systemTemp.createTemp('mibu');
    addTearDown(() => dir.delete(recursive: true));
    final file = File('${dir.path}/mibu.sqlite');
    final now = DateTime(2026, 10, 14, 14, 50);
    final old = now.subtract(const Duration(days: 2));
    // The purge condition is strictly older than 24 hours; the exact cutoff
    // must remain recoverable.
    final recent = now.subtract(const Duration(days: 1));

    final db = AppDatabase(NativeDatabase(file), () => now, seedFixture);
    final txs = await db.select(db.transactions).get();
    final live = txs.length;
    Future<void> deleteTx(String id, DateTime at) =>
        (db.update(db.transactions)..where((t) => t.id.equals(id))).write(
          TransactionsCompanion(deletedAt: Value(at)),
        );
    Future<void> deleteCat(String id, DateTime at) =>
        (db.update(db.categories)..where((c) => c.id.equals(id))).write(
          CategoriesCompanion(deletedAt: Value(at)),
        );
    // Two entries of one category, one gone long ago, one just now.
    final a = txs.firstWhere((t) => t.categoryId != null);
    final b = txs.firstWhere(
      (t) => t.categoryId == a.categoryId && t.id != a.id,
    );
    await deleteTx(a.id, old);
    await deleteTx(b.id, recent);
    await deleteCat(a.categoryId!, old); // still referenced by b
    final free = await db
        .into(db.categories)
        .insertReturning(
          CategoriesCompanion.insert(
            emoji: '🧪',
            name: 'tes',
            kind: CategoryKind.expense,
          ),
        );
    await deleteCat(free.id, old); // referenced by nothing
    // Simulate acknowledged sync outbox so soft-deleted rows are eligible for purge.
    await db.delete(db.outbox).go();
    await db.close();

    final again = AppDatabase(NativeDatabase(file), () => now, seedFixture);
    addTearDown(again.close);
    final left = await again.select(again.transactions).get();
    expect(left.length, live - 1);
    expect(left.any((t) => t.id == a.id), isFalse);
    expect(left.any((t) => t.id == b.id), isTrue); // inside the undo window
    final keptCats = await again.select(again.categories).get();
    expect(keptCats.any((c) => c.id == a.categoryId), isTrue);
    expect(keptCats.any((c) => c.id == free.id), isFalse);
  });

  test(
    'purgeDeleted keeps soft-deleted rows with unacknowledged outbox entries',
    () async {
      final dir = await Directory.systemTemp.createTemp('mibu');
      addTearDown(() => dir.delete(recursive: true));
      final file = File('${dir.path}/mibu.sqlite');
      final now = DateTime(2026, 10, 14, 14, 50);
      final old = now.subtract(const Duration(days: 2));

      final db = AppDatabase(NativeDatabase(file), () => now, (_, _) async {});
      final cat1 = await db
          .into(db.categories)
          .insertReturning(
            CategoriesCompanion.insert(
              emoji: '🍜',
              name: 'makan',
              kind: CategoryKind.expense,
            ),
          );
      final catWithPendingLimit = await db
          .into(db.categories)
          .insertReturning(
            CategoriesCompanion.insert(
              emoji: '☕',
              name: 'ngopi',
              kind: CategoryKind.expense,
            ),
          );
      final pendingLimit = await db
          .into(db.limits)
          .insertReturning(
            LimitsCompanion.insert(
              categoryId: catWithPendingLimit.id,
              periodStart: DateTime(2026, 10, 1),
              periodEnd: DateTime(2026, 11, 1),
              amount: const Value(300000),
            ),
          );
      final tx = await db
          .into(db.transactions)
          .insertReturning(
            TransactionsCompanion.insert(
              amount: -25000,
              categoryId: Value(cat1.id),
              at: old,
            ),
          );
      // Clear initial insert outbox rows, then soft-delete everything.
      await db.delete(db.outbox).go();
      await (db.update(db.transactions)..where((t) => t.id.equals(tx.id)))
          .write(TransactionsCompanion(deletedAt: Value(old)));
      await (db.update(db.categories)..where((c) => c.id.equals(cat1.id)))
          .write(CategoriesCompanion(deletedAt: Value(old)));
      await (db.update(db.categories)
            ..where((c) => c.id.equals(catWithPendingLimit.id)))
          .write(CategoriesCompanion(deletedAt: Value(old)));
      // Acknowledge catWithPendingLimit's delete, but leave a pending outbox
      // entry on its limit so FK constraints remain valid.
      await (db.delete(
        db.outbox,
      )..where((o) => o.recordId.equals(catWithPendingLimit.id))).go();
      await (db.update(db.limits)..where((l) => l.id.equals(pendingLimit.id)))
          .write(const LimitsCompanion(amount: Value(null)));
      await db.close();

      // Reopen triggers purgeDeleted(): nothing with a pending outbox row goes.
      final reopened = AppDatabase(
        NativeDatabase(file),
        () => now,
        (_, _) async {},
      );
      expect(
        (await reopened.select(reopened.transactions).get()).map((t) => t.id),
        contains(tx.id),
      );
      expect(
        (await reopened.select(reopened.categories).get()).map((c) => c.id),
        containsAll([cat1.id, catWithPendingLimit.id]),
      );
      expect(
        (await reopened.select(reopened.limits).get()).map((l) => l.id),
        contains(pendingLimit.id),
      );

      // Once outbox entries are acknowledged, purgeDeleted removes all of them.
      await reopened.delete(reopened.outbox).go();
      await reopened.purgeDeleted();
      expect(await reopened.select(reopened.transactions).get(), isEmpty);
      expect(await reopened.select(reopened.categories).get(), isEmpty);
      expect(await reopened.select(reopened.limits).get(), isEmpty);
      await reopened.close();
    },
  );
}
