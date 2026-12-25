package introspect

import (
	"fmt"
	"regexp"
	"strings"
)

// ParseCreateTable reads one statement in the exact form SHOW CREATE TABLE
// prints. Hand-written DDL with inline keys is rejected, not guessed at.
func ParseCreateTable(ddl string) (*Table, error) {
	w, err := words(ddl)
	if err != nil {
		return nil, err
	}
	if len(w) < 4 || !strings.EqualFold(w[0], "CREATE") || !strings.EqualFold(w[1], "TABLE") {
		return nil, fmt.Errorf("not a CREATE TABLE statement as SHOW CREATE TABLE prints it: %.60q", ddl)
	}
	name, ok := unquote(w[2])
	body, isBody := inParens(w[3])
	if !ok || !isBody {
		return nil, fmt.Errorf("not a CREATE TABLE statement as SHOW CREATE TABLE prints it: %.60q", ddl)
	}
	t := &Table{Name: name}
	t.parseOptions(w[4:])
	lines, err := split(body, comma)
	if err != nil {
		return nil, fmt.Errorf("table %s: %w", Quote(name), err)
	}
	for _, line := range lines {
		if err := t.parseLine(line); err != nil {
			return nil, fmt.Errorf("table %s: %w", Quote(name), err)
		}
	}
	return t, nil
}

func (t *Table) parseOptions(w []string) {
	for i := 0; i < len(w); i++ {
		if strings.HasPrefix(w[i], "/*!") && strings.Contains(w[i], "PARTITION BY") {
			t.Partition = w[i]
			continue
		}
		if strings.EqualFold(w[i], "DEFAULT") { // DEFAULT CHARSET=…
			continue
		}
		body := strings.TrimPrefix(versionComment(w[i]), "DEFAULT ") // /*!80016 DEFAULT ENCRYPTION='Y' */
		key, value, _ := strings.Cut(body, "=")
		switch key = strings.ToUpper(key); key {
		case "AUTO_INCREMENT": // data, not structure
		case "CHARSET":
			t.Charset = modernCharset(value)
		case "COLLATE":
			t.Collation = modernCharset(value)
		default:
			t.Options = append(t.Options, Option{key, value, w[i]})
		}
	}
	if t.Collation == "" {
		t.Collation = defaultCollation(t.Charset)
	}
}

func (t *Table) parseLine(line string) error {
	w, err := words(line)
	if err != nil {
		return err
	}
	if name, ok := unquote(w[0]); ok {
		c, err := t.parseColumn(name, w[1:])
		if err != nil {
			return fmt.Errorf("column %s: %w", w[0], err)
		}
		t.Columns = append(t.Columns, c)
		return nil
	}
	switch strings.ToUpper(w[0]) {
	case "PRIMARY", "UNIQUE", "FULLTEXT", "SPATIAL", "KEY":
		return t.parseIndex(line, w)
	case "CONSTRAINT":
		return t.parseConstraint(line, w)
	}
	return fmt.Errorf("cannot read %.80q", line)
}

func (t *Table) parseIndex(line string, w []string) error {
	ix := Index{Name: "PRIMARY", Kind: "KEY"}
	if w[0] != "KEY" {
		ix.Kind = strings.ToUpper(w[0]) + " KEY"
		w = w[1:]
	}
	if len(w) > 0 {
		w = w[1:] // KEY
	}
	if ix.Kind != "PRIMARY KEY" && len(w) > 0 {
		var ok bool
		if ix.Name, ok = unquote(w[0]); !ok {
			return fmt.Errorf("index without a name: %.80q", line)
		}
		w = w[1:]
	}
	if len(w) == 0 {
		return fmt.Errorf("index without columns: %.80q", line)
	}
	if _, ok := inParens(w[0]); !ok {
		return fmt.Errorf("index without columns: %.80q", line)
	}
	ix.Parts, ix.Extra = w[0], strings.Join(w[1:], " ")
	t.Indexes = append(t.Indexes, ix)
	return nil
}

func (t *Table) parseConstraint(line string, w []string) error {
	bad := fmt.Errorf("cannot read constraint %.80q", line)
	if len(w) < 4 {
		return bad
	}
	name, ok := unquote(w[1])
	if !ok {
		return bad
	}
	if w[2] == "CHECK" {
		t.Checks = append(t.Checks, Check{Name: name, Expr: w[3], Extra: strings.Join(w[4:], " ")})
		return nil
	}
	if len(w) < 8 || w[2] != "FOREIGN" || w[5] != "REFERENCES" {
		return bad
	}
	fk := ForeignKey{Name: name, RefTable: w[6]}
	if fk.Columns, ok = names(w[4]); !ok {
		return bad
	}
	if fk.RefColumns, ok = names(w[7]); !ok {
		return bad
	}
	rest := strings.Join(w[8:], " ")
	for rest != "" {
		m := fkAction.FindStringSubmatch(rest)
		if m == nil {
			return bad
		}
		action := m[2]
		if action == "RESTRICT" || action == "NO ACTION" {
			action = ""
		}
		if m[1] == "DELETE" {
			fk.OnDelete = action
		} else {
			fk.OnUpdate = action
		}
		rest = rest[len(m[0]):]
	}
	t.ForeignKeys = append(t.ForeignKeys, fk)
	return nil
}

var fkAction = regexp.MustCompile(`^ON (DELETE|UPDATE) (CASCADE|SET NULL|SET DEFAULT|RESTRICT|NO ACTION) ?`)

func names(list string) ([]string, bool) {
	inner, ok := inParens(list)
	if !ok {
		return nil, false
	}
	parts, err := split(inner, comma)
	if err != nil {
		return nil, false
	}
	for i := range parts {
		if parts[i], ok = unquote(parts[i]); !ok {
			return nil, false
		}
	}
	return parts, true
}

func (t *Table) parseColumn(name string, w []string) (Column, error) {
	c := Column{Name: name}
	if len(w) == 0 {
		return c, fmt.Errorf("no type")
	}
	c.Type, w = normaliseType(w)
	var charset string
	var extra []string
	next := func() string { // the word after the current one
		if len(w) < 2 {
			return ""
		}
		return w[1]
	}
	for len(w) > 0 {
		used := 2
		switch word := strings.ToUpper(w[0]); word {
		case "CHARACTER": // SET x
			if len(w) < 3 {
				return c, fmt.Errorf("incomplete CHARACTER SET")
			}
			charset, used = modernCharset(w[2]), 3
		case "COLLATE":
			c.Collation = modernCharset(next())
		case "GENERATED": // ALWAYS AS (expr) VIRTUAL|STORED
			if len(w) < 5 {
				return c, fmt.Errorf("incomplete generated column")
			}
			c.Generated, c.Stored, used = w[3], strings.EqualFold(w[4], "STORED"), 5
		case "NOT":
			c.NotNull = true
		case "NULL":
			used = 1
		case "DEFAULT":
			c.Default = next()
		case "ON": // UPDATE x
			if len(w) < 3 {
				return c, fmt.Errorf("incomplete ON UPDATE")
			}
			c.OnUpdate, used = w[2], 3
		case "AUTO_INCREMENT":
			c.AutoIncrement, used = true, 1
		case "COMMENT":
			c.Comment = next()
		case "PRIMARY", "UNIQUE", "KEY", "REFERENCES", "CHECK", "CONSTRAINT":
			return c, fmt.Errorf("%s inside a column definition: this is hand-written SQL, load it into a MySQL server and compare with that", word)
		default:
			extra, used = append(extra, w[0]), 1
		}
		if used > len(w) {
			return c, fmt.Errorf("%s without a value", w[0])
		}
		w = w[used:]
	}
	c.Extra = strings.Join(extra, " ")
	if c.Default == "NULL" {
		c.Default = "" // a nullable column has that default anyway
	}
	if !textual(c.Type) {
		c.Collation = ""
	} else if c.Collation == "" && charset != "" {
		c.Collation = defaultCollation(charset)
	} else if c.Collation == "" {
		c.Collation = t.Collation
	}
	return c, nil
}

var (
	intWidth = regexp.MustCompile(`^(tinyint|smallint|mediumint|int|bigint)\(\d+\)$`)
	yearType = regexp.MustCompile(`^year\(4\)$`)
)

// normaliseType joins the words of the type and removes what MySQL 8 stopped
// printing: integer display widths, except tinyint(1) and ZEROFILL columns.
func normaliseType(w []string) (string, []string) {
	typ, n := w[0], 1
	if i := strings.IndexByte(typ, '('); i >= 0 {
		typ = strings.ToLower(typ[:i]) + typ[i:] // leave ENUM values alone
	} else {
		typ = strings.ToLower(typ)
	}
	flags := ""
	for n < len(w) && (strings.EqualFold(w[n], "unsigned") || strings.EqualFold(w[n], "zerofill")) {
		flags += " " + strings.ToLower(w[n])
		n++
	}
	if m := intWidth.FindStringSubmatch(typ); m != nil && typ != "tinyint(1)" && !strings.Contains(flags, "zerofill") {
		typ = m[1]
	}
	return yearType.ReplaceAllString(typ, "year") + flags, w[n:]
}

func textual(typ string) bool {
	base, _, _ := strings.Cut(typ, "(")
	switch base {
	case "char", "varchar", "tinytext", "text", "mediumtext", "longtext", "enum", "set":
		return true
	}
	return false
}

// modernCharset renames utf8 (and utf8_…) to utf8mb3, as MySQL 8 does.
func modernCharset(name string) string {
	name = strings.ToLower(name)
	if name == "utf8" || strings.HasPrefix(name, "utf8_") {
		return "utf8mb3" + name[len("utf8"):]
	}
	return name
}

// defaultCollation answers which collation applies when the server printed only
// a character set. MySQL 8 always prints utf8mb4_0900_ai_ci, so utf8mb4 alone
// comes from 5.7 and means general_ci.
func defaultCollation(charset string) string {
	if charset == "" {
		return ""
	}
	if c, ok := oddDefaults[charset]; ok {
		return c
	}
	return charset + "_general_ci"
}

var oddDefaults = map[string]string{
	"big5": "big5_chinese_ci", "binary": "binary", "cp932": "cp932_japanese_ci",
	"dec8": "dec8_swedish_ci", "eucjpms": "eucjpms_japanese_ci", "euckr": "euckr_korean_ci",
	"gb18030": "gb18030_chinese_ci", "gb2312": "gb2312_chinese_ci", "gbk": "gbk_chinese_ci",
	"hp8": "hp8_english_ci", "latin1": "latin1_swedish_ci", "latin5": "latin5_turkish_ci",
	"sjis": "sjis_japanese_ci", "swe7": "swe7_swedish_ci", "tis620": "tis620_thai_ci",
	"ujis": "ujis_japanese_ci",
}

// versionComment returns what is inside /*!80016 … */, or s itself.
func versionComment(s string) string {
	if !strings.HasPrefix(s, "/*!") {
		return s
	}
	return strings.TrimSpace(strings.TrimLeft(s[3:len(s)-2], "0123456789"))
}
