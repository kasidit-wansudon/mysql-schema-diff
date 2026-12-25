# mysql-schema-diff

`schema-diff` compares the structure of two MySQL databases and writes the SQL that makes the second one equal to the first. It can also run that SQL, and it can fail a CI job when two schemas drift apart.

Each side is either a live database or a `mysqldump --no-data` file, so a schema kept in git can be checked against production without a second server.

## Install

Needs Go 1.25 or newer.

```bash
go install github.com/kasidit-wansudon/mysql-schema-diff/cmd/schema-diff@latest
```

## Quick start

From a clone, with no MySQL at hand:

```bash
./examples/compare.sh
```

```
Schema Diff: shop_dev.sql → shop_staging.sql
============================================
...
~ MODIFIED TABLE: order_items
  ~ Column: order_id INT UNSIGNED → BIGINT UNSIGNED
  + Column: product_id int unsigned NOT NULL
  - Column: sku (DROPPED)
  ~ Index: PRIMARY (order_id, sku) → PRIMARY (order_id, product_id)
  + Index: fk_item_product (product_id)
  + Foreign key: fk_item_product (product_id) → products (id)

~ MODIFIED TABLE: orders
  ~ Column: id INT UNSIGNED → BIGINT UNSIGNED
  ~ Column: total DECIMAL(10,2) → DECIMAL(12,2)
  - Column: notes (DROPPED)

~ MODIFIED TABLE: users
  + Column: last_login_ip varchar(45) NULL
  + Column: mfa_enabled tinyint(1) NOT NULL DEFAULT '0'
  ~ Column: status ENUM: added 'suspended'
  + Index: idx_email_verified (email, email_verified_at)

- DROPPED TABLE: legacy_sessions (exists in shop_staging.sql, missing in shop_dev.sql)

Summary: 1 new table, 3 modified tables, 1 dropped table, 9 column changes
  ! Data loss: drops table `legacy_sessions`
  ! Data loss: table `order_items`: drops column sku
  ! Data loss: table `orders`: drops column notes
```

Against real servers (`--from` is the wanted state, `--to` is what gets changed):

```bash
export SCHEMA_DIFF_FROM='dev:secret@tcp(localhost:3306)/dev_db'
export SCHEMA_DIFF_TO='stg:secret@tcp(staging-host:3306)/stg_db'

schema-diff                                      # read the difference
schema-diff --format sql --output migration.sql  # write the migration
schema-diff --apply                              # or run it right away
schema-diff --ci                                 # exit 1 if anything differs
```

`--from` and `--to` take the same values as flags. The variables keep the passwords out of the process list.

| Flag | |
|---|---|
| `--from`, `--to` | DSN `user:pass@tcp(host:3306)/db`, or the path of a `.sql` file |
| `--format` | `text` (default) or `sql` |
| `--output FILE` | write to a file |
| `--ignore-tables a,tmp_*` | tables to leave out on both sides |
| `--apply` | run the SQL against `--to` |
| `--allow-data-loss` | let `--apply` drop tables and columns or narrow types |
| `--dry-run` | print the SQL, change nothing, even with `--apply` |
| `--ci` | exit with 1 if there are differences |
| `--no-color` | plain text (also `NO_COLOR`) |

Exit codes: 0 fine, 1 differences (only with `--ci`), 2 error.

## Why the SQL is in that order

A list of differences is the easy half. MySQL refuses many of them when they are run one by one:

- The type of a column cannot change while a foreign key uses it, at either end. Such keys are dropped first and added again last, even when the key itself is the same on both sides.
- A column cannot go while a check constraint mentions it, and check names are unique per database, so old checks leave before new ones arrive.
- Tables may refer to each other in a circle. New tables are created without foreign keys, dropped ones lose theirs first.
- A `VIRTUAL` column cannot become `STORED` or plain. It is dropped and added within one `ALTER TABLE`.
- A new default character set does not touch existing columns. Columns are compared by the collation they really have.
- MySQL 8.4 and newer keep an old foreign key that points to columns without a unique key, but refuse to add one. The migration switches that check off for its own session, so such a key can be dropped and come back.
- InnoDB builds one full-text index at a time, so each gets its own statement. An index that only turns visible or invisible needs `ALTER INDEX`: MySQL silently ignores dropping and adding it.

All other changes to a table are one `ALTER TABLE`. When columns were reordered, only the fewest that have to move are moved.

Definitions come from `SHOW CREATE TABLE`, so expression defaults, prefix and functional indexes, invisible columns and SRIDs are kept. Things that differ only between server versions are not reported: `int(11)` and `int`, `utf8` and `utf8mb3`, `RESTRICT` and `NO ACTION`.

## What `--apply` guards against

- It stops before the first statement if the migration would drop a table or a column that stores data, make a computed column a plain one without its values, or change a type to one that is not known to hold every old value. MySQL rounds a `DECIMAL` and cuts the time off a `DATETIME` without an error. `--allow-data-loss` switches this off.
- It runs in strict mode: a value that does not fit is an error instead of being cut.
- A lock on the target database keeps a second `--apply` out.
- Afterwards both schemas are read again. Any difference left is an error.

MySQL commits every DDL statement by itself, so there is no rollback. If one fails, the message says which ones are in effect; fix the cause and run the command again, it only does what is left.

## Limits

- Not compared: views, triggers, procedures, events, users, rows.
- Partitioning is part of new tables. On existing tables a difference is reported but not migrated.
- A renamed table or column looks like one dropped and one added. Look at the output before you allow data loss.
- `.sql` files must come from `mysqldump` (or `SHOW CREATE TABLE`). Hand-written DDL is rejected; load it into a server and compare with that.
- The SRID of a column with a spatial index cannot be changed; drop the index first.
- Run against real servers of MySQL 8.4.13 and 9.6.0: all tests, migrations from one version to the other in both directions, and the commands above on 8.4 with the two schemas from `examples/`. For 5.7 and 8.0 there are only parser tests on their output; no such server was run. MariaDB prints several things differently and is not supported.
- `ALTER TABLE` can lock or rebuild large tables. This tool does not do online schema changes.

## Tests

```bash
go test ./...

# also against a server; creates and drops databases named schema_diff_test_*
MYSQL_TEST_DSN='root@tcp(127.0.0.1:3306)/' go test ./...

# with a second server, for example of another version, also from one to the other
MYSQL_TEST_DSN='root@tcp(127.0.0.1:3306)/' MYSQL_TEST_DSN_2='root@tcp(127.0.0.1:3307)/' go test ./...
```

The server tests migrate between pairs of schemas chosen for the refusals above and between randomly generated ones, then compare what `information_schema` says about both.

## License

MIT
