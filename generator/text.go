package generator

import (
	"fmt"
	"strings"

	"github.com/kasidit-wansudon/mysql-schema-diff/diff"
	"github.com/kasidit-wansudon/mysql-schema-diff/introspect"
)

// Text writes the diff for people. With color, additions are green, removals
// red and changes yellow.
func Text(d *diff.Diff, color bool) string {
	p := &printer{color: color}
	title := fmt.Sprintf("Schema Diff: %s → %s", oneLine(d.From), oneLine(d.To))
	p.b.WriteString(title + "\n" + strings.Repeat("=", len([]rune(title))) + "\n")
	if d.Empty() {
		p.b.WriteString("\nNo differences.\n")
		return p.b.String()
	}
	for _, t := range d.New {
		p.head('+', "NEW TABLE: "+t.Name)
		for _, line := range strings.Split(t.Create(), "\n") {
			p.line(' ', line)
		}
		for _, fk := range t.ForeignKeys {
			p.line('+', "Foreign key: "+foreignKeyText(fk))
		}
	}
	columns := 0
	for i := range d.Changed {
		c := &d.Changed[i]
		columns += len(c.Columns)
		p.head('~', "MODIFIED TABLE: "+c.Want.Name)
		p.table(c)
	}
	for _, t := range d.Dropped {
		p.head('-', fmt.Sprintf("DROPPED TABLE: %s (exists in %s, missing in %s)", t.Name, d.To, d.From))
	}
	fmt.Fprintf(&p.b, "\nSummary: %s, %s, %s, %s\n", count(len(d.New), "new table"), count(len(d.Changed), "modified table"),
		count(len(d.Dropped), "dropped table"), count(columns, "column change"))
	for _, loss := range d.Losses() {
		p.line('!', "Data loss: "+loss)
	}
	for _, note := range NotMigrated(d) {
		p.line('!', "Not migrated: "+note)
	}
	return p.b.String()
}

type printer struct {
	b     strings.Builder
	color bool
}

func (p *printer) head(mark byte, text string) {
	p.b.WriteString("\n" + p.paint(mark, string(mark)+" "+oneLine(text)) + "\n")
}

func (p *printer) line(mark byte, text string) {
	if mark == ' ' {
		p.b.WriteString("  " + oneLine(text) + "\n")
		return
	}
	p.b.WriteString("  " + p.paint(mark, string(mark)+" "+oneLine(text)) + "\n")
}

func (p *printer) paint(mark byte, s string) string {
	code := map[byte]string{'+': "32", '-': "31", '~': "33", '!': "1;31"}[mark]
	if !p.color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p *printer) table(c *diff.TableChange) {
	for _, col := range c.Columns {
		switch {
		case col.Have == nil:
			p.line('+', "Column: "+col.Want.Name+" "+col.Want.Definition(c.Want.Collation))
		case col.Want == nil:
			p.line('-', "Column: "+col.Have.Name+" (DROPPED)")
		default:
			p.line('~', "Column: "+col.Want.Name+" "+strings.Join(col.Details(), ", "))
		}
	}
	changes(p, "Index", c.Indexes, func(i introspect.Index) string {
		text := i.Name + " " + strings.ReplaceAll(strings.ReplaceAll(i.Parts, "`", ""), ",", ", ")
		if kind := strings.TrimSuffix(i.Kind, "KEY"); kind != "" && i.Name != "PRIMARY" {
			text += " " + strings.TrimSpace(kind)
		}
		return strings.TrimSpace(text + " " + i.Extra)
	})
	changes(p, "Foreign key", c.ForeignKeys, foreignKeyText)
	changes(p, "Check", c.Checks, func(k introspect.Check) string { return strings.TrimSpace(k.Name + " " + k.Expr + " " + k.Extra) })
	changes(p, "Option", c.Options, func(o introspect.Option) string { return o.Raw })
	if c.Charset {
		p.line('~', fmt.Sprintf("Default collation: %s → %s", c.Have.Collation, c.Want.Collation))
	}
	if c.Partition {
		p.line('~', "Partitioning")
	}
}

func changes[T any](p *printer, what string, list []diff.Change[T], show func(T) string) {
	for _, c := range list {
		switch {
		case c.Have == nil:
			p.line('+', what+": "+show(*c.Want))
		case c.Want == nil:
			p.line('-', what+": "+show(*c.Have)+" (DROPPED)")
		default:
			p.line('~', what+": "+show(*c.Have)+" → "+show(*c.Want))
		}
	}
}

func foreignKeyText(f introspect.ForeignKey) string {
	text := fmt.Sprintf("%s (%s) → %s (%s)", f.Name, strings.Join(f.Columns, ", "),
		strings.ReplaceAll(f.RefTable, "`", ""), strings.Join(f.RefColumns, ", "))
	if f.OnDelete != "" {
		text += " ON DELETE " + f.OnDelete
	}
	if f.OnUpdate != "" {
		text += " ON UPDATE " + f.OnUpdate
	}
	return text
}

func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}
