// Package introspect reads the structure of a MySQL database, either from a
// live server or from a file written by mysqldump --no-data.
//
// Both roads lead through the text of SHOW CREATE TABLE. That text is the one
// place where MySQL states a definition completely (expression defaults,
// invisible columns, SRIDs, prefix and functional index parts), so it can be
// handed back to the server unchanged when a migration is written.
package introspect

import "strings"

// Schema is the set of base tables of one database, ordered by name.
type Schema struct {
	Name   string
	Tables []*Table
}

// Table returns the table with the given name, or nil.
func (s *Schema) Table(name string) *Table {
	for _, t := range s.Tables {
		if t.Name == name {
			return t
		}
	}
	return nil
}

type Table struct {
	Name        string
	Columns     []Column
	Indexes     []Index
	ForeignKeys []ForeignKey
	Checks      []Check
	Charset     string // default for new columns
	Collation   string
	Options     []Option // everything else after the closing parenthesis, without AUTO_INCREMENT
	Partition   string   // raw PARTITION BY clause, empty if there is none
}

type Column struct {
	Name          string
	Type          string // normalised: lower case, no integer display width
	Collation     string // effective collation; empty for types that have none
	Generated     string // expression including parentheses
	Stored        bool
	NotNull       bool
	Default       string // SQL text of the default, empty if there is none
	OnUpdate      string
	AutoIncrement bool
	Comment       string // SQL literal including quotes
	Extra         string // anything else, for example /*!80023 INVISIBLE */
}

// Charset is the character set the effective collation belongs to.
func (c Column) Charset() string {
	charset, _, _ := strings.Cut(c.Collation, "_")
	return charset
}

// Virtual reports whether the column is computed on read and stores no data.
func (c Column) Virtual() bool { return c.Generated != "" && !c.Stored }

// Definition is the text that follows the column name in DDL. The collation is
// left out when it equals tableCollation.
func (c Column) Definition(tableCollation string) string {
	parts := []string{c.Type}
	if c.Collation != "" && c.Collation != tableCollation {
		parts = append(parts, "CHARACTER SET "+c.Charset()+" COLLATE "+c.Collation)
	}
	if c.Generated != "" {
		kind := "VIRTUAL"
		if c.Stored {
			kind = "STORED"
		}
		parts = append(parts, "GENERATED ALWAYS AS "+c.Generated+" "+kind)
	}
	if c.NotNull {
		parts = append(parts, "NOT NULL")
	} else if c.Generated == "" {
		parts = append(parts, "NULL") // a TIMESTAMP is NOT NULL unless told otherwise
	}
	if c.Default != "" {
		parts = append(parts, "DEFAULT "+c.Default)
	}
	if c.OnUpdate != "" {
		parts = append(parts, "ON UPDATE "+c.OnUpdate)
	}
	if c.AutoIncrement {
		parts = append(parts, "AUTO_INCREMENT")
	}
	if c.Extra != "" {
		parts = append(parts, c.Extra)
	}
	if c.Comment != "" {
		parts = append(parts, "COMMENT "+c.Comment)
	}
	return strings.Join(parts, " ")
}

// Index is any key: primary, unique, plain, fulltext or spatial.
type Index struct {
	Name  string // PRIMARY for the primary key
	Kind  string // PRIMARY KEY, UNIQUE KEY, KEY, FULLTEXT KEY, SPATIAL KEY
	Parts string // raw list including parentheses
	Extra string // USING, COMMENT, visibility, parser
}

// Definition is the text that follows ADD in ALTER TABLE.
func (i Index) Definition() string {
	def := i.Kind
	if i.Name != "PRIMARY" {
		def += " " + Quote(i.Name)
	}
	def += " " + i.Parts
	if i.Extra != "" {
		def += " " + i.Extra
	}
	return def
}

type ForeignKey struct {
	Name       string
	Columns    []string
	RefTable   string // raw identifier, qualified when it lives in another database
	RefColumns []string
	OnDelete   string // empty for RESTRICT and NO ACTION, which InnoDB treats alike
	OnUpdate   string
}

func (f ForeignKey) Definition() string {
	def := "CONSTRAINT " + Quote(f.Name) + " FOREIGN KEY " + quoteList(f.Columns) +
		" REFERENCES " + f.RefTable + " " + quoteList(f.RefColumns)
	if f.OnDelete != "" {
		def += " ON DELETE " + f.OnDelete
	}
	if f.OnUpdate != "" {
		def += " ON UPDATE " + f.OnUpdate
	}
	return def
}

type Check struct {
	Name  string
	Expr  string // including parentheses
	Extra string // NOT ENFORCED
}

func (c Check) Definition() string {
	def := "CONSTRAINT " + Quote(c.Name) + " CHECK " + c.Expr
	if c.Extra != "" {
		def += " " + c.Extra
	}
	return def
}

// Option is a table option such as ENGINE. Raw is the text the server printed.
type Option struct{ Name, Value, Raw string }

// Create is the CREATE TABLE statement without foreign keys. Those are added
// once all tables exist, so tables may refer to each other in any order.
func (t *Table) Create() string {
	var lines []string
	for _, c := range t.Columns {
		lines = append(lines, Quote(c.Name)+" "+c.Definition(t.Collation))
	}
	for _, ix := range t.Indexes {
		lines = append(lines, ix.Definition())
	}
	for _, c := range t.Checks {
		lines = append(lines, c.Definition())
	}
	ddl := "CREATE TABLE " + Quote(t.Name) + " (\n  " + strings.Join(lines, ",\n  ") + "\n)"
	for _, o := range t.Options {
		ddl += " " + o.Raw
	}
	if t.Charset != "" {
		ddl += " DEFAULT CHARSET=" + t.Charset + " COLLATE=" + t.Collation
	}
	if t.Partition != "" {
		ddl += "\n" + t.Partition
	}
	return ddl
}

// Quote writes an identifier the way MySQL does.
func Quote(name string) string { return "`" + strings.ReplaceAll(name, "`", "``") + "`" }

func quoteList(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = Quote(n)
	}
	return "(" + strings.Join(quoted, ",") + ")"
}
