// Package generator writes a diff down: as SQL that performs it, or as text for
// people.
package generator

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kasidit-wansudon/mysql-schema-diff/diff"
	"github.com/kasidit-wansudon/mysql-schema-diff/introspect"
)

// Statement is one DDL statement. Title says what it belongs to.
type Statement struct {
	Title string
	SQL   string
}

// SessionSQL prepares the connection that runs the migration. Strict mode turns
// "too long" and "out of range" into errors where MySQL would cut the value;
// NO_AUTO_VALUE_ON_ZERO keeps a row with id 0 when a table is rebuilt.
//
// MySQL 8.4 keeps the foreign keys that point to columns without a unique key,
// but unless told otherwise it refuses to add one, so a key that has to be
// dropped while its column changes would never return.
const SessionSQL = "SET SESSION sql_mode = 'STRICT_ALL_TABLES,NO_AUTO_VALUE_ON_ZERO'" +
	" /*!80400 , SESSION restrict_fk_on_non_standard_key = OFF */"

// Statements returns the migration in an order MySQL accepts:
//
//  1. foreign keys and checks that go away, change, or sit on a column whose
//     type changes; without this MySQL refuses the later steps
//  2. new tables, without foreign keys
//  3. one ALTER TABLE per changed table, and one per new full-text index
//  4. dropped tables, as late as possible
//  5. foreign keys, now that every table and index exists
func Statements(d *diff.Diff) []Statement {
	var drops, creates, alters, removes, links []Statement
	for _, t := range d.New {
		title := "NEW TABLE: " + t.Name
		creates = append(creates, Statement{title, t.Create()})
		var add []string
		for _, fk := range t.ForeignKeys {
			add = append(add, "ADD "+fk.Definition())
		}
		links = appendAlter(links, "FOREIGN KEYS: "+t.Name, t.Name, add)
	}
	rebuilt := rebuiltKeys(d)
	for i := range d.Changed {
		c := &d.Changed[i]
		name := c.Want.Name
		var drop, add []string
		for _, k := range c.Checks {
			if k.Have != nil {
				drop = append(drop, "DROP CHECK "+introspect.Quote(k.Have.Name))
			}
		}
		for _, k := range c.ForeignKeys {
			if k.Have != nil {
				drop = append(drop, "DROP FOREIGN KEY "+introspect.Quote(k.Have.Name))
			}
			if k.Want != nil {
				add = append(add, "ADD "+k.Want.Definition())
			}
		}
		for _, ix := range c.Indexes {
			// Within one ALTER TABLE MySQL would keep the old index and its parser.
			if ix.Have != nil && ix.Have.Kind == fullText {
				drop = append(drop, dropIndex(*ix.Have))
			}
		}
		drops = appendAlter(drops, "MODIFIED TABLE: "+name+" (what has to go first)", name, drop)
		alters = appendAlter(alters, "MODIFIED TABLE: "+name, name, tableClauses(c))
		for _, ix := range c.Indexes {
			if ix.Want != nil && ix.Want.Kind == fullText { // InnoDB builds only one at a time
				alters = appendAlter(alters, "FULLTEXT INDEX: "+name, name, []string{"ADD " + ix.Want.Definition()})
			}
		}
		links = appendAlter(links, "FOREIGN KEYS: "+name, name, add)
	}
	for _, r := range rebuilt {
		drops = appendAlter(drops, "FOREIGN KEY "+r.fk.Name+" is dropped while its columns change", r.table,
			[]string{"DROP FOREIGN KEY " + introspect.Quote(r.fk.Name)})
		links = appendAlter(links, "FOREIGN KEY "+r.fk.Name+" returns", r.table, []string{"ADD " + r.fk.Definition()})
	}
	taken := newCheckNames(d)
	for _, t := range d.Dropped {
		var drop []string
		for _, fk := range t.ForeignKeys {
			drop = append(drop, "DROP FOREIGN KEY "+introspect.Quote(fk.Name))
		}
		for _, k := range t.Checks { // check names are unique per database
			if slices.Contains(taken, strings.ToLower(k.Name)) {
				drop = append(drop, "DROP CHECK "+introspect.Quote(k.Name))
			}
		}
		drops = appendAlter(drops, "DROPPED TABLE: "+t.Name+" (constraints first)", t.Name, drop)
		removes = append(removes, Statement{"DROPPED TABLE: " + t.Name, "DROP TABLE " + introspect.Quote(t.Name)})
	}
	return slices.Concat(drops, creates, alters, removes, links)
}

func appendAlter(list []Statement, title, table string, clauses []string) []Statement {
	if len(clauses) == 0 {
		return list
	}
	return append(list, Statement{title, "ALTER TABLE " + introspect.Quote(table) + "\n  " + strings.Join(clauses, ",\n  ")})
}

type rebuiltKey struct {
	table string
	fk    introspect.ForeignKey
}

// rebuiltKeys finds foreign keys that are the same on both sides but use a
// column, on either end, that MySQL will not change while they exist.
func rebuiltKeys(d *diff.Diff) []rebuiltKey {
	touched := map[string]bool{}
	key := func(table, column string) string { return table + "\x00" + strings.ToLower(column) }
	changed := map[string]*diff.TableChange{}
	for i := range d.Changed {
		c := &d.Changed[i]
		changed[c.Want.Name] = c
		for _, col := range c.Columns {
			if col.TouchesKey() {
				touched[key(introspect.Quote(c.Want.Name), col.Have.Name)] = true
			}
		}
	}
	var out []rebuiltKey
	for _, t := range d.Common {
		for _, fk := range t.ForeignKeys {
			if c := changed[t.Name]; c != nil && slices.ContainsFunc(c.ForeignKeys, func(x diff.Change[introspect.ForeignKey]) bool {
				return x.Want != nil && x.Want.Name == fk.Name
			}) {
				continue // dropped and added anyway
			}
			hit := false
			for i := range fk.Columns {
				hit = hit || touched[key(introspect.Quote(t.Name), fk.Columns[i])] || touched[key(fk.RefTable, fk.RefColumns[i])]
			}
			if hit {
				out = append(out, rebuiltKey{t.Name, fk})
			}
		}
	}
	return out
}

func newCheckNames(d *diff.Diff) []string {
	var names []string
	for _, t := range d.New {
		for _, k := range t.Checks {
			names = append(names, strings.ToLower(k.Name))
		}
	}
	for _, c := range d.Changed {
		for _, k := range c.Checks {
			if k.Want != nil {
				names = append(names, strings.ToLower(k.Want.Name))
			}
		}
	}
	return names
}

func tableClauses(c *diff.TableChange) []string {
	var drop, change, add []string
	for _, col := range c.Columns {
		if col.Want == nil {
			drop = append(drop, "DROP COLUMN "+introspect.Quote(col.Have.Name))
			continue
		}
		name := introspect.Quote(col.Want.Name)
		def := name + " " + col.Want.Definition(c.Want.Collation)
		place := " FIRST"
		if col.After != "" {
			place = " AFTER " + introspect.Quote(col.After)
		}
		switch {
		case col.Have == nil:
			change = append(change, "ADD COLUMN "+def+place)
		case col.Replace:
			drop = append(drop, "DROP COLUMN "+introspect.Quote(col.Have.Name))
			change = append(change, "ADD COLUMN "+def+place)
		default:
			if !col.Moved {
				place = ""
			}
			verb := "MODIFY COLUMN "
			if col.Have.Name != col.Want.Name {
				verb = "CHANGE COLUMN " + introspect.Quote(col.Have.Name) + " "
			}
			change = append(change, verb+def+place)
		}
	}
	for _, ix := range c.Indexes {
		if sql, ok := switchIndex(ix); ok {
			add = append(add, sql)
			continue
		}
		if ix.Have != nil && ix.Have.Kind != fullText {
			drop = append(drop, dropIndex(*ix.Have))
		}
		if ix.Want != nil && ix.Want.Kind != fullText {
			add = append(add, "ADD "+ix.Want.Definition())
		}
	}
	for _, k := range c.Checks {
		if k.Want != nil {
			add = append(add, "ADD "+k.Want.Definition())
		}
	}
	for _, o := range c.Options {
		if sql, ok := setOption(o); ok {
			add = append(add, sql)
		}
	}
	if c.Charset {
		add = append(add, "DEFAULT CHARACTER SET "+c.Want.Charset+" COLLATE "+c.Want.Collation)
	}
	return slices.Concat(drop, change, add)
}

const (
	invisible = "/*!80000 INVISIBLE */"
	fullText  = "FULLTEXT KEY" // dropped before and added after the ALTER TABLE for the rest
)

// switchIndex handles an index that only becomes visible or invisible. MySQL
// takes a DROP and ADD of the same columns for no change and does nothing.
func switchIndex(ix diff.Change[introspect.Index]) (string, bool) {
	if ix.Want == nil || ix.Have == nil {
		return "", false
	}
	want, have := *ix.Want, *ix.Have
	bare := func(extra string) string { return strings.TrimSpace(strings.Replace(extra, invisible, "", 1)) }
	if want.Kind == fullText || want.Kind != have.Kind || want.Parts != have.Parts || bare(want.Extra) != bare(have.Extra) {
		return "", false
	}
	if strings.Contains(want.Extra, invisible) {
		return "ALTER INDEX " + introspect.Quote(have.Name) + " INVISIBLE", true
	}
	return "ALTER INDEX " + introspect.Quote(have.Name) + " VISIBLE", true
}

func dropIndex(ix introspect.Index) string {
	if ix.Kind == "PRIMARY KEY" {
		return "DROP PRIMARY KEY"
	}
	return "DROP INDEX " + introspect.Quote(ix.Name)
}

// unset holds the value that removes an option again.
var unset = map[string]string{
	"COMMENT": "''", "ROW_FORMAT": "DEFAULT", "KEY_BLOCK_SIZE": "0", "PACK_KEYS": "DEFAULT",
	"STATS_PERSISTENT": "DEFAULT", "STATS_AUTO_RECALC": "DEFAULT", "STATS_SAMPLE_PAGES": "DEFAULT",
	"CHECKSUM": "0", "DELAY_KEY_WRITE": "0", "MIN_ROWS": "0", "MAX_ROWS": "0", "AVG_ROW_LENGTH": "0",
	"COMPRESSION": "''", "ENCRYPTION": "'N'",
}

func setOption(o diff.Change[introspect.Option]) (string, bool) {
	if o.Want != nil {
		if _, known := unset[o.Want.Name]; known || o.Want.Name == "ENGINE" {
			return o.Want.Name + "=" + o.Want.Value, true
		}
		return "", false
	}
	value, known := unset[o.Have.Name]
	return o.Have.Name + "=" + value, known
}

// NotMigrated lists differences that are reported but that no statement fixes.
func NotMigrated(d *diff.Diff) []string {
	var out []string
	for _, c := range d.Changed {
		if c.Partition {
			out = append(out, "table "+introspect.Quote(c.Want.Name)+": partitioning differs")
		}
		for _, o := range c.Options {
			if _, ok := setOption(o); !ok {
				name := cmpOption(o).Name
				out = append(out, "table "+introspect.Quote(c.Want.Name)+": option "+name+" differs")
			}
		}
	}
	return out
}

func cmpOption(o diff.Change[introspect.Option]) introspect.Option {
	if o.Want != nil {
		return *o.Want
	}
	return *o.Have
}

// SQL writes the migration as a file for the mysql client.
func SQL(d *diff.Diff, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "-- mysql-schema-diff generated migration\n-- From: %s | To: %s | Generated: %s\n",
		oneLine(d.From), oneLine(d.To), now.UTC().Format(time.RFC3339))
	if d.Empty() {
		b.WriteString("-- No differences.\n")
		return b.String()
	}
	for _, loss := range d.Losses() {
		fmt.Fprintf(&b, "-- DATA LOSS: %s\n", oneLine(loss))
	}
	for _, note := range NotMigrated(d) {
		fmt.Fprintf(&b, "-- NOT MIGRATED: %s\n", oneLine(note))
	}
	b.WriteString("\n" + SessionSQL + ";\n")
	rule := "-- " + strings.Repeat("=", 60) + "\n"
	for _, s := range Statements(d) {
		fmt.Fprintf(&b, "\n%s-- %s\n%s%s;\n", rule, oneLine(s.Title), rule, s.SQL)
	}
	return b.String()
}

// oneLine keeps a name with a line break from leaving its SQL comment, and
// control characters from reaching a terminal.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r >= 0x80 && r < 0xa0 || r == '\u2028' || r == '\u2029' {
			return '?'
		}
		return r
	}, s)
}
