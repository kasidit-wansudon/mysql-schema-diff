package main

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/kasidit-wansudon/mysql-schema-diff/introspect"
)

// server connects to MYSQL_TEST_DSN, for example root@tcp(127.0.0.1:3306)/, and
// returns a function that makes empty databases and one that builds their DSN.
func server(t *testing.T) (*sql.DB, func(name string, ddl ...string) string) {
	t.Helper()
	return serverAt(t, "MYSQL_TEST_DSN")
}

func serverAt(t *testing.T, variable string) (*sql.DB, func(name string, ddl ...string) string) {
	t.Helper()
	dsn := os.Getenv(variable)
	if dsn == "" {
		t.Skip(variable + " is not set")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, func(name string, ddl ...string) string {
		t.Helper()
		name = "schema_diff_test_" + name
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		for _, q := range append([]string{"DROP DATABASE IF EXISTS " + name, "CREATE DATABASE " + name, "USE " + name}, ddl...) {
			if _, err := conn.ExecContext(t.Context(), q); err != nil {
				t.Fatalf("%v\n%s", err, q)
			}
		}
		t.Cleanup(func() { db.ExecContext(context.Background(), "DROP DATABASE "+name) })
		c := cfg.Clone()
		c.DBName = name
		return c.FormatDSN()
	}
}

func schemaDiff(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	code = run(t.Context(), args, &out, &errs)
	return code, out.String(), errs.String()
}

// Before 8.4 this changes nothing, and nothing needs to change.
const allowLooseKeys = "SET @x = 1 /*!80400 , SESSION restrict_fk_on_non_standard_key = OFF */"

const unusual = "CREATE TABLE `odd``na;me` (`a``,(` int DEFAULT '5' COMMENT 'q\\\\''r\\n;', e enum('a','it''s','x)') INVISIBLE, d datetime(3) DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3), " +
	"j json DEFAULT (json_object('a;',1)), b bit(3) DEFAULT b'101', bi binary(3) DEFAULT 'ab', p point NOT NULL SRID 4326, z int(5) zerofill, v varchar(10) DEFAULT 'it''s\\\\n', ts timestamp NULL, ts2 timestamp NOT NULL, " +
	"KEY fn ((lower(v))), SPATIAL KEY sp (p), UNIQUE KEY u (v(3) DESC) COMMENT 'c' INVISIBLE, FULLTEXT KEY ft (v), CONSTRAINT ch CHECK (`a``,(` <> 5 AND v <> 'it''s') NOT ENFORCED)"

// TestApplyConverges takes pairs of schemas, each pair picked for one way MySQL
// refuses a naive migration, and checks that nothing is left after --apply.
func TestApplyConverges(t *testing.T) {
	_, database := server(t)
	parent := "CREATE TABLE parent (id %s NOT NULL PRIMARY KEY, code varchar(20) %s, KEY k_code (code))"
	child := "CREATE TABLE child (id int PRIMARY KEY, parent_id %s, KEY fk_p (parent_id), CONSTRAINT fk_p FOREIGN KEY (parent_id) REFERENCES parent (id) ON DELETE %s)"
	for name, tc := range map[string]struct{ from, to []string }{
		"both ends of a foreign key change type": {
			[]string{fmt.Sprintf(parent, "bigint", ""), fmt.Sprintf(child, "bigint", "CASCADE")},
			[]string{fmt.Sprintf(parent, "int", ""), fmt.Sprintf(child, "int", "CASCADE")},
		},
		"foreign key turns the column not null": {
			[]string{fmt.Sprintf(parent, "int", ""), fmt.Sprintf(child, "int NOT NULL", "RESTRICT")},
			[]string{fmt.Sprintf(parent, "int", ""), fmt.Sprintf(child, "int", "SET NULL")},
		},
		"foreign key stays while its column turns not null": {
			[]string{fmt.Sprintf(parent, "int", ""), fmt.Sprintf(child, "int NOT NULL", "CASCADE")},
			[]string{fmt.Sprintf(parent, "int", ""), fmt.Sprintf(child, "int", "CASCADE")},
		},
		"only the parent of a text key changes": {
			[]string{"CREATE TABLE p (code varchar(30) PRIMARY KEY, Id2 int, UNIQUE KEY k (Id2))", "CREATE TABLE c (code varchar(20), id2 int, CONSTRAINT f1 FOREIGN KEY (code) REFERENCES p (code), CONSTRAINT f2 FOREIGN KEY (id2) REFERENCES p (Id2))"},
			[]string{"CREATE TABLE p (code varchar(90) PRIMARY KEY, id2 int, UNIQUE KEY k (id2))", "CREATE TABLE c (code varchar(20), id2 int, CONSTRAINT f1 FOREIGN KEY (code) REFERENCES p (code), CONSTRAINT f2 FOREIGN KEY (id2) REFERENCES p (id2))"},
		},
		"text keys: one child gets shorter, one pair changes its collation": {
			[]string{"CREATE TABLE p (code varchar(30) PRIMARY KEY)", "CREATE TABLE c (code varchar(20), CONSTRAINT f1 FOREIGN KEY (code) REFERENCES p (code))",
				"CREATE TABLE q (code varchar(30) COLLATE utf8mb4_bin PRIMARY KEY)", "CREATE TABLE d (code varchar(30) COLLATE utf8mb4_bin, CONSTRAINT f2 FOREIGN KEY (code) REFERENCES q (code))"},
			[]string{"CREATE TABLE p (code varchar(30) PRIMARY KEY)", "CREATE TABLE c (code varchar(90), CONSTRAINT f1 FOREIGN KEY (code) REFERENCES p (code))",
				"CREATE TABLE q (code varchar(30) PRIMARY KEY)", "CREATE TABLE d (code varchar(30), CONSTRAINT f2 FOREIGN KEY (code) REFERENCES q (code))"},
		},
		"foreign keys to columns without a unique key, one new and one whose type changes": {
			[]string{allowLooseKeys, "CREATE TABLE p (id int PRIMARY KEY, a bigint, b int, KEY (a), UNIQUE KEY (b, id))",
				"CREATE TABLE c (a bigint, b int, CONSTRAINT f1 FOREIGN KEY (a) REFERENCES p (a), CONSTRAINT f2 FOREIGN KEY (b) REFERENCES p (b))"},
			[]string{allowLooseKeys, "CREATE TABLE p (id int PRIMARY KEY, a int, b int, KEY (a), UNIQUE KEY (b, id))",
				"CREATE TABLE c (a int, b int, KEY (b), CONSTRAINT f1 FOREIGN KEY (a) REFERENCES p (a))"},
		},
		"new tables that refer to each other": {
			[]string{"CREATE TABLE a (id int PRIMARY KEY, b_id int, KEY(b_id))", "CREATE TABLE b (id int PRIMARY KEY, a_id int, KEY(a_id), CONSTRAINT b_a FOREIGN KEY (a_id) REFERENCES a(id))",
				"ALTER TABLE a ADD CONSTRAINT a_b FOREIGN KEY (b_id) REFERENCES b(id)"},
			nil,
		},
		"dropped tables that refer to each other": {
			nil,
			[]string{"CREATE TABLE a (id int PRIMARY KEY, b_id int, KEY(b_id))", "CREATE TABLE b (id int PRIMARY KEY, a_id int, KEY(a_id), CONSTRAINT b_a FOREIGN KEY (a_id) REFERENCES a(id))",
				"ALTER TABLE a ADD CONSTRAINT a_b FOREIGN KEY (b_id) REFERENCES b(id)"},
		},
		"check moves to another table and its column goes": {
			[]string{"CREATE TABLE a (x int, CONSTRAINT positive CHECK (x > 0))", "CREATE TABLE b (y int)", "CREATE TABLE d (y int, CONSTRAINT old CHECK (y > 1))"},
			[]string{"CREATE TABLE a (x int)", "CREATE TABLE b (y int, z int, CONSTRAINT positive CHECK (z > 0))", "CREATE TABLE c (z int, CONSTRAINT old CHECK (z > 0))"},
		},
		"auto_increment and primary key move": {
			[]string{"CREATE TABLE a (new_id bigint AUTO_INCREMENT PRIMARY KEY, name int)"},
			[]string{"CREATE TABLE a (id int AUTO_INCREMENT PRIMARY KEY, name int)"},
		},
		"default charset changes, one column keeps the old one": {
			[]string{"CREATE TABLE a (x varchar(9), y varchar(9) CHARACTER SET latin1, n int) CHARSET utf8mb4 COLLATE utf8mb4_unicode_ci", "CREATE TABLE b (x varchar(9)) CHARSET latin1"},
			[]string{"CREATE TABLE a (x varchar(9), y varchar(9)) CHARSET latin1", "CREATE TABLE b (x varchar(9)) CHARSET utf8mb4"},
		},
		"virtual becomes stored, plain and back, under an index": {
			[]string{"CREATE TABLE a (n int, v int AS (n+1) STORED, w int, x int AS (n+2) VIRTUAL, KEY nv (n,v), KEY wx (w,x))"},
			[]string{"CREATE TABLE a (n int, v int AS (n+1) VIRTUAL, w int AS (n+3) VIRTUAL, x int, KEY nv (n,v), KEY wx (w,x))"},
		},
		"columns in reverse order, one renamed by case": {
			[]string{"CREATE TABLE a (d int, c int, `B` int, a int, KEY kb (`B`))"},
			[]string{"CREATE TABLE a (a int, b int, c int, d int, KEY kb (b))"},
		},
		"options come and go": {
			[]string{"CREATE TABLE a (x int) COMMENT='it''s' ENGINE=InnoDB", "CREATE TABLE b (x int) ENGINE=InnoDB"},
			[]string{"CREATE TABLE a (x int) ENGINE=MyISAM", "CREATE TABLE b (x int) COMMENT='old' ROW_FORMAT=DYNAMIC STATS_PERSISTENT=1"},
		},
		"indexes that differ only in what MySQL does not see": {
			[]string{"CREATE TABLE a (x int, y int, z int, t text, KEY kx (x) INVISIBLE, KEY ky (y), KEY kz (z) COMMENT 'c' INVISIBLE, FULLTEXT KEY ft (t) WITH PARSER ngram, FULLTEXT KEY fx (t) INVISIBLE)"},
			[]string{"CREATE TABLE a (x int, y int, z int, t text, KEY kx (x), KEY ky (y) INVISIBLE, KEY kz (z), FULLTEXT KEY ft (t), FULLTEXT KEY fx (t))"},
		},
		"two new full-text indexes": {
			[]string{"CREATE TABLE a (s text, t text, FULLTEXT KEY fs (s), FULLTEXT KEY ft (t))"},
			[]string{"CREATE TABLE a (s text, t text, FULLTEXT KEY st (s, t))"},
		},
		"everything unusual at once": {
			[]string{unusual},
			[]string{"CREATE TABLE `odd``na;me` (`a``,(` int)"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			from, to := database("from", tc.from...), database("to", tc.to...)
			code, _, stderr := schemaDiff(t, "--from", from, "--to", to, "--apply", "--allow-data-loss")
			if code != 0 {
				t.Fatalf("exit %d\n%s", code, stderr)
			}
			if code, out, _ := schemaDiff(t, "--from", from, "--to", to, "--ci"); code != 0 {
				t.Fatalf("still different:\n%s", out)
			}
		})
	}
}

// TestRandomSchemasConverge migrates between generated schemas and compares what
// information_schema says about both, so it does not rely on this tool's own comparison.
func TestRandomSchemasConverge(t *testing.T) {
	db, database := server(t)
	for seed := range uint64(40) {
		r := rand.New(rand.NewPCG(seed, 7))
		a, b := randomSchema(r), randomSchema(r)
		from, to := database("from", a...), database("to", b...)
		_, plan, _ := schemaDiff(t, "--from", from, "--to", to, "--format", "sql")
		code, _, stderr := schemaDiff(t, "--from", from, "--to", to, "--apply", "--allow-data-loss")
		if code != 0 {
			t.Fatalf("seed %d: exit %d\n%s\nplan:\n%s", seed, code, stderr, plan)
		}
		if want, have := catalogue(t, db, "from"), catalogue(t, db, "to"); want != have {
			t.Fatalf("seed %d: want\n%s\nhave\n%s\nplan:\n%s", seed, want, have, plan)
		}
	}
}

// TestTwoServers migrates from one server to another, which may be of another
// version, and in the other direction.
func TestTwoServers(t *testing.T) {
	db1, database1 := serverAt(t, "MYSQL_TEST_DSN")
	db2, database2 := serverAt(t, "MYSQL_TEST_DSN_2")
	for seed := range uint64(40) {
		r := rand.New(rand.NewPCG(seed, 11))
		a, b := randomSchema(r), randomSchema(r)
		a, b = append(a, unusual), append(b, "CREATE TABLE `odd``na;me` (`a``,(` int)")
		from, to, fromDB, toDB := database1("from", a...), database2("to", b...), db1, db2
		if seed%2 == 1 {
			from, to, fromDB, toDB = database2("from", a...), database1("to", b...), db2, db1
		}
		if code, _, stderr := schemaDiff(t, "--from", from, "--to", to, "--apply", "--allow-data-loss"); code != 0 {
			t.Fatalf("seed %d: exit %d\n%s", seed, code, stderr)
		}
		if want, have := catalogue(t, fromDB, "from"), catalogue(t, toDB, "to"); want != have {
			t.Fatalf("seed %d: want\n%s\nhave\n%s", seed, want, have)
		}
	}
}

// catalogue describes a database by what information_schema says about it.
func catalogue(t *testing.T, db *sql.DB, side string) string {
	t.Helper()
	var out strings.Builder
	for _, q := range []string{
		`SELECT table_name, engine, table_collation, table_comment FROM tables WHERE table_schema = ? ORDER BY 1`,
		`SELECT table_name, ordinal_position, column_name, column_type, collation_name, is_nullable, column_default, extra, generation_expression, column_comment
		   FROM columns WHERE table_schema = ? ORDER BY 1, 2`,
		`SELECT table_name, index_name, seq_in_index, non_unique, column_name, sub_part, collation, index_type, is_visible FROM statistics WHERE table_schema = ? ORDER BY 1, 2, 3`,
		`SELECT table_name, constraint_name, referenced_table_name, IF(delete_rule = 'RESTRICT', 'NO ACTION', delete_rule) FROM referential_constraints WHERE constraint_schema = ? ORDER BY 1, 2`,
		`SELECT constraint_name, check_clause FROM check_constraints WHERE constraint_schema = ? ORDER BY 1`,
	} {
		q = strings.Replace(q, "FROM ", "FROM information_schema.", 1)
		rows, err := db.Query(q, "schema_diff_test_"+side)
		if err != nil {
			t.Fatal(err)
		}
		names, _ := rows.Columns()
		for rows.Next() {
			values, dest := make([]sql.NullString, len(names)), make([]any, len(names))
			for i := range values {
				dest[i] = &values[i]
			}
			if err := rows.Scan(dest...); err != nil {
				t.Fatal(err)
			}
			for _, v := range values {
				fmt.Fprintf(&out, "%q ", v.String)
			}
			out.WriteString("\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	return out.String()
}

func randomSchema(r *rand.Rand) []string {
	types := []string{"int", "bigint NOT NULL", "varchar(20)", "varchar(30) COLLATE utf8mb4_bin", "varchar(9) CHARACTER SET latin1 NOT NULL DEFAULT 'x'",
		"decimal(8,2) DEFAULT '1.50'", "enum('a','b')", "enum('b','c','a') NOT NULL", "datetime DEFAULT CURRENT_TIMESTAMP", "text", "int unsigned COMMENT 'n;,('"}
	tables := []string{"t0", "t1", "t2", "t3"}
	r.Shuffle(len(tables), func(i, j int) { tables[i], tables[j] = tables[j], tables[i] })
	tables = tables[:1+r.IntN(4)]
	idType := []string{"int", "bigint", "int unsigned"}[r.IntN(3)]
	var ddl, links []string
	for n, table := range tables {
		lines := []string{"id " + idType + " NOT NULL", "ref " + idType}
		var indexable []string
		for _, col := range []string{"a", "b", "c", "d", "e", "f"} {
			if r.IntN(3) == 0 {
				continue
			}
			typ := types[r.IntN(len(types))]
			lines = append(lines, col+" "+typ)
			if typ != "text" {
				indexable = append(indexable, col)
			}
		}
		if r.IntN(2) == 0 {
			lines = append(lines, "g bigint AS (id + "+fmt.Sprint(r.IntN(2))+") "+[]string{"VIRTUAL", "STORED"}[r.IntN(2)])
			indexable = append(indexable, "g")
		}
		r.Shuffle(len(lines), func(i, j int) { lines[i], lines[j] = lines[j], lines[i] })
		lines = append(lines, "PRIMARY KEY (id)", "KEY k_ref (ref)")
		for i := range r.IntN(3) {
			if len(indexable) > 1 {
				r.Shuffle(len(indexable), func(i, j int) { indexable[i], indexable[j] = indexable[j], indexable[i] })
				lines = append(lines, fmt.Sprintf("%s k%d (%s)%s", []string{"KEY", "UNIQUE KEY"}[r.IntN(2)], i, strings.Join(indexable[:1+r.IntN(2)], ","), []string{"", " INVISIBLE"}[r.IntN(2)]))
			}
		}
		if r.IntN(2) == 0 {
			lines = append(lines, fmt.Sprintf("CONSTRAINT chk%d CHECK (id > %d)", n, r.IntN(2)))
		}
		ddl = append(ddl, "CREATE TABLE "+table+" ("+strings.Join(lines, ", ")+") DEFAULT CHARSET="+
			[]string{"utf8mb4", "latin1", "utf8mb4 COLLATE utf8mb4_unicode_ci"}[r.IntN(3)])
		if r.IntN(2) == 0 {
			links = append(links, fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT fk%d FOREIGN KEY (ref) REFERENCES %s (id) ON DELETE %s",
				table, n, tables[r.IntN(len(tables))], []string{"CASCADE", "SET NULL", "RESTRICT"}[r.IntN(3)]))
		}
	}
	return append(ddl, links...)
}

func TestRowsSurvive(t *testing.T) {
	db, database := server(t)
	from := database("from", "CREATE TABLE a (name varchar(50), id bigint AUTO_INCREMENT PRIMARY KEY, s enum('new','x','y'))")
	to := database("to", "CREATE TABLE a (id int AUTO_INCREMENT PRIMARY KEY, name varchar(20) CHARACTER SET latin1, s enum('x','y'))",
		"SET sql_mode = 'NO_AUTO_VALUE_ON_ZERO'", "INSERT INTO a VALUES (0, 'Zoë', 'y'), (7, NULL, 'x')", "ALTER TABLE a MODIFY id int")
	if code, _, stderr := schemaDiff(t, "--from", from, "--to", to, "--apply"); code != 0 {
		t.Fatal(stderr)
	}
	var got string
	if err := db.QueryRow("SELECT GROUP_CONCAT(CONCAT_WS('|', id, name, s) ORDER BY id) FROM schema_diff_test_to.a").Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "0|Zoë|y,7|x" {
		t.Errorf("rows after the migration: %s", got)
	}
}

func TestApplyStopsBeforeDataIsLost(t *testing.T) {
	db, database := server(t)
	from := database("from", "CREATE TABLE a (id int)", "CREATE TABLE added (id int)")
	to := database("to", "CREATE TABLE a (id int, old int)", "INSERT INTO a VALUES (1, 2)")
	count := func(q string) (n int) {
		if err := db.QueryRow(q).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	code, _, stderr := schemaDiff(t, "--from", from, "--to", to, "--apply")
	if code != 2 || !strings.Contains(stderr, "drops column old") {
		t.Errorf("exit %d: %s", code, stderr)
	}
	if code, out, _ := schemaDiff(t, "--from", from, "--to", to, "--apply", "--dry-run", "--allow-data-loss"); code != 0 || !strings.Contains(out, "DROP COLUMN `old`") {
		t.Errorf("dry run: exit %d\n%s", code, out)
	}
	if count("SELECT old FROM schema_diff_test_to.a") != 2 || count("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'schema_diff_test_to'") != 1 {
		t.Error("the refused run changed something")
	}
}

// Values that do not fit make MySQL fail, and a second run finishes the job.
func TestFailureIsReportedAndCanBeRepeated(t *testing.T) {
	db, database := server(t)
	from := database("from", "CREATE TABLE a (id int)", "CREATE TABLE b (name varchar(3))")
	to := database("to", "CREATE TABLE b (name varchar(9))", "INSERT INTO b VALUES ('too long')")
	args := []string{"--from", from, "--to", to, "--apply", "--allow-data-loss"}
	code, _, stderr := schemaDiff(t, args...)
	if code != 2 || !strings.Contains(stderr, "statement 2 of 2 failed, the 1 before it are in effect") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if _, err := db.Exec("UPDATE schema_diff_test_to.b SET name = 'ok'"); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := schemaDiff(t, args...); code != 0 {
		t.Errorf("second run: exit %d: %s", code, stderr)
	}
}

// ANSI_QUOTES makes SHOW CREATE TABLE print "id" instead of `id`.
func TestServerModeDoesNotMatter(t *testing.T) {
	_, database := server(t)
	dsn := database("from", "CREATE TABLE a (id int COMMENT 'x')")
	ansi := dsn + "?sql_mode=%27ANSI_QUOTES%27"
	if code, out, stderr := schemaDiff(t, "--from", dsn, "--to", ansi, "--ci"); code != 0 {
		t.Errorf("exit %d: %s%s", code, out, stderr)
	}
}

// The server goes on with a statement whose client has left, so the message must
// not say that it had no effect, and nobody else may start before it is done.
func TestInterruptedApply(t *testing.T) {
	db, database := server(t)
	from, to := database("from", "CREATE TABLE a (id int, b int)"), database("to", "CREATE TABLE a (id int)")
	reader, err := db.BeginTx(t.Context(), nil) // its lock makes the ALTER TABLE wait
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback()
	if _, err := reader.Exec("SELECT * FROM schema_diff_test_to.a"); err != nil {
		t.Fatal(err)
	}
	ctx, interrupt := context.WithTimeout(t.Context(), time.Second)
	defer interrupt()
	var out, errs bytes.Buffer
	if code := run(ctx, []string{"--from", from, "--to", to, "--apply"}, &out, &errs); code != 2 || !strings.Contains(errs.String(), "the server may still finish it") {
		t.Errorf("exit %d: %s", code, errs.String())
	}
	if code, _, stderr := schemaDiff(t, "--from", from, "--to", to, "--apply"); code != 2 || !strings.Contains(stderr, "another schema-diff") {
		t.Errorf("a second run while the first statement waits: exit %d: %s", code, stderr)
	}
}

func TestWhatIsNotMigratedIsAnError(t *testing.T) {
	_, database := server(t)
	from := database("from", "CREATE TABLE a (id int PRIMARY KEY) PARTITION BY HASH (id) PARTITIONS 2")
	to := database("to", "CREATE TABLE a (id int PRIMARY KEY)")
	if code, _, stderr := schemaDiff(t, "--from", from, "--to", to, "--apply"); code != 2 || !strings.Contains(stderr, "partitioning differs") {
		t.Errorf("exit %d: %s", code, stderr)
	}
}

func TestSecondApplyIsLockedOut(t *testing.T) {
	_, database := server(t)
	from, to := database("from", "CREATE TABLE a (id int)"), database("to")
	src, err := introspect.Open(t.Context(), to)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock(t.Context(), src); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := schemaDiff(t, "--from", from, "--to", to, "--apply"); code != 2 || !strings.Contains(stderr, "another schema-diff") {
		t.Errorf("exit %d: %s", code, stderr)
	}
	src.Close()
	if code, _, stderr := schemaDiff(t, "--from", from, "--to", to, "--apply"); code != 0 {
		t.Errorf("after the lock is gone: exit %d: %s", code, stderr)
	}
}
