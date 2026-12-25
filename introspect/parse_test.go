package introspect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parse(t *testing.T, ddl string) *Table {
	t.Helper()
	table, err := ParseCreateTable(ddl)
	if err != nil {
		t.Fatal(err)
	}
	return table
}

// Printed by MySQL 9.6 for a table made to be hard to read.
const odd = "CREATE TABLE `odd``na;me` (\n" +
	"  `a``,(` int DEFAULT '5' COMMENT 'q\\\\''r\\n;',\n" +
	"  `e` enum('a','it''s','x)') COLLATE utf8mb4_unicode_ci DEFAULT NULL /*!80023 INVISIBLE */,\n" +
	"  `d` datetime(3) DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),\n" +
	"  `j` json DEFAULT (json_object(_latin1'a;',1)),\n" +
	"  `b` bit(3) DEFAULT b'101',\n" +
	"  `z` int(5) unsigned zerofill DEFAULT NULL,\n" +
	"  `l` varchar(3) CHARACTER SET latin1 DEFAULT NULL,\n" +
	"  `g` int GENERATED ALWAYS AS ((`z` + 1)) STORED,\n" +
	"  PRIMARY KEY (`z`),\n" +
	"  KEY `functional` ((lower(`l`))),\n" +
	"  UNIQUE KEY `k,(` (`l`(3) DESC) COMMENT 'c' /*!80000 INVISIBLE */,\n" +
	"  CONSTRAINT `fk` FOREIGN KEY (`z`,`g`) REFERENCES `other`.`t` (`x`,`y`) ON DELETE SET NULL ON UPDATE CASCADE,\n" +
	"  CONSTRAINT `ch` CHECK ((`l` <> _utf8mb4'it\\'s')) /*!80016 NOT ENFORCED */\n" +
	") ENGINE=InnoDB AUTO_INCREMENT=42 DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci ROW_FORMAT=DYNAMIC COMMENT='x''y; z'\n" +
	"/*!50100 PARTITION BY RANGE (`z`)\n(PARTITION p0 VALUES LESS THAN (10) ENGINE = InnoDB) */"

func TestParseKeepsEveryPart(t *testing.T) {
	table := parse(t, odd)
	if table.Name != "odd`na;me" || len(table.Columns) != 8 || len(table.Indexes) != 3 || len(table.ForeignKeys) != 1 || len(table.Checks) != 1 {
		t.Fatalf("parsed %q with %d columns, %d indexes, %d foreign keys, %d checks", table.Name,
			len(table.Columns), len(table.Indexes), len(table.ForeignKeys), len(table.Checks))
	}
	want := []string{
		"int NULL DEFAULT '5' COMMENT 'q\\\\''r\\n;'",
		"enum('a','it''s','x)') NULL /*!80023 INVISIBLE */",
		"datetime(3) NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3)",
		"json NULL DEFAULT (json_object(_latin1'a;',1))",
		"bit(3) NULL DEFAULT b'101'",
		"int(5) unsigned zerofill NULL",
		"varchar(3) CHARACTER SET latin1 COLLATE latin1_swedish_ci NULL",
		"int GENERATED ALWAYS AS ((`z` + 1)) STORED",
	}
	for i, c := range table.Columns {
		if got := c.Definition(table.Collation); got != want[i] {
			t.Errorf("column %s\n got %s\nwant %s", c.Name, got, want[i])
		}
	}
	if got := table.Indexes[2].Definition(); got != "UNIQUE KEY `k,(` (`l`(3) DESC) COMMENT 'c' /*!80000 INVISIBLE */" {
		t.Error(got)
	}
	if got := table.ForeignKeys[0].Definition(); got != "CONSTRAINT `fk` FOREIGN KEY (`z`,`g`) REFERENCES `other`.`t` (`x`,`y`) ON DELETE SET NULL ON UPDATE CASCADE" {
		t.Error(got)
	}
	create := table.Create()
	if strings.Contains(create, "AUTO_INCREMENT=42") || strings.Contains(create, "FOREIGN KEY") {
		t.Errorf("Create must leave out the counter and foreign keys:\n%s", create)
	}
	if !strings.HasSuffix(create, "ENGINE = InnoDB) */") || !strings.Contains(create, "COMMENT='x''y; z'") {
		t.Errorf("Create lost table options:\n%s", create)
	}
}

// The same table looks different in 5.7 and 8.x. That must not become a diff.
func TestVersionsOfMySQLAgree(t *testing.T) {
	old := parse(t, "CREATE TABLE `t` (`a` int(11) unsigned NOT NULL, `b` tinyint(1), `y` year(4), `s` varchar(9) COLLATE utf8_bin, `u` text) ENGINE=InnoDB DEFAULT CHARSET=utf8")
	now := parse(t, "CREATE TABLE `t` (`a` int unsigned NOT NULL, `b` tinyint(1), `y` year, `s` varchar(9) CHARACTER SET utf8mb3 COLLATE utf8mb3_bin, `u` text) ENGINE=InnoDB DEFAULT CHARSET=utf8mb3")
	if old.Create() != now.Create() {
		t.Errorf("\n%s\n%s", old.Create(), now.Create())
	}
}

func TestColumnFollowsTheTableCollation(t *testing.T) {
	table := parse(t, "CREATE TABLE `t` (`own` varchar(9) CHARACTER SET latin1, `table` varchar(9), `n` int) DEFAULT CHARSET=latin1 COLLATE=latin1_bin")
	for i, want := range []string{"latin1_swedish_ci", "latin1_bin", ""} {
		if got := table.Columns[i].Collation; got != want {
			t.Errorf("%s: collation %q, want %q", table.Columns[i].Name, got, want)
		}
	}
}

func TestRejectsWhatItCannotRead(t *testing.T) {
	for _, ddl := range []string{
		"",
		"CREATE TABLE",
		"CREATE TABLE t (id int)",
		"CREATE TABLE `t` (`id` int PRIMARY KEY)",
		"CREATE TABLE `t` (`id` int REFERENCES `x` (`id`))",
		"CREATE TABLE `t` (`id`)",
		"CREATE TABLE `t` (`id` int DEFAULT)",
		"CREATE TABLE `t` (`id` int",
		"CREATE TABLE `t` (`id` int COMMENT 'open)",
		"CREATE TABLE `t` (`id` int, KEY)",
		"CREATE TABLE `t` (`id` int, KEY `k`)",
		"CREATE TABLE `t` (`id` int, PRIMARY)",
		"CREATE TABLE `t` (`id` int, CONSTRAINT `c` FOREIGN KEY (`id`))",
		"CREATE TABLE `t` (`id` int, CONSTRAINT `c` FOREIGN KEY (`id`) REFERENCES `x` (`id`) ON DELETE EXPLODE)",
	} {
		if table, err := ParseCreateTable(ddl); err == nil {
			t.Errorf("accepted %q as %+v", ddl, table)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(odd)
	f.Fuzz(func(t *testing.T, ddl string) {
		table, err := ParseCreateTable(ddl)
		if err == nil {
			_ = table.Create()
		}
	})
}

func TestDumpFile(t *testing.T) {
	load := func(dump string, ignore ...string) (*Schema, error) {
		file := filepath.Join(t.TempDir(), "dump.sql")
		if err := os.WriteFile(file, []byte(dump), 0o600); err != nil {
			t.Fatal(err)
		}
		src, err := Open(t.Context(), file)
		if err != nil {
			t.Fatal(err)
		}
		return src.Load(t.Context(), ignore)
	}
	dump := "-- Host: it's a comment with an apostrophe\n" +
		"/*!50001 CREATE TABLE `view_placeholder` (`x` int) */;\n" +
		"CREATE TABLE `b` (\n  `id` int COMMENT 'a;b'\n) ENGINE=InnoDB;\n" +
		"INSERT INTO `b` VALUES ('CREATE TABLE `fake` (`id` int);');\n" +
		"DELIMITER ;;\n/*!50003 CREATE*/ /*!50003 TRIGGER t BEFORE INSERT ON b FOR EACH ROW SET NEW.id = ';(' */;;\n" +
		"CREATE TABLE `a` (`id` int);\nCREATE TABLE `tmp_1` (`id` int);\n"
	schema, err := load(dump, "tmp_*")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, table := range schema.Tables {
		names = append(names, table.Name)
	}
	if got := strings.Join(names, " "); got != "a b" {
		t.Errorf("tables %q, want a b", got)
	}
	for name, bad := range map[string]string{
		"no tables":     "SELECT 1;",
		"two databases": "CREATE TABLE `a` (`id` int);\nUSE x;\nCREATE TABLE `a` (`id` int);\n",
		"by hand":       "CREATE TABLE `a` (`id` int);\ncreate table b (id int);\n",
		"if not exists": "CREATE TABLE `a` (`id` int);\nCREATE TABLE IF NOT EXISTS `b` (`id` int);\n",
		"cut off":       "CREATE TABLE `a` (`id` int COMMENT 'half",
	} {
		if _, err := load(bad); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
