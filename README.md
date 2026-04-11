# mysql-schema-diff

Compare two MySQL databases and generate the migration SQL to sync them. Human-readable diff output or machine-readable SQL. CI-ready.

[![Go Version](https://img.shields.io/badge/Go-1.21+-blue)](https://golang.org)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

## Installation

```bash
go install github.com/kasidit-wansudon/mysql-schema-diff/cmd/schema-diff@latest
```

## Quick Start

```bash
# Compare dev → staging
schema-diff \
  --from "dev_user:dev_pass@tcp(localhost:3306)/dev_db" \
  --to   "stg_user:stg_pass@tcp(staging-host:3306)/stg_db"

# Output migration SQL
schema-diff \
  --from "..." --to "..." \
  --format sql \
  --output migration.sql

# CI mode: exit 1 if there are differences
schema-diff --from "..." --to "..." --ci
```

## Output: Human-Readable Diff

```
Schema Diff: dev_db → stg_db
==============================

+ NEW TABLE: products
  CREATE TABLE products (
    id    INT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    name  VARCHAR(255) NOT NULL,
    price DECIMAL(12,2) NOT NULL,
    ...
  )

~ MODIFIED TABLE: users
  + Column: last_login_ip VARCHAR(45) NULL
  + Column: mfa_enabled TINYINT(1) NOT NULL DEFAULT 0
  + Index: idx_email_verified (email, email_verified_at)
  ~ Column: status ENUM: added 'suspended'

~ MODIFIED TABLE: orders
  - Column: notes (DROPPED)
  ~ Column: total DECIMAL(10,2) → DECIMAL(12,2)

- DROPPED TABLE: legacy_sessions (exists in stg, missing in dev)

Summary: 1 new table, 2 modified tables, 1 dropped table, 4 column changes
```

## Output: Migration SQL

```sql
-- mysql-schema-diff generated migration
-- From: dev_db | To: stg_db | Generated: 2026-04-11T10:00:00Z

-- ============================================================
-- NEW TABLE: products
-- ============================================================
CREATE TABLE `products` (
  `id` int unsigned NOT NULL AUTO_INCREMENT,
  `name` varchar(255) NOT NULL,
  `price` decimal(12,2) NOT NULL,
  PRIMARY KEY (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- ============================================================
-- MODIFIED TABLE: users
-- ============================================================
ALTER TABLE `users`
  ADD COLUMN `last_login_ip` varchar(45) NULL AFTER `last_login_at`,
  ADD COLUMN `mfa_enabled` tinyint(1) NOT NULL DEFAULT 0,
  ADD INDEX `idx_email_verified` (`email`, `email_verified_at`),
  MODIFY COLUMN `status` ENUM('active','inactive','suspended') NOT NULL DEFAULT 'active';
```

## CLI Reference

| Flag | Description |
|------|-------------|
| `--from DSN` | Source database DSN |
| `--to DSN` | Target database DSN |
| `--format` | `text` (default) or `sql` |
| `--output FILE` | Write output to file |
| `--ignore-tables` | Comma-separated tables to skip |
| `--dry-run` | Print SQL without executing |
| `--apply` | Apply generated SQL to target DB |
| `--ci` | Exit 1 if any differences found |
| `--no-color` | Disable colored output |

## What It Compares

| Object | Tracked Changes |
|--------|----------------|
| Tables | Added, dropped |
| Columns | Added, dropped, type change, nullable, default, position |
| Indexes | Added, dropped, unique vs non-unique |
| Foreign Keys | Added, dropped |
| ENUMs | Added/removed values |
| Engine | InnoDB vs MyISAM |
| Charset / Collation | Character set changes |

## What It Does NOT Compare

- Stored procedures, functions, triggers (future roadmap)
- Data (rows)
- Users and permissions

## Project Structure

```
mysql-schema-diff/
├── cmd/schema-diff/main.go
├── introspect/
│   └── introspect.go       # Read schema from information_schema
├── diff/
│   ├── diff.go
│   ├── table_diff.go
│   └── column_diff.go
├── generator/
│   ├── text.go             # Human-readable output
│   └── sql.go              # SQL migration output
└── examples/
    └── compare.sh
```

## Related Projects

- [go-db-migrator](https://github.com/kasidit-wansudon/go-db-migrator)
- [oak-cli](https://github.com/kasidit-wansudon/oak-cli) — `oak db diff`

## License

MIT
