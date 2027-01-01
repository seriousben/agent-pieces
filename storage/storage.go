package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

// DB wraps a SQLite database connection.
type DB struct {
	db *sql.DB
	// migrations is the caller's set, the one Migrate applies.
	migrations    fs.FS
	migrationsDir string
}

// OpenWith opens or creates a SQLite database at path, whose schema is the
// numbered migrations in fsys/dir, starting at 001. Use ":memory:" for an
// in-memory database (testing).
//
// The path is normalized to a file: URI so the modernc driver accepts DSN
// query parameters. _dqs=0 disables SQLite's double-quoted-string-literal
// compatibility quirk: a double-quoted identifier that fails to resolve
// raises a parse error instead of silently falling back to a string
// literal, which is a footgun that can mask column-name typos in queries.
func OpenWith(path string, fsys fs.FS, dir string) (*DB, error) {
	if fsys == nil {
		return nil, errors.New("opening sqlite: no migrations filesystem")
	}
	enableOFDLocking()

	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, fmt.Errorf("opening sqlite %s: %w", path, err)
	}

	// Pin the pool to a single connection, so concurrent writes queue in this
	// process instead of failing with SQLITE_BUSY. That also makes ":memory:"
	// a single database, since each connection gets its own.
	db.SetMaxOpenConns(1)

	// Verify the connection works.
	if err := db.PingContext(context.Background()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("pinging sqlite %s: %w", path, err)
	}

	pragmas := []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA foreign_keys=ON",
		"PRAGMA busy_timeout=5000",
		"PRAGMA wal_autocheckpoint=100",
	}
	for _, p := range pragmas {
		if _, err := db.ExecContext(context.Background(), p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("setting pragma %q: %w", p, err)
		}
	}

	return &DB{
		db:            db,
		migrations:    fsys,
		migrationsDir: dir,
	}, nil
}

// sqliteDSN converts a plain filesystem path (or ":memory:") into a
// file: URI DSN understood by the modernc driver, and appends _dqs=0 (see
// OpenWith for rationale). A path that already looks like a file: URI or carries
// a query string is left untouched except for merging _dqs when absent.
func sqliteDSN(path string) string {
	if path == ":memory:" {
		return "file::memory:?_dqs=0"
	}
	if strings.HasPrefix(path, "file:") {
		// Already a URI; only ensure _dqs is set.
		return withDQS(path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path // fall back to the raw path; sql.Open will surface any error
	}
	return withDQS("file:" + abs)
}

// withDQS appends _dqs=0 to a DSN that may or may not already carry a query
// string, preserving any existing parameters.
func withDQS(dsn string) string {
	if strings.Contains(dsn, "_dqs=") {
		return dsn // caller already chose a DQS mode; respect it
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "_dqs=0"
}

// Close closes the database connection.
func (d *DB) Close() error {
	return d.db.Close()
}

// migration is one numbered .sql file, applied once and recorded by version.
type migration struct {
	version int
	name    string
	sql     string
}

// loadMigrationsFrom reads, parses, and orders the migrations in fsys/dir. It
// takes any filesystem, so the duplicate guard is testable without adding a bad
// file to a real set. Two files with the same version are an error:
// schema_migrations records only the version, so the second would be skipped
// without any sign, and which one was skipped would depend on file order.
func loadMigrationsFrom(fsys fs.FS, dir string) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("reading migrations dir: %w", err)
	}

	var migrations []migration
	seen := make(map[int]string, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}

		// Parse version from filename: 001_init.sql -> 1
		parts := strings.SplitN(e.Name(), "_", 2)
		if len(parts) < 2 {
			continue
		}
		version, err := strconv.Atoi(parts[0])
		if err != nil {
			continue
		}
		if prev, ok := seen[version]; ok {
			return nil, fmt.Errorf("duplicate migration version %d: %s and %s", version, prev, e.Name())
		}
		seen[version] = e.Name()

		data, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("reading migration %s: %w", e.Name(), err)
		}

		migrations = append(migrations, migration{
			version: version,
			name:    e.Name(),
			sql:     string(data),
		})
	}

	sort.Slice(migrations, func(i, j int) bool {
		return migrations[i].version < migrations[j].version
	})
	return migrations, nil
}

// Migrate applies every unapplied migration file in order.
func (d *DB) Migrate(ctx context.Context) error {
	// Ensure schema_migrations table exists: we need it before we can check
	// which migrations have been applied.
	if _, err := d.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f','now'))
	)`); err != nil {
		return fmt.Errorf("creating schema_migrations: %w", err)
	}

	migrations, err := loadMigrationsFrom(d.migrations, d.migrationsDir)
	if err != nil {
		return err
	}

	// Apply unapplied migrations.
	for _, m := range migrations {
		var count int
		err := d.db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM schema_migrations WHERE version = ?", m.version,
		).Scan(&count)
		if err != nil {
			return fmt.Errorf("checking migration %d: %w", m.version, err)
		}
		if count > 0 {
			continue
		}

		tx, err := d.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("beginning transaction for migration %d: %w", m.version, err)
		}

		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("applying migration %s: %w", m.name, err)
		}

		if _, err := tx.ExecContext(ctx,
			"INSERT INTO schema_migrations (version) VALUES (?)", m.version,
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("recording migration %d: %w", m.version, err)
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("committing migration %d: %w", m.version, err)
		}
	}

	return nil
}

// SQL returns the underlying *sql.DB for direct queries.
func (d *DB) SQL() *sql.DB {
	return d.db
}
