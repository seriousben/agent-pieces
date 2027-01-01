package storage

import (
	"context"
	"testing"
	"testing/fstest"
)

func TestOpenWithMigrates(t *testing.T) {
	fsys := fstest.MapFS{
		"migrations/001_init.sql": &fstest.MapFile{
			Data: []byte("CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL);"),
		},
	}
	db, err := OpenWith(":memory:", fsys, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().ExecContext(ctx, "INSERT INTO notes (body) VALUES (?)", "hello"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.SQL().QueryRowContext(ctx, "SELECT COUNT(*) FROM notes").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("notes = %d, want 1", n)
	}
}
