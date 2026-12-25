package introspect

import (
	"fmt"
	"strings"
)

// split cuts SQL text at every separator that is not inside a string, a quoted
// identifier, a comment or parentheses. Empty pieces are dropped. It is the only
// lexer needed for SHOW CREATE TABLE: split at commas gives the lines of a table,
// split at blanks gives the words of one line, with `varchar(20)`, `b'101'` and
// `enum('a','b')` each staying in one piece.
func split(s string, sep func(byte) bool) ([]string, error) {
	var out []string
	start, depth := 0, 0
	flush := func(end int) {
		if piece := strings.TrimSpace(s[start:end]); piece != "" {
			out = append(out, piece)
		}
	}
	for i := 0; i < len(s); {
		c := s[i]
		if end, err := skipQuoted(s, i); err != nil {
			return nil, err
		} else if end > i {
			i = end
			continue
		}
		switch {
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth < 0 {
				return nil, fmt.Errorf("unexpected ) in %.60q", s)
			}
		case depth == 0 && sep(c):
			flush(i)
			start = i + 1
		}
		i++
	}
	if depth != 0 {
		return nil, fmt.Errorf("missing ) in %.60q", s)
	}
	flush(len(s))
	return out, nil
}

// skipQuoted returns the position after the string, quoted identifier or comment
// that starts at i, or i if none starts there.
func skipQuoted(s string, i int) (int, error) {
	switch c := s[i]; {
	case c == '\'' || c == '"' || c == '`':
		for j := i + 1; j < len(s); j++ {
			switch {
			case s[j] == '\\' && c != '`':
				j++
			case s[j] == c && j+1 < len(s) && s[j+1] == c:
				j++
			case s[j] == c:
				return j + 1, nil
			}
		}
		return 0, fmt.Errorf("unterminated %c in %.60q", c, s[i:])
	case strings.HasPrefix(s[i:], "/*"):
		end := strings.Index(s[i+2:], "*/")
		if end < 0 {
			return 0, fmt.Errorf("unterminated comment in %.60q", s[i:])
		}
		return i + 2 + end + 2, nil
	}
	return i, nil
}

func comma(c byte) bool { return c == ',' }
func blank(c byte) bool { return c == ' ' || c == '\n' || c == '\t' || c == '\r' }

func words(s string) ([]string, error) { return split(s, blank) }

func inParens(s string) (string, bool) {
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return "", false
	}
	return s[1 : len(s)-1], true
}

func unquote(s string) (string, bool) {
	if len(s) < 3 || s[0] != '`' || s[len(s)-1] != '`' {
		return "", false
	}
	return strings.ReplaceAll(s[1:len(s)-1], "``", "`"), true
}
