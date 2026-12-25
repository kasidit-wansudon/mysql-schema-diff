package diff

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kasidit-wansudon/mysql-schema-diff/introspect"
)

// Loss says how applying the change can destroy stored data, or "" if it
// cannot. It is strict on purpose: a type change it does not know to be a pure
// widening counts as a loss. Rounding a DECIMAL or cutting the time off a
// DATETIME raises no error in MySQL, not even in strict mode.
func (c ColumnChange) Loss() string {
	switch {
	case c.Have == nil:
		return ""
	case c.Have.Virtual():
		if c.Want != nil && c.Want.Generated == "" {
			return fmt.Sprintf("column %s is no longer generated, its values are not kept", c.Have.Name)
		}
		return ""
	case c.Want == nil:
		return "drops column " + c.Have.Name
	case c.Want.Generated != "" && !sameExpr(c.Want.Generated, c.Have.Generated):
		if c.Have.Generated != "" {
			return ""
		}
		return fmt.Sprintf("column %s becomes generated, its values are overwritten", c.Have.Name)
	case !widens(c.Have.Type, c.Want.Type):
		return fmt.Sprintf("column %s: %s to %s can lose values", c.Have.Name, ShowType(c.Have.Type), ShowType(c.Want.Type))
	}
	if from, to := c.Have.Charset(), c.Want.Charset(); from != to && from != "" && to != "" &&
		to != "utf8mb4" && from != "ascii" && !(from == "utf8mb3" && to == "utf16") {
		return fmt.Sprintf("column %s: character set %s to %s can lose characters", c.Have.Name, from, to)
	}
	return ""
}

var typeShape = regexp.MustCompile(`^([a-z]+)(?:\((\d+)(?:,(\d+))?\))?((?: unsigned)?)((?: zerofill)?)$`)

var (
	integers = []string{"tinyint", "smallint", "mediumint", "int", "bigint"}
	texts    = []string{"tinytext", "text", "mediumtext", "longtext"}
	blobs    = []string{"tinyblob", "blob", "mediumblob", "longblob"}
	textSize = []int{255, 65535, 16777215, 4294967295} // bytes
)

// widens reports whether every value of type from fits into type to unchanged.
func widens(from, to string) bool {
	if from == to {
		return true
	}
	if kind, before := members(from); kind != "" {
		kind2, after := members(to)
		return kind == kind2 && len(missing(before, after)) == 0
	}
	f, t := typeShape.FindStringSubmatch(from), typeShape.FindStringSubmatch(to)
	if f == nil || t == nil {
		return false
	}
	num := func(s string) int { n, _ := strconv.Atoi(s); return n }
	unsignedF, unsignedT := f[4] != "", t[4] != ""

	if i, j := slices.Index(integers, f[1]), slices.Index(integers, t[1]); i >= 0 && j >= 0 {
		if unsignedF == unsignedT {
			return j >= i
		}
		return unsignedF && j > i // unsigned fits into the next larger signed type
	}
	switch {
	case f[1] == "decimal" && t[1] == "decimal":
		scaleF, scaleT := num(f[3]), num(t[3])
		return (!unsignedT || unsignedF) && scaleT >= scaleF && num(t[2])-scaleT >= num(f[2])-scaleF
	case f[1] == "float" && t[1] == "double":
		return f[2] == "" && t[2] == "" && (!unsignedT || unsignedF)
	case slices.Contains([]string{"datetime", "timestamp", "time"}, f[1]) && f[1] == t[1]:
		return num(t[2]) >= num(f[2])
	case f[1] == "varchar" && t[1] == "varchar", f[1] == "varbinary" && t[1] == "varbinary", f[1] == "char" && t[1] == "varchar":
		return num(t[2]) >= num(f[2])
	case f[1] == "char" && t[1] == "char":
		return num(t[2]) >= num(f[2])
	}
	if j := slices.Index(texts, t[1]); j >= 0 {
		if i := slices.Index(texts, f[1]); i >= 0 {
			return j >= i
		}
		return (f[1] == "varchar" || f[1] == "char") && 4*num(f[2]) <= textSize[j]
	}
	if j := slices.Index(blobs, t[1]); j >= 0 {
		if i := slices.Index(blobs, f[1]); i >= 0 {
			return j >= i
		}
		return f[1] == "varbinary" && num(f[2]) <= textSize[j]
	}
	return false
}

var durable = []string{"innodb", "myisam", "aria", "rocksdb"}

// Losses lists every way the whole migration can destroy data.
func (d *Diff) Losses() []string {
	var out []string
	for _, t := range d.Dropped {
		out = append(out, "drops table "+introspect.Quote(t.Name))
	}
	for _, t := range d.Changed {
		for _, o := range t.Options {
			if o.Want != nil && o.Want.Name == "ENGINE" && !slices.Contains(durable, strings.ToLower(o.Want.Value)) {
				out = append(out, fmt.Sprintf("table %s: engine %s may not keep the rows", introspect.Quote(t.Want.Name), o.Want.Value))
			}
		}
		for _, c := range t.Columns {
			if loss := c.Loss(); loss != "" {
				out = append(out, "table "+introspect.Quote(t.Want.Name)+": "+loss)
			}
		}
	}
	return out
}
