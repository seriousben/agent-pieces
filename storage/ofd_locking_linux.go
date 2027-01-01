//go:build linux

package storage

import (
	"errors"
	"log/slog"

	"modernc.org/sqlite"
)

// enableOFDLocking opts the process into Linux OFD (Open File Description)
// locks for SQLite database files. POSIX record locks, the default, belong to
// the (process, inode) pair and are dropped by any close(2) of any descriptor
// for the same file: a library hashing the database file with os.Open would
// strip SQLite's transaction locks and leave the database unprotected against
// other processes. OFD locks belong to the open file description and survive
// such closes.
//
// The call is process-wide and must happen before the first database file
// lock; the mode freezes at the first lock attempt. Errors are logged at Warn
// and the process keeps POSIX locks: OFD is a hardening, not a requirement.
func enableOFDLocking() {
	if _, err := sqlite.OFDLocking(true); err != nil {
		if errors.Is(err, sqlite.ErrOFDLockingTooLate) {
			// A concurrent Open took the process's first lock before this call,
			// so the mode is frozen. If that lock was POSIX, the process runs
			// without the hardening and we want that visible.
			slog.Warn("sqlite OFD locking already frozen at first lock",
				"enabled", sqlite.OFDLockingEnabled())
			return
		}
		slog.Warn("sqlite OFD locking unavailable, using POSIX locks", "error", err)
	}
}
