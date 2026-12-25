// Command schema-diff compares two MySQL schemas and writes, or applies, the
// SQL that makes the second one equal to the first.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kasidit-wansudon/mysql-schema-diff/diff"
	"github.com/kasidit-wansudon/mysql-schema-diff/generator"
	"github.com/kasidit-wansudon/mysql-schema-diff/introspect"
)

const (
	exitOK          = 0
	exitDifferences = 1 // only with --ci
	exitError       = 2
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("schema-diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", os.Getenv("SCHEMA_DIFF_FROM"), "wanted schema: DSN or mysqldump file.sql (env SCHEMA_DIFF_FROM)")
	to := fs.String("to", os.Getenv("SCHEMA_DIFF_TO"), "schema to be changed: DSN or mysqldump file.sql (env SCHEMA_DIFF_TO)")
	format := fs.String("format", "text", "text or sql")
	output := fs.String("output", "", "write to `file` instead of the terminal")
	ignore := fs.String("ignore-tables", "", "comma-separated `tables` to skip, * and ? allowed")
	dryRun := fs.Bool("dry-run", false, "print the SQL that --apply would run, change nothing")
	apply := fs.Bool("apply", false, "run the SQL against --to")
	allowLoss := fs.Bool("allow-data-loss", false, "let --apply drop tables and columns or narrow types")
	ci := fs.Bool("ci", false, "exit with 1 if there are differences")
	noColor := fs.Bool("no-color", false, "never color the output")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: schema-diff --from SOURCE --to TARGET [flags]\n\nShows what must change in TARGET to make it equal to SOURCE.")
		// The defaults of --from and --to can hold a password from the environment.
		for _, name := range []string{"from", "to"} {
			fs.Lookup(name).DefValue = ""
		}
		fs.PrintDefaults()
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "schema-diff:", err)
		return exitError
	}
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return exitOK
	} else if err != nil {
		return exitError
	}
	switch {
	case fs.NArg() > 0:
		return fail(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	case *from == "" || *to == "":
		return fail(errors.New("--from and --to are required"))
	case *format != "text" && *format != "sql":
		return fail(fmt.Errorf("--format must be text or sql, not %q", *format))
	}
	var patterns []string
	for _, p := range strings.Split(*ignore, ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if _, err := filepath.Match(p, ""); err != nil {
			return fail(fmt.Errorf("--ignore-tables: bad pattern %q", p))
		}
		patterns = append(patterns, p)
	}

	source, err := introspect.Open(ctx, *from)
	if err != nil {
		return fail(fmt.Errorf("--from: %w", err))
	}
	defer source.Close()
	target, err := introspect.Open(ctx, *to)
	if err != nil {
		return fail(fmt.Errorf("--to: %w", err))
	}
	defer target.Close()

	willApply := *apply && !*dryRun
	if willApply {
		if target.Conn() == nil {
			return fail(errors.New("--apply needs a database in --to, not a file"))
		}
		// Taken before reading, so a second run cannot act on an outdated diff.
		if err := lock(ctx, target); err != nil {
			return fail(err)
		}
	}
	d, err := load(ctx, source, target, patterns)
	if err != nil {
		return fail(err)
	}

	var report string
	if *format == "sql" || *dryRun {
		report = generator.SQL(d, time.Now())
	} else {
		report = generator.Text(d, !*noColor && *output == "" && os.Getenv("NO_COLOR") == "" && isTerminal(stdout))
	}
	if *output != "" {
		if err := os.WriteFile(*output, []byte(report), 0o644); err != nil {
			return fail(err)
		}
	} else if _, err := io.WriteString(stdout, report); err != nil {
		return fail(err)
	}

	if willApply && !d.Empty() {
		if losses := d.Losses(); len(losses) > 0 && !*allowLoss {
			return fail(fmt.Errorf("nothing applied: this would destroy data (%s); add --allow-data-loss if that is intended", strings.Join(losses, "; ")))
		}
		if err := applyAll(ctx, target, generator.Statements(d), stderr); err != nil {
			return fail(err)
		}
		left, err := load(ctx, source, target, patterns)
		if err != nil {
			return fail(fmt.Errorf("applied, but the check afterwards failed: %w", err))
		}
		if !left.Empty() {
			return fail(fmt.Errorf("applied, but differences remain:\n%s", generator.Text(left, false)))
		}
		fmt.Fprintln(stderr, "Applied. Both schemas are equal now.")
	}
	if *ci && !d.Empty() {
		return exitDifferences
	}
	return exitOK
}

func load(ctx context.Context, source, target *introspect.Source, ignore []string) (*diff.Diff, error) {
	want, err := source.Load(ctx, ignore)
	if err != nil {
		return nil, fmt.Errorf("--from: %w", err)
	}
	have, err := target.Load(ctx, ignore)
	if err != nil {
		return nil, fmt.Errorf("--to: %w", err)
	}
	return diff.Compare(want, have), nil
}

func lock(ctx context.Context, target *introspect.Source) error {
	var got *int
	// SHA2 because lock names end at 64 characters. The lock dies with the connection.
	err := target.Conn().QueryRowContext(ctx, "SELECT GET_LOCK(CONCAT('schema-diff:', LEFT(SHA2(DATABASE(), 256), 32)), 0)").Scan(&got)
	if err != nil {
		return fmt.Errorf("take the migration lock: %w", err)
	}
	if got == nil || *got != 1 {
		return errors.New("another schema-diff --apply is running against this database")
	}
	return nil
}

// applyAll runs the statements in order. MySQL commits every DDL statement by
// itself, so a failure leaves the earlier ones in place; running the tool again
// computes what is left.
func applyAll(ctx context.Context, target *introspect.Source, statements []generator.Statement, progress io.Writer) error {
	if _, err := target.Conn().ExecContext(ctx, generator.SessionSQL); err != nil {
		return err
	}
	for i, s := range statements {
		if _, err := target.Conn().ExecContext(ctx, s.SQL); err != nil {
			if ctx.Err() != nil { // the server does not notice that we left
				err = errors.New("interrupted, the server may still finish it")
			}
			return fmt.Errorf("statement %d of %d failed, the %d before it are in effect: %w\n%s", i+1, len(statements), i, err, s.SQL)
		}
		fmt.Fprintf(progress, "[%d/%d] %.70q\n", i+1, len(statements), s.Title)
	}
	return nil
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
