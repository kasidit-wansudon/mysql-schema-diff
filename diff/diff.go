// Package diff compares two schemas. It answers what has to happen to the
// schema called "to" so that it ends up like the one called "from".
package diff

import (
	"regexp"
	"slices"
	"strings"

	"github.com/kasidit-wansudon/mysql-schema-diff/introspect"
)

type Diff struct {
	From, To string
	New      []*introspect.Table
	Dropped  []*introspect.Table
	Changed  []TableChange
	Common   []*introspect.Table // tables on both sides, changed or not, as in From
}

func (d *Diff) Empty() bool { return len(d.New)+len(d.Dropped)+len(d.Changed) == 0 }

// Change says what happened to one part of a table. Want is nil when it goes
// away, Have is nil when it is new, both are set when it changes.
type Change[T any] struct{ Want, Have *T }

// TableChange lists the differences of a table that exists on both sides.
type TableChange struct {
	Want, Have  *introspect.Table
	Columns     []ColumnChange // in the column order of Want, dropped ones last
	Indexes     []Change[introspect.Index]
	ForeignKeys []Change[introspect.ForeignKey]
	Checks      []Change[introspect.Check]
	Options     []Change[introspect.Option]
	Charset     bool // the default character set or collation differs
	Partition   bool // partitioning differs; reported, never migrated
}

func (c *TableChange) empty() bool {
	return len(c.Columns)+len(c.Indexes)+len(c.ForeignKeys)+len(c.Checks)+len(c.Options) == 0 && !c.Charset && !c.Partition
}

// Compare computes the difference. Either side may be the older one.
func Compare(from, to *introspect.Schema) *Diff {
	d := &Diff{From: from.Name, To: to.Name}
	for _, want := range from.Tables {
		have := to.Table(want.Name)
		if have == nil {
			d.New = append(d.New, want)
			continue
		}
		d.Common = append(d.Common, want)
		if c := compareTable(want, have); !c.empty() {
			d.Changed = append(d.Changed, c)
		}
	}
	for _, have := range to.Tables {
		if from.Table(have.Name) == nil {
			d.Dropped = append(d.Dropped, have)
		}
	}
	return d
}

func compareTable(want, have *introspect.Table) TableChange {
	return TableChange{
		Want:    want,
		Have:    have,
		Columns: compareColumns(want.Columns, have.Columns),
		Indexes: compareNamed(want.Indexes, have.Indexes,
			func(i introspect.Index) string { return i.Name },
			func(a, b introspect.Index) bool {
				return a.Kind == b.Kind && a.Extra == b.Extra && sameParts(a.Parts, b.Parts)
			}),
		ForeignKeys: compareNamed(want.ForeignKeys, have.ForeignKeys,
			func(f introspect.ForeignKey) string { return f.Name },
			func(a, b introspect.ForeignKey) bool {
				return strings.EqualFold(strings.Join(a.Columns, "\x00"), strings.Join(b.Columns, "\x00")) &&
					strings.EqualFold(strings.Join(a.RefColumns, "\x00"), strings.Join(b.RefColumns, "\x00")) &&
					a.RefTable == b.RefTable && a.OnDelete == b.OnDelete && a.OnUpdate == b.OnUpdate
			}),
		Checks: compareNamed(want.Checks, have.Checks,
			func(c introspect.Check) string { return c.Name },
			func(a, b introspect.Check) bool { return a.Extra == b.Extra && sameExpr(a.Expr, b.Expr) }),
		Options: compareNamed(want.Options, have.Options,
			func(o introspect.Option) string { return o.Name },
			func(a, b introspect.Option) bool { return a.Value == b.Value }),
		Charset:   want.Collation != have.Collation,
		Partition: want.Partition != have.Partition,
	}
}

// compareNamed matches things by name: first those of want in order, then the
// ones only have knows. MySQL compares these names without regard to case.
func compareNamed[T any](want, have []T, name func(T) string, same func(a, b T) bool) []Change[T] {
	var out []Change[T]
	find := func(list []T, n string) *T {
		i := slices.IndexFunc(list, func(x T) bool { return strings.EqualFold(name(x), n) })
		if i < 0 {
			return nil
		}
		return &list[i]
	}
	for i := range want {
		h := find(have, name(want[i]))
		if h == nil || !same(want[i], *h) {
			out = append(out, Change[T]{Want: &want[i], Have: h})
		}
	}
	for i := range have {
		if find(want, name(have[i])) == nil {
			out = append(out, Change[T]{Have: &have[i]})
		}
	}
	return out
}

// quoted finds strings, with the introducer in front as in _utf8mb4'text', and
// quoted names. Whole strings, because '_a' holds no introducer.
var quoted = regexp.MustCompile("(?s)(?:\\b_[a-z0-9]+)?'(?:[^'\\\\]|\\\\.|'')*'|`(?:[^`]|``)*`")

// sameExpr ignores introducers: MySQL prints the character set of the connection
// that happened to create the expression, which is no difference anybody asked
// about. _binary'text' compares in another way and does count.
func sameExpr(a, b string) bool { return a == b || plainStrings(a) == plainStrings(b) }

func plainStrings(expr string) string {
	return quoted.ReplaceAllStringFunc(expr, func(s string) string {
		if s[0] != '_' || strings.HasPrefix(s, "_binary'") {
			return s
		}
		return s[strings.IndexByte(s, '\''):]
	})
}

// sameParts ignores the case of plain column lists, because a renamed column
// takes its indexes along. Functional parts may hold strings: exact there.
func sameParts(a, b string) bool {
	if strings.Contains(a, "'") {
		return sameExpr(a, b)
	}
	return strings.EqualFold(a, b)
}
