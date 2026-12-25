package diff

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kasidit-wansudon/mysql-schema-diff/introspect"
)

func table(t *testing.T, body string) *introspect.Table {
	t.Helper()
	parsed, err := introspect.ParseCreateTable("CREATE TABLE `t` (" + body + ") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci")
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func compare(t *testing.T, want, have string) *Diff {
	t.Helper()
	return Compare(&introspect.Schema{Tables: []*introspect.Table{table(t, want)}}, &introspect.Schema{Tables: []*introspect.Table{table(t, have)}})
}

func TestNoFalseDifferences(t *testing.T) {
	for name, pair := range map[string][2]string{
		"charset introducer": {"`a` json DEFAULT (json_object(_utf8mb4'a',1)), CONSTRAINT `c` CHECK ((`a` <> _latin1'x'))", "`a` json DEFAULT (json_object(_latin1'a',1)), CONSTRAINT `c` CHECK ((`a` <> _utf8mb4'x'))"},
		"order of indexes":   {"`a` int, `b` int, KEY `x` (`a`), KEY `y` (`b`)", "`a` int, `b` int, KEY `y` (`b`), KEY `x` (`a`)"},
		"RESTRICT, NO ACTION": {"`a` int, CONSTRAINT `f` FOREIGN KEY (`a`) REFERENCES `p` (`id`) ON DELETE RESTRICT",
			"`a` int, CONSTRAINT `f` FOREIGN KEY (`a`) REFERENCES `p` (`id`) ON DELETE NO ACTION"},
		"case of an index name": {"`a` int, KEY `K` (`a`)", "`a` int, KEY `k` (`a`)"},
		"spelled-out collation": {"`a` varchar(3) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci", "`a` varchar(3)"},
	} {
		if d := compare(t, pair[0], pair[1]); !d.Empty() {
			t.Errorf("%s: %+v", name, d.Changed)
		}
	}
}

func TestRealDifferencesAreNotSwallowed(t *testing.T) {
	for name, pair := range map[string][2]string{
		"string in a check":     {"`a` int, CONSTRAINT `c` CHECK ((`a` <> 'X'))", "`a` int, CONSTRAINT `c` CHECK ((`a` <> 'x'))"},
		"string in an index":    {"`a` int, KEY `k` ((replace(`a`,'X','')))", "`a` int, KEY `k` ((replace(`a`,'x','')))"},
		"strings with a _":      {"`a` varchar(9) DEFAULT '_a'", "`a` varchar(9) DEFAULT '_b'"},
		"_ after a quote":       {"`a` int, CONSTRAINT `c` CHECK ((`a` <> _latin1'it\\'s ''_x'))", "`a` int, CONSTRAINT `c` CHECK ((`a` <> _latin1'it\\'s ''_y'))"},
		"_binary":               {"`a` int, CONSTRAINT `c` CHECK ((`a` <> _binary'x'))", "`a` int, CONSTRAINT `c` CHECK ((`a` <> _utf8mb4'x'))"},
		"identifier like a set": {"`a` int DEFAULT (f(_x'a'))", "`a` int DEFAULT (f(_x'b'))"},
		"unique":                {"`a` int, UNIQUE KEY `k` (`a`)", "`a` int, KEY `k` (`a`)"},
		"index direction":       {"`a` int, KEY `k` (`a` DESC)", "`a` int, KEY `k` (`a`)"},
		"ON UPDATE of a key": {"`a` int, CONSTRAINT `f` FOREIGN KEY (`a`) REFERENCES `p` (`id`) ON UPDATE CASCADE",
			"`a` int, CONSTRAINT `f` FOREIGN KEY (`a`) REFERENCES `p` (`id`)"},
		"tinyint(1)":        {"`a` tinyint(1)", "`a` tinyint"},
		"case of a comment": {"`a` int COMMENT 'A'", "`a` int COMMENT 'a'"},
		"case of a column":  {"`A` int", "`a` int"},
	} {
		if compare(t, pair[0], pair[1]).Empty() {
			t.Errorf("%s: reported as equal", name)
		}
	}
}

// Only the columns that really move may be touched: each move rebuilds the table.
func TestFewestMoves(t *testing.T) {
	for _, tc := range []struct{ want, have, moved string }{
		{"a b c d e", "e a b c d", "e after d"},
		{"e a b c d", "a b c d e", "e after "},
		{"a c b d", "a b c d", "b after c"},
		{"a new b", "a b", "new after a"},
		{"a c", "a b c", ""},
		{"c b a", "a b c", "b after c, a after b"},
	} {
		columns := func(names string) (out []introspect.Column) {
			for _, n := range strings.Fields(names) {
				out = append(out, introspect.Column{Name: n, Type: "int"})
			}
			return out
		}
		var moved []string
		for _, c := range compareColumns(columns(tc.want), columns(tc.have)) {
			if c.Want != nil {
				moved = append(moved, c.Want.Name+" after "+c.After)
			}
		}
		if got := strings.Join(moved, ", "); got != tc.moved {
			t.Errorf("%s → %s: %q, want %q", tc.have, tc.want, got, tc.moved)
		}
	}
}

func TestLoss(t *testing.T) {
	for _, tc := range []struct {
		have, want string
		loses      bool
	}{
		{"int", "bigint", false},
		{"bigint", "int", true},
		{"int", "int unsigned", true},
		{"int unsigned", "int", true},
		{"int unsigned", "bigint", false},
		{"varchar(10)", "varchar(20)", false},
		{"varchar(20)", "varchar(10)", true},
		{"varchar(10)", "char(10)", true}, // trailing blanks
		{"varchar(200)", "tinytext", true},
		{"varchar(200)", "text", false},
		{"text", "varchar(100)", true},
		{"mediumtext", "text", true},
		{"varchar(20)", "int", true},
		{"decimal(10,2)", "decimal(12,2)", false},
		{"decimal(10,2)", "decimal(10,4)", true}, // two digits less in front
		{"decimal(10,2)", "decimal(10,1)", true}, // rounds without an error
		{"decimal(10,2)", "decimal(12,2) unsigned", true},
		{"varbinary(300)", "blob", false},
		{"varbinary(300)", "tinyblob", true},
		{"datetime(3)", "datetime", true},
		{"datetime", "date", true},
		{"datetime", "timestamp", true},
		{"enum('a','b')", "enum('b','c','a')", false},
		{"enum('a','it''s')", "enum('a','it')", true},
		{"set('a')", "enum('a')", true},
		{"varchar(5) CHARACTER SET latin1", "varchar(5)", false},
		{"varchar(5)", "varchar(5) CHARACTER SET latin1", true},
		{"int NOT NULL", "int", false},
		{"int", "int GENERATED ALWAYS AS (1) STORED", true},
		{"int GENERATED ALWAYS AS (1) VIRTUAL", "tinyint", true},
		{"int GENERATED ALWAYS AS (1) VIRTUAL", "tinyint GENERATED ALWAYS AS (1) STORED", false},
		{"int GENERATED ALWAYS AS (1) STORED", "int", false},
	} {
		d := compare(t, "`a` "+tc.want, "`a` "+tc.have)
		if got := len(d.Losses()) > 0; got != tc.loses {
			t.Errorf("%s → %s: loses data = %v, want %v", tc.have, tc.want, got, tc.loses)
		}
	}
	memory := &introspect.Table{Name: "t", Options: []introspect.Option{{Name: "ENGINE", Value: "MEMORY"}}}
	if len(Compare(&introspect.Schema{Tables: []*introspect.Table{memory}}, &introspect.Schema{Tables: []*introspect.Table{{Name: "t"}}}).Losses()) != 1 {
		t.Error("a table in memory is empty after a restart")
	}
	if len(compare(t, "`a` int", "`a` int, `b` int").Losses()) != 1 {
		t.Error("a dropped column is a loss")
	}
	if len(compare(t, "`a` int", "`a` int, `b` int GENERATED ALWAYS AS (1) VIRTUAL").Losses()) != 0 {
		t.Error("a virtual column holds no data")
	}
}

func TestDetails(t *testing.T) {
	for _, tc := range []struct{ want, have, text string }{
		{"enum('a','it''s','c')", "enum('a','b')", "ENUM: added 'it''s', 'c'; removed 'b'"},
		{"enum('b','a')", "enum('a','b')", "ENUM: values reordered"},
		{"decimal(12,2) NOT NULL DEFAULT '1.00'", "decimal(10,2)", "DECIMAL(10,2) → DECIMAL(12,2), NULL → NOT NULL, default none → '1.00'"},
		{"int COMMENT 'x'", "int AUTO_INCREMENT", "auto_increment on → off, comment none → 'x'"},
	} {
		c := compare(t, "`a` "+tc.want, "`a` "+tc.have).Changed[0].Columns[0]
		if got := strings.Join(c.Details(), ", "); got != tc.text {
			t.Errorf("got  %s\nwant %s", got, tc.text)
		}
	}
}

func ExampleCompare() {
	read := func(ddl string) *introspect.Schema {
		t, _ := introspect.ParseCreateTable(ddl)
		return &introspect.Schema{Tables: []*introspect.Table{t}}
	}
	d := Compare(read("CREATE TABLE `t` (`id` bigint, `name` varchar(20))"), read("CREATE TABLE `t` (`id` int, `old` date)"))
	for _, c := range d.Changed[0].Columns {
		switch {
		case c.Have == nil:
			fmt.Println("add", c.Want.Name)
		case c.Want == nil:
			fmt.Println("drop", c.Have.Name)
		default:
			fmt.Println("change", c.Want.Name, c.Details())
		}
	}
	// Output:
	// change id [INT → BIGINT]
	// add name
	// drop old
}
