//go:build !linux

package storage

// enableOFDLocking is a no-op outside Linux: OFD locks do not exist there and
// the POSIX default applies. See ofd_locking_linux.go for the rationale.
func enableOFDLocking() {}
