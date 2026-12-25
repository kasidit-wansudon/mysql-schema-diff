package diff

import (
	"fmt"
	"slices"
	"strings"

	"github.com/kasidit-wansudon/mysql-schema-diff/introspect"
)

// ColumnChange describes one column. Want is nil when it is dropped, Have is
// nil when it is added.
type ColumnChange struct {
	Want, Have *introspect.Column
	After      string // the column in front of it; empty means first
	Moved      bool
	Replace    bool // MySQL cannot convert it in place: drop and add
}

// compareColumns pairs columns by name, ignoring case as MySQL does, and marks
// the smallest set of columns that must move to reach the wanted order.
func compareColumns(want, have []introspect.Column) []ColumnChange {
	position := map[string]int{}
	for i, c := range have {
		position[strings.ToLower(c.Name)] = i
	}
	pairs := make([]ColumnChange, len(want))
	var order []int // position in have of every column that stays, in want order
	for i := range want {
		pairs[i].Want = &want[i]
		if i > 0 {
			pairs[i].After = want[i-1].Name
		}
		if at, ok := position[strings.ToLower(want[i].Name)]; ok {
			pairs[i].Have = &have[at]
			delete(position, strings.ToLower(want[i].Name))
			pairs[i].Replace = mustReplace(want[i], have[at])
			order = append(order, at)
		}
	}
	stay := longestIncreasing(order)
	var out []ColumnChange
	for i := range pairs {
		p := &pairs[i]
		if p.Have != nil {
			at := order[0]
			order = order[1:]
			p.Moved = !stay[at]
		}
		if p.Have == nil || p.Moved || !sameColumn(*p.Want, *p.Have) {
			out = append(out, *p)
		}
	}
	for i := range have {
		if _, gone := position[strings.ToLower(have[i].Name)]; gone {
			out = append(out, ColumnChange{Have: &have[i]})
		}
	}
	return out
}

func sameColumn(a, b introspect.Column) bool {
	if !sameExpr(a.Generated, b.Generated) || !sameExpr(a.Default, b.Default) {
		return false
	}
	a.Generated, a.Default = b.Generated, b.Default
	return a == b
}

// mustReplace: only VIRTUAL to VIRTUAL and non-virtual to non-virtual can be
// done with MODIFY COLUMN (MySQL error 3106).
func mustReplace(want, have introspect.Column) bool {
	return want.Virtual() != have.Virtual()
}

// longestIncreasing returns the members of a longest increasing subsequence.
func longestIncreasing(seq []int) map[int]bool {
	best := make([]int, len(seq)) // length of the best run ending here
	prev := make([]int, len(seq))
	end := -1
	for i := range seq {
		best[i], prev[i] = 1, -1
		for j := range i {
			if seq[j] < seq[i] && best[j]+1 > best[i] {
				best[i], prev[i] = best[j]+1, j
			}
		}
		if end < 0 || best[i] > best[end] {
			end = i
		}
	}
	members := map[int]bool{}
	for ; end >= 0; end = prev[end] {
		members[seq[end]] = true
	}
	return members
}

// TouchesKey reports whether the change is of a kind MySQL refuses while the
// column takes part in a foreign key.
func (c ColumnChange) TouchesKey() bool {
	if c.Want == nil || c.Have == nil {
		return false
	}
	w, h := c.Want, c.Have
	return c.Replace || w.Type != h.Type || w.Collation != h.Collation
}

// Details describes a changed column, one short phrase per aspect.
func (c ColumnChange) Details() []string {
	if c.Want == nil || c.Have == nil {
		return nil
	}
	w, h := *c.Want, *c.Have
	var out []string
	add := func(what, from, to string) {
		if from != to {
			out = append(out, fmt.Sprintf("%s%s → %s", what, orNone(from), orNone(to)))
		}
	}
	if w.Name != h.Name {
		add("renamed ", h.Name, w.Name)
	}
	if w.Type != h.Type {
		if d := listChange(h.Type, w.Type); d != "" {
			out = append(out, d)
		} else {
			add("", ShowType(h.Type), ShowType(w.Type))
		}
	}
	if w.Collation != "" && h.Collation != "" {
		add("collation ", h.Collation, w.Collation)
	}
	if w.NotNull != h.NotNull {
		add("", nullWord(h.NotNull), nullWord(w.NotNull))
	}
	if !sameExpr(w.Generated, h.Generated) || w.Stored != h.Stored {
		add("generated ", generatedText(h), generatedText(w))
	}
	if !sameExpr(w.Default, h.Default) {
		add("default ", h.Default, w.Default)
	}
	add("on update ", h.OnUpdate, w.OnUpdate)
	if w.AutoIncrement != h.AutoIncrement {
		add("auto_increment ", onOff(h.AutoIncrement), onOff(w.AutoIncrement))
	}
	add("", h.Extra, w.Extra)
	add("comment ", h.Comment, w.Comment)
	if c.Moved {
		if c.After == "" {
			out = append(out, "moved to the front")
		} else {
			out = append(out, "moved after "+c.After)
		}
	}
	return out
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func nullWord(notNull bool) string {
	if notNull {
		return "NOT NULL"
	}
	return "NULL"
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func generatedText(c introspect.Column) string {
	if c.Generated == "" {
		return ""
	}
	if c.Stored {
		return c.Generated + " STORED"
	}
	return c.Generated + " VIRTUAL"
}

// ShowType writes a type in capitals but leaves ENUM and SET values as they are.
func ShowType(typ string) string {
	if i := strings.IndexAny(typ, "'"); i >= 0 {
		return strings.ToUpper(typ[:i]) + typ[i:]
	}
	return strings.ToUpper(typ)
}

// listChange describes the difference between two ENUMs or two SETs.
func listChange(have, want string) string {
	kind, before := members(have)
	kind2, after := members(want)
	if kind == "" || kind != kind2 {
		return ""
	}
	var parts []string
	if v := missing(after, before); len(v) > 0 {
		parts = append(parts, "added "+strings.Join(v, ", "))
	}
	if v := missing(before, after); len(v) > 0 {
		parts = append(parts, "removed "+strings.Join(v, ", "))
	}
	if len(parts) == 0 {
		parts = []string{"values reordered"}
	}
	return strings.ToUpper(kind) + ": " + strings.Join(parts, "; ")
}

func missing(in, from []string) []string {
	return slices.DeleteFunc(slices.Clone(in), func(v string) bool { return slices.Contains(from, v) })
}

// members splits enum('a','b') into its kind and its quoted values.
func members(typ string) (string, []string) {
	kind, rest, ok := strings.Cut(typ, "(")
	if !ok || kind != "enum" && kind != "set" {
		return "", nil
	}
	var values []string
	rest = strings.TrimSuffix(rest, ")")
	for start, i := 0, 1; i < len(rest); i++ {
		switch {
		case rest[i] == '\\':
			i++
		case rest[i] == '\'' && i+1 < len(rest) && rest[i+1] == '\'':
			i++
		case rest[i] == '\'':
			values = append(values, rest[start:i+1])
			start = i + 2 // over the comma
			i = start
		}
	}
	return kind, values
}
