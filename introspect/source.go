package introspect

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/go-sql-driver/mysql"
)

// Source is where a schema comes from: a database or a dump file.
type Source struct {
	db   *sql.DB
	conn *sql.Conn
	name string
	file string
}

// Open accepts a go-sql-driver DSN (user:pass@tcp(host:3306)/db) or the path of
// a .sql file. Errors never contain the DSN, because it holds a password.
func Open(ctx context.Context, spec string) (*Source, error) {
	if strings.HasSuffix(strings.ToLower(spec), ".sql") {
		return &Source{file: spec, name: filepath.Base(spec)}, nil
	}
	cfg, err := mysql.ParseDSN(spec)
	if err != nil {
		return nil, errors.New("not a DSN like user:password@tcp(host:3306)/database and not a .sql file")
	}
	if cfg.DBName == "" {
		return nil, errors.New("the DSN names no database: it must end in /database")
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, errors.New("the DSN has an invalid option")
	}
	s := &Source{db: sql.OpenDB(connector), name: cfg.DBName}
	if s.conn, err = s.db.Conn(ctx); err != nil {
		s.db.Close()
		return nil, fmt.Errorf("connect to %s as %s: %w", cfg.Addr, cfg.User, err)
	}
	return s, nil
}

// Name is the database name, or the file name of a dump.
func (s *Source) Name() string { return s.name }

// Conn is the connection of a live database and nil for a dump file.
func (s *Source) Conn() *sql.Conn { return s.conn }

func (s *Source) Close() {
	if s.conn != nil {
		s.conn.Close()
		s.db.Close()
	}
}

// Load reads all base tables whose name does not match one of the patterns in
// ignore (path.Match syntax).
func (s *Source) Load(ctx context.Context, ignore []string) (*Schema, error) {
	var ddl []string
	if s.conn == nil {
		text, err := os.ReadFile(s.file)
		if err != nil {
			return nil, err
		}
		if ddl, err = createStatements(string(text)); err != nil {
			return nil, fmt.Errorf("%s: %w", s.file, err)
		}
		if len(ddl) == 0 {
			return nil, fmt.Errorf("%s has no CREATE TABLE statement as mysqldump writes it", s.file)
		}
	} else {
		var err error
		if ddl, err = s.showCreate(ctx); err != nil {
			return nil, fmt.Errorf("read %s: %w", s.name, err)
		}
	}
	schema := &Schema{Name: s.name}
	for _, stmt := range ddl {
		t, err := ParseCreateTable(stmt)
		if err != nil {
			return nil, err
		}
		if schema.Table(t.Name) != nil {
			return nil, fmt.Errorf("table %s appears twice: the dump holds more than one database", Quote(t.Name))
		}
		schema.Tables = append(schema.Tables, t)
	}
	schema.Tables = slices.DeleteFunc(schema.Tables, func(t *Table) bool {
		return slices.ContainsFunc(ignore, func(p string) bool {
			ok, _ := filepath.Match(p, t.Name)
			return ok
		})
	})
	slices.SortFunc(schema.Tables, func(a, b *Table) int { return strings.Compare(a.Name, b.Name) })
	return schema, nil
}

func (s *Source) showCreate(ctx context.Context) ([]string, error) {
	// ANSI_QUOTES, NO_BACKSLASH_ESCAPES and friends change what SHOW prints.
	if _, err := s.conn.ExecContext(ctx, "SET SESSION sql_mode = '', sql_quote_show_create = 1"); err != nil {
		return nil, err
	}
	rows, err := s.conn.QueryContext(ctx, "SHOW FULL TABLES WHERE Table_type = 'BASE TABLE'")
	if err != nil {
		return nil, err
	}
	var tables []string
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			return nil, err
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ddl := make([]string, len(tables))
	for i, name := range tables {
		var ignored string
		if err := s.conn.QueryRowContext(ctx, "SHOW CREATE TABLE "+Quote(name)).Scan(&ignored, &ddl[i]); err != nil {
			return nil, err
		}
	}
	return ddl, nil
}

var (
	createLine = regexp.MustCompile("(?m)^CREATE TABLE `")
	otherForm  = regexp.MustCompile("(?mi)^CREATE[ \t]+TABLE[ \t]+[^\n]*")
)

// createStatements picks the CREATE TABLE statements out of a dump. Only the
// start of a line counts, so triggers, view placeholders and data are skipped.
func createStatements(dump string) ([]string, error) {
	// Skipping such a table would look as if it had been dropped.
	for _, line := range otherForm.FindAllString(dump, -1) {
		if !createLine.MatchString(line) {
			return nil, fmt.Errorf("%.60q is not in the form mysqldump writes: load the file into a MySQL server and compare with that", line)
		}
	}
	var out []string
	for {
		at := createLine.FindStringIndex(dump)
		if at == nil {
			return out, nil
		}
		dump = dump[at[0]:]
		end := 0
		for end < len(dump) && dump[end] != ';' {
			next, err := skipQuoted(dump, end)
			if err != nil {
				return nil, err
			}
			end = max(next, end+1)
		}
		out = append(out, dump[:end])
		dump = dump[end:]
	}
}
