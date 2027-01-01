# storage

Opens a SQLite database from numbered migration files, with one pinned connection and file locks that another open in the same process cannot drop.

## Open a database and apply its migrations

```go
package main

import (
	"context"
	"embed"
	"log"

	"github.com/seriousben/agent-pieces/storage"
)

//go:embed migrations/*.sql
var migrations embed.FS

func main() {
	// Every numbered file in migrations/ is applied in order and recorded by
	// version: 001_init.sql is version 1. Two files with the same version are
	// an error, because the second would be skipped silently.
	db, err := storage.OpenWith("state/app.db", migrations, "migrations")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	if err := db.Migrate(context.Background()); err != nil {
		log.Fatal(err)
	}

	// The pool holds one connection, so concurrent writes queue instead of
	// failing with SQLITE_BUSY. That also makes ":memory:" a single database.
	_, err = db.SQL().Exec("INSERT INTO notes (body) VALUES (?)", "hello")
	log.Println(err)
}
```

## Open an in-memory database for a test

```go
db, err := storage.OpenWith(":memory:", migrations, "migrations")
if err != nil {
	t.Fatal(err)
}
defer db.Close()
```
