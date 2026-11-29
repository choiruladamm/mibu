import 'dart:convert';

import 'package:drift/drift.dart' hide isNull, isNotNull;
import 'package:drift/native.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mibu/data/database/app_database.dart';
import 'package:mibu/domain/models/finance.dart';
import 'package:mibu/domain/period.dart';

/// v1 = the baseline that shipped (tag release-baseline): the schema exactly
/// as created on the phone. Never edit it; add v2, v3 … next to it when a
/// table changes (copy the previous list, apply the change).
const v1 = [
  '''CREATE TABLE "budgets" ("id" TEXT NOT NULL, "created_at" INTEGER NOT NULL, "updated_at" INTEGER NOT NULL, "deleted_at" INTEGER NULL, "period_start" INTEGER NOT NULL, "period_end" INTEGER NOT NULL, "amount" INTEGER NULL, PRIMARY KEY ("id"))''',
  '''CREATE TABLE "categories" ("id" TEXT NOT NULL, "created_at" INTEGER NOT NULL, "updated_at" INTEGER NOT NULL, "deleted_at" INTEGER NULL, "emoji" TEXT NOT NULL, "name" TEXT NOT NULL, "kind" TEXT NOT NULL, "sort_order" INTEGER NOT NULL DEFAULT 0, "is_payday" INTEGER NOT NULL DEFAULT 0 CHECK ("is_payday" IN (0, 1)), PRIMARY KEY ("id"))''',
  '''CREATE TABLE "limits" ("id" TEXT NOT NULL, "created_at" INTEGER NOT NULL, "updated_at" INTEGER NOT NULL, "deleted_at" INTEGER NULL, "category_id" TEXT NOT NULL REFERENCES categories (id), "period_start" INTEGER NOT NULL, "period_end" INTEGER NOT NULL, "amount" INTEGER NULL, PRIMARY KEY ("id"))''',
  '''CREATE TABLE "period_rules" ("id" TEXT NOT NULL, "created_at" INTEGER NOT NULL, "updated_at" INTEGER NOT NULL, "deleted_at" INTEGER NULL, "effective_from" INTEGER NOT NULL, "mode" TEXT NOT NULL, "payday_day" INTEGER NOT NULL, "shift" TEXT NOT NULL DEFAULT 'none', PRIMARY KEY ("id"))''',
  '''CREATE TABLE "profiles" ("id" TEXT NOT NULL, "created_at" INTEGER NOT NULL, "updated_at" INTEGER NOT NULL, "deleted_at" INTEGER NULL, "payday" INTEGER NOT NULL, "hide_amounts" INTEGER NOT NULL DEFAULT 0, "onboarded_at" INTEGER NULL, "recent_searches" TEXT NOT NULL DEFAULT '', "pockets_intro_seen" INTEGER NOT NULL DEFAULT 0 CHECK ("pockets_intro_seen" IN (0, 1)), PRIMARY KEY ("id"))''',
  '''CREATE TABLE "transactions" ("id" TEXT NOT NULL, "created_at" INTEGER NOT NULL, "updated_at" INTEGER NOT NULL, "deleted_at" INTEGER NULL, "amount" INTEGER NOT NULL, "category_id" TEXT NULL REFERENCES categories (id), "place" TEXT NOT NULL DEFAULT '', "note" TEXT NOT NULL DEFAULT '', "tags" TEXT NOT NULL DEFAULT '', "at" INTEGER NOT NULL, PRIMARY KEY ("id"))''',
  'CREATE INDEX limits_category ON limits (category_id)',
  'CREATE INDEX transactions_at ON transactions (at)',
  'CREATE INDEX transactions_category ON transactions (category_id)',
];

const _v2UuidV4 =
    "lower("
    "hex(randomblob(4)) || '-' || "
    "hex(randomblob(2)) || '-' || "
    "'4' || substr(hex(randomblob(2)), 2) || '-' || "
    "substr('89ab', 1 + (random() & 3), 1) || substr(hex(randomblob(2)), 2) || '-' || "
    "hex(randomblob(6))"
    ")";

/// v2 = v1 + `outbox`, `sync_state`, `outbox_entity_record`, and the 12 sync
/// outbox triggers. Never edit once shipped; copy into v3 on the next bump.
const v2 = [
  ...v1,
  '''CREATE TABLE "outbox" ("seq" INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, "mutation_id" TEXT NOT NULL UNIQUE, "group_id" TEXT NULL, "entity" TEXT NOT NULL, "record_id" TEXT NOT NULL, "fields" TEXT NOT NULL, "created_at" INTEGER NOT NULL)''',
  '''CREATE TABLE "sync_state" ("id" INTEGER NOT NULL DEFAULT 1, "account_id" TEXT NULL, "last_sync_id" INTEGER NOT NULL DEFAULT 0, "applying" INTEGER NOT NULL DEFAULT 0 CHECK ("applying" IN (0, 1)), "current_group" TEXT NULL, CHECK (id = 1), PRIMARY KEY ("id"))''',
  'CREATE INDEX outbox_entity_record ON outbox (entity, record_id)',
  'INSERT OR IGNORE INTO sync_state (id) VALUES (1)',
  '''CREATE TRIGGER outbox_profiles_insert AFTER INSERT ON "profiles" WHEN (SELECT applying FROM sync_state) = 0 BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'profiles', NEW.id, '["id","created_at","updated_at","deleted_at","payday","onboarded_at","pockets_intro_seen"]', CAST(strftime('%s', 'now') AS INTEGER)); END''',
  '''CREATE TRIGGER outbox_profiles_update AFTER UPDATE ON "profiles" WHEN (SELECT applying FROM sync_state) = 0 AND (NEW.id IS NOT OLD.id OR NEW.created_at IS NOT OLD.created_at OR NEW.updated_at IS NOT OLD.updated_at OR NEW.deleted_at IS NOT OLD.deleted_at OR NEW.payday IS NOT OLD.payday OR NEW.onboarded_at IS NOT OLD.onboarded_at OR NEW.pockets_intro_seen IS NOT OLD.pockets_intro_seen) BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'profiles', NEW.id, '[' || substr(CASE WHEN NEW.id IS NOT OLD.id THEN ',"id"' ELSE '' END || CASE WHEN NEW.created_at IS NOT OLD.created_at THEN ',"created_at"' ELSE '' END || CASE WHEN NEW.updated_at IS NOT OLD.updated_at THEN ',"updated_at"' ELSE '' END || CASE WHEN NEW.deleted_at IS NOT OLD.deleted_at THEN ',"deleted_at"' ELSE '' END || CASE WHEN NEW.payday IS NOT OLD.payday THEN ',"payday"' ELSE '' END || CASE WHEN NEW.onboarded_at IS NOT OLD.onboarded_at THEN ',"onboarded_at"' ELSE '' END || CASE WHEN NEW.pockets_intro_seen IS NOT OLD.pockets_intro_seen THEN ',"pockets_intro_seen"' ELSE '' END, 2) || ']', CAST(strftime('%s', 'now') AS INTEGER)); END''',
  '''CREATE TRIGGER outbox_categories_insert AFTER INSERT ON "categories" WHEN (SELECT applying FROM sync_state) = 0 BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'categories', NEW.id, '["id","created_at","updated_at","deleted_at","emoji","name","kind","sort_order","is_payday"]', CAST(strftime('%s', 'now') AS INTEGER)); END''',
  '''CREATE TRIGGER outbox_categories_update AFTER UPDATE ON "categories" WHEN (SELECT applying FROM sync_state) = 0 AND (NEW.id IS NOT OLD.id OR NEW.created_at IS NOT OLD.created_at OR NEW.updated_at IS NOT OLD.updated_at OR NEW.deleted_at IS NOT OLD.deleted_at OR NEW.emoji IS NOT OLD.emoji OR NEW.name IS NOT OLD.name OR NEW.kind IS NOT OLD.kind OR NEW.sort_order IS NOT OLD.sort_order OR NEW.is_payday IS NOT OLD.is_payday) BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'categories', NEW.id, '[' || substr(CASE WHEN NEW.id IS NOT OLD.id THEN ',"id"' ELSE '' END || CASE WHEN NEW.created_at IS NOT OLD.created_at THEN ',"created_at"' ELSE '' END || CASE WHEN NEW.updated_at IS NOT OLD.updated_at THEN ',"updated_at"' ELSE '' END || CASE WHEN NEW.deleted_at IS NOT OLD.deleted_at THEN ',"deleted_at"' ELSE '' END || CASE WHEN NEW.emoji IS NOT OLD.emoji THEN ',"emoji"' ELSE '' END || CASE WHEN NEW.name IS NOT OLD.name THEN ',"name"' ELSE '' END || CASE WHEN NEW.kind IS NOT OLD.kind THEN ',"kind"' ELSE '' END || CASE WHEN NEW.sort_order IS NOT OLD.sort_order THEN ',"sort_order"' ELSE '' END || CASE WHEN NEW.is_payday IS NOT OLD.is_payday THEN ',"is_payday"' ELSE '' END, 2) || ']', CAST(strftime('%s', 'now') AS INTEGER)); END''',
  '''CREATE TRIGGER outbox_transactions_insert AFTER INSERT ON "transactions" WHEN (SELECT applying FROM sync_state) = 0 BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'transactions', NEW.id, '["id","created_at","updated_at","deleted_at","amount","category_id","place","note","tags","at"]', CAST(strftime('%s', 'now') AS INTEGER)); END''',
  '''CREATE TRIGGER outbox_transactions_update AFTER UPDATE ON "transactions" WHEN (SELECT applying FROM sync_state) = 0 AND (NEW.id IS NOT OLD.id OR NEW.created_at IS NOT OLD.created_at OR NEW.updated_at IS NOT OLD.updated_at OR NEW.deleted_at IS NOT OLD.deleted_at OR NEW.amount IS NOT OLD.amount OR NEW.category_id IS NOT OLD.category_id OR NEW.place IS NOT OLD.place OR NEW.note IS NOT OLD.note OR NEW.tags IS NOT OLD.tags OR NEW.at IS NOT OLD.at) BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'transactions', NEW.id, '[' || substr(CASE WHEN NEW.id IS NOT OLD.id THEN ',"id"' ELSE '' END || CASE WHEN NEW.created_at IS NOT OLD.created_at THEN ',"created_at"' ELSE '' END || CASE WHEN NEW.updated_at IS NOT OLD.updated_at THEN ',"updated_at"' ELSE '' END || CASE WHEN NEW.deleted_at IS NOT OLD.deleted_at THEN ',"deleted_at"' ELSE '' END || CASE WHEN NEW.amount IS NOT OLD.amount THEN ',"amount"' ELSE '' END || CASE WHEN NEW.category_id IS NOT OLD.category_id THEN ',"category_id"' ELSE '' END || CASE WHEN NEW.place IS NOT OLD.place THEN ',"place"' ELSE '' END || CASE WHEN NEW.note IS NOT OLD.note THEN ',"note"' ELSE '' END || CASE WHEN NEW.tags IS NOT OLD.tags THEN ',"tags"' ELSE '' END || CASE WHEN NEW.at IS NOT OLD.at THEN ',"at"' ELSE '' END, 2) || ']', CAST(strftime('%s', 'now') AS INTEGER)); END''',
  '''CREATE TRIGGER outbox_budgets_insert AFTER INSERT ON "budgets" WHEN (SELECT applying FROM sync_state) = 0 BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'budgets', NEW.id, '["id","created_at","updated_at","deleted_at","period_start","period_end","amount"]', CAST(strftime('%s', 'now') AS INTEGER)); END''',
  '''CREATE TRIGGER outbox_budgets_update AFTER UPDATE ON "budgets" WHEN (SELECT applying FROM sync_state) = 0 AND (NEW.id IS NOT OLD.id OR NEW.created_at IS NOT OLD.created_at OR NEW.updated_at IS NOT OLD.updated_at OR NEW.deleted_at IS NOT OLD.deleted_at OR NEW.period_start IS NOT OLD.period_start OR NEW.period_end IS NOT OLD.period_end OR NEW.amount IS NOT OLD.amount) BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'budgets', NEW.id, '[' || substr(CASE WHEN NEW.id IS NOT OLD.id THEN ',"id"' ELSE '' END || CASE WHEN NEW.created_at IS NOT OLD.created_at THEN ',"created_at"' ELSE '' END || CASE WHEN NEW.updated_at IS NOT OLD.updated_at THEN ',"updated_at"' ELSE '' END || CASE WHEN NEW.deleted_at IS NOT OLD.deleted_at THEN ',"deleted_at"' ELSE '' END || CASE WHEN NEW.period_start IS NOT OLD.period_start THEN ',"period_start"' ELSE '' END || CASE WHEN NEW.period_end IS NOT OLD.period_end THEN ',"period_end"' ELSE '' END || CASE WHEN NEW.amount IS NOT OLD.amount THEN ',"amount"' ELSE '' END, 2) || ']', CAST(strftime('%s', 'now') AS INTEGER)); END''',
  '''CREATE TRIGGER outbox_limits_insert AFTER INSERT ON "limits" WHEN (SELECT applying FROM sync_state) = 0 BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'limits', NEW.id, '["id","created_at","updated_at","deleted_at","category_id","period_start","period_end","amount"]', CAST(strftime('%s', 'now') AS INTEGER)); END''',
  '''CREATE TRIGGER outbox_limits_update AFTER UPDATE ON "limits" WHEN (SELECT applying FROM sync_state) = 0 AND (NEW.id IS NOT OLD.id OR NEW.created_at IS NOT OLD.created_at OR NEW.updated_at IS NOT OLD.updated_at OR NEW.deleted_at IS NOT OLD.deleted_at OR NEW.category_id IS NOT OLD.category_id OR NEW.period_start IS NOT OLD.period_start OR NEW.period_end IS NOT OLD.period_end OR NEW.amount IS NOT OLD.amount) BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'limits', NEW.id, '[' || substr(CASE WHEN NEW.id IS NOT OLD.id THEN ',"id"' ELSE '' END || CASE WHEN NEW.created_at IS NOT OLD.created_at THEN ',"created_at"' ELSE '' END || CASE WHEN NEW.updated_at IS NOT OLD.updated_at THEN ',"updated_at"' ELSE '' END || CASE WHEN NEW.deleted_at IS NOT OLD.deleted_at THEN ',"deleted_at"' ELSE '' END || CASE WHEN NEW.category_id IS NOT OLD.category_id THEN ',"category_id"' ELSE '' END || CASE WHEN NEW.period_start IS NOT OLD.period_start THEN ',"period_start"' ELSE '' END || CASE WHEN NEW.period_end IS NOT OLD.period_end THEN ',"period_end"' ELSE '' END || CASE WHEN NEW.amount IS NOT OLD.amount THEN ',"amount"' ELSE '' END, 2) || ']', CAST(strftime('%s', 'now') AS INTEGER)); END''',
  '''CREATE TRIGGER outbox_period_rules_insert AFTER INSERT ON "period_rules" WHEN (SELECT applying FROM sync_state) = 0 BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'period_rules', NEW.id, '["id","created_at","updated_at","deleted_at","effective_from","mode","payday_day","shift"]', CAST(strftime('%s', 'now') AS INTEGER)); END''',
  '''CREATE TRIGGER outbox_period_rules_update AFTER UPDATE ON "period_rules" WHEN (SELECT applying FROM sync_state) = 0 AND (NEW.id IS NOT OLD.id OR NEW.created_at IS NOT OLD.created_at OR NEW.updated_at IS NOT OLD.updated_at OR NEW.deleted_at IS NOT OLD.deleted_at OR NEW.effective_from IS NOT OLD.effective_from OR NEW.mode IS NOT OLD.mode OR NEW.payday_day IS NOT OLD.payday_day OR NEW.shift IS NOT OLD.shift) BEGIN INSERT INTO outbox (mutation_id, group_id, entity, record_id, fields, created_at) VALUES ($_v2UuidV4, (SELECT current_group FROM sync_state), 'period_rules', NEW.id, '[' || substr(CASE WHEN NEW.id IS NOT OLD.id THEN ',"id"' ELSE '' END || CASE WHEN NEW.created_at IS NOT OLD.created_at THEN ',"created_at"' ELSE '' END || CASE WHEN NEW.updated_at IS NOT OLD.updated_at THEN ',"updated_at"' ELSE '' END || CASE WHEN NEW.deleted_at IS NOT OLD.deleted_at THEN ',"deleted_at"' ELSE '' END || CASE WHEN NEW.effective_from IS NOT OLD.effective_from THEN ',"effective_from"' ELSE '' END || CASE WHEN NEW.mode IS NOT OLD.mode THEN ',"mode"' ELSE '' END || CASE WHEN NEW.payday_day IS NOT OLD.payday_day THEN ',"payday_day"' ELSE '' END || CASE WHEN NEW.shift IS NOT OLD.shift THEN ',"shift"' ELSE '' END, 2) || ']', CAST(strftime('%s', 'now') AS INTEGER)); END''',
];

AppDatabase _open([void Function(dynamic raw)? setup]) => AppDatabase(
  DatabaseConnection(
    NativeDatabase.memory(setup: setup),
    closeStreamsSynchronously: true,
  ),
  DateTime.now,
  (_, _) async {},
);

/// Columns of every table, index columns, and trigger SQL, to compare a
/// migrated database with a fresh one.
Future<Map<String, List<String>>> _shape(AppDatabase db) async {
  final shape = <String, List<String>>{};
  final entities = await db
      .customSelect(
        "SELECT type, name, sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' "
        'ORDER BY name',
      )
      .get();
  for (final e in entities) {
    final name = e.read<String>('name');
    final type = e.read<String>('type');
    shape['$type:$name'] = switch (type) {
      'table' => [
        for (final c
            in await db.customSelect('PRAGMA table_info("$name")').get())
          [
            c.read<String>('name'),
            c.read<String>('type'),
            c.read<int>('notnull'),
            c.read<String?>('dflt_value'),
            c.read<int>('pk'),
          ].join(' '),
      ],
      'index' => [
        for (final c
            in await db.customSelect('PRAGMA index_info("$name")').get())
          c.read<String>('name'),
      ],
      'trigger' => [
        e.read<String>('sql').replaceAll(RegExp(r'\s+'), ' ').trim(),
      ],
      _ => [],
    };
  }
  for (final cols in shape.values) {
    cols.sort(); // ALTER appends columns; order does not matter to Drift
  }
  return shape;
}

/// An old database holding representative rows across every v1 table.
AppDatabase _old(List<String> schema, int version) => _open((raw) {
  for (final sql in schema) {
    raw.execute(sql);
  }
  raw.execute(
    "INSERT INTO profiles (id, created_at, updated_at, payday, hide_amounts, "
    "onboarded_at, recent_searches, pockets_intro_seen) "
    "VALUES ('p1', 1790000000, 1790000000, 25, 1, 1790000000, 'kopi', 1)",
  );
  raw.execute(
    "INSERT INTO categories (id, created_at, updated_at, emoji, name, kind) "
    "VALUES ('c1', 1790000000, 1790000000, 'x', 'makan', 'expense')",
  );
  raw.execute(
    "INSERT INTO transactions (id, created_at, updated_at, amount, "
    "category_id, place, note, tags, at) VALUES ('t1', 1790000000, 1790000000, "
    "-25000, 'c1', 'warteg', 'makan siang', 'harian', 1790000000)",
  );
  raw.execute(
    "INSERT INTO budgets (id, created_at, updated_at, period_start, "
    "period_end, amount) VALUES ('b1', 1790000000, 1790000000, 1788000000, "
    "1790600000, 5000000)",
  );
  raw.execute(
    "INSERT INTO limits (id, created_at, updated_at, category_id, "
    "period_start, period_end, amount) VALUES ('l1', 1790000000, 1790000000, "
    "'c1', 1788000000, 1790600000, 1500000)",
  );
  raw.execute(
    "INSERT INTO period_rules (id, created_at, updated_at, effective_from, "
    "mode, payday_day, shift) VALUES ('r1', 1790000000, 1790000000, "
    "1788000000, 'payday', 25, 'previousWorkday')",
  );
  raw.execute('PRAGMA user_version = $version');
});

void main() {
  // Add (3, v3) … here with every schema bump.
  for (final (version, schema) in [(1, v1), (2, v2)]) {
    test(
      'v$version → now: same schema as a fresh install, data kept',
      () async {
        final migrated = _old(schema, version);
        final fresh = _open();
        addTearDown(migrated.close);
        addTearDown(fresh.close);

        final profile = await migrated.select(migrated.profiles).getSingle();
        expect(profile.id, 'p1');
        expect(profile.payday, 25);
        expect(profile.hideAmounts, HideAmounts.income);
        expect(profile.recentSearches, 'kopi');
        expect(profile.pocketsIntroSeen, isTrue);

        final cat = await migrated.select(migrated.categories).getSingle();
        expect(
          (cat.id, cat.name, cat.kind),
          ('c1', 'makan', CategoryKind.expense),
        );

        final tx = await migrated.select(migrated.transactions).getSingle();
        expect(
          (tx.id, tx.amount, tx.categoryId, tx.place),
          ('t1', -25000, 'c1', 'warteg'),
        );

        final budget = await migrated.select(migrated.budgets).getSingle();
        expect((budget.id, budget.amount), ('b1', 5000000));

        final limit = await migrated.select(migrated.limits).getSingle();
        expect(
          (limit.id, limit.categoryId, limit.amount),
          ('l1', 'c1', 1500000),
        );

        final rule = await migrated.select(migrated.periodRules).getSingle();
        expect(
          (rule.id, rule.mode, rule.paydayDay, rule.shift),
          ('r1', PeriodMode.payday, 25, PaydayShift.previousWorkday),
        );

        final state = await migrated.select(migrated.syncState).getSingle();
        expect(state.id, 1);
        expect(state.accountId, isNull);
        expect(state.lastSyncId, 0);
        expect(state.applying, isFalse);
        expect(state.currentGroup, isNull);

        expect(await _shape(migrated), await _shape(fresh));

        // Verify triggers created by v1 → v2 fire on subsequent writes.
        if (version == 1) {
          expect(await migrated.select(migrated.outbox).get(), isEmpty);
          await (migrated.update(migrated.transactions)
                ..where((t) => t.id.equals('t1')))
              .write(const TransactionsCompanion(amount: Value(-30000)));
          final entries = await migrated.select(migrated.outbox).get();
          expect(entries, hasLength(1));
          expect(entries.single.entity, 'transactions');
          expect(entries.single.recordId, 't1');
          expect(jsonDecode(entries.single.fields), ['amount']);
        }
      },
    );
  }
}
