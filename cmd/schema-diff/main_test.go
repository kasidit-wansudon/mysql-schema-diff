package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const dev, staging = "../../examples/shop_dev.sql", "../../examples/shop_staging.sql"

func TestExitCodes(t *testing.T) {
	for _, tc := range []struct {
		args string
		code int
	}{
		{"--from " + dev + " --to " + staging, 0},
		{"--from " + dev + " --to " + staging + " --ci", 1},
		{"--from " + dev + " --to " + dev + " --ci", 0},
		{"--from " + dev + " --to " + staging + " --ci --ignore-tables legacy_*,order*,products,users", 0},
		{"--from " + dev, 2},
		{"--from " + dev + " --to missing.sql --ci", 2},
		{"--from " + dev + " --to " + staging + " --format json", 2},
		{"--from " + dev + " --to " + staging + " --ignore-tables [", 2},
		{"--from " + dev + " --to " + staging + " --apply --allow-data-loss", 2}, // a file cannot be migrated
		{"--from " + dev + " --to " + staging + " extra", 2},
		{"--from " + dev + " --to user:pw@tcp(127.0.0.1:1)/", 2},
		{"--nonsense", 2},
		{"--help", 0},
	} {
		if code, _, stderr := schemaDiff(t, strings.Fields(tc.args)...); code != tc.code {
			t.Errorf("%s: exit %d, want %d\n%s", tc.args, code, tc.code, stderr)
		}
	}
}

func TestPasswordIsNeverPrinted(t *testing.T) {
	t.Setenv("SCHEMA_DIFF_FROM", "u:hunter2@tcp(127.0.0.1:1)/db")
	for _, args := range [][]string{
		{"--to", staging},
		{"--help"},
		{"--nonsense"},
		{"--from", "u:hunter2@@tcp(x", "--to", staging},
		{"--from", "u:hunter2@tcp(127.0.0.1:1)/", "--to", staging},
		{"--from", "u:hunter2@tcp(127.0.0.1:1)/db?tls=hunter2", "--to", staging},
	} {
		_, stdout, stderr := schemaDiff(t, args...)
		if strings.Contains(stdout+stderr, "hunter2") {
			t.Errorf("%q leaks the password: %s%s", args, stdout, stderr)
		}
	}
}

// A hostile table name must not get out of the comment it is mentioned in.
func TestNameCannotEscapeAComment(t *testing.T) {
	file := filepath.Join(t.TempDir(), "evil.sql")
	ddl := "CREATE TABLE `x\nDROP DATABASE prod;\n\x1b[2J` (`id` int);\nCREATE TABLE `keep` (`id` int);\n"
	if err := os.WriteFile(file, []byte(ddl), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"sql", "text"} {
		_, out, _ := schemaDiff(t, "--from", dev, "--to", file, "--format", format)
		outside := strings.ReplaceAll(out, "DROP TABLE `x\nDROP DATABASE prod;\n\x1b[2J`", "") // quoted: harmless
		if strings.Contains(outside, "\nDROP DATABASE") || strings.Contains(outside, "\x1b") {
			t.Errorf("%s:\n%q", format, outside)
		}
	}
}

func TestOutputFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "migration.sql")
	code, stdout, _ := schemaDiff(t, "--from", dev, "--to", staging, "--format", "sql", "--output", file)
	text, err := os.ReadFile(file)
	if err != nil || code != 0 || stdout != "" {
		t.Fatalf("exit %d, stdout %q, %v", code, stdout, err)
	}
	// The foreign key goes first and comes back last, around the type change.
	last := -1
	for _, part := range []string{"DROP FOREIGN KEY `fk_item_order`", "CREATE TABLE `products`", "MODIFY COLUMN `id` bigint", "DROP TABLE `legacy_sessions`", "ADD CONSTRAINT `fk_item_order`"} {
		at := strings.Index(string(text), part)
		if at <= last {
			t.Fatalf("%q is missing or too early in\n%s", part, text)
		}
		last = at
	}
}
