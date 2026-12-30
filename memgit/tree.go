package memgit

// Reading a published memory as files: listing what a commit holds and reading
// one file. Both are git plumbing on a repository BuildBare made, so they run
// bounded like every other git command on it.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrNotInTree reports a path the commit does not hold.
var ErrNotInTree = errors.New("no such file")

// ErrTooLarge reports a file the caller's limit does not cover.
var ErrTooLarge = errors.New("file is too large")

// TreeEntry is one file at a commit: its path and its size in bytes.
type TreeEntry struct {
	Path string
	Size int64
}

// Tree lists the files a commit holds, in git's own order. Only blobs are
// listed: a submodule entry has no content to show.
func (r *Repo) Tree(ctx context.Context, tip string) ([]TreeEntry, error) {
	out, stderr, err := r.git(ctx, nil, "ls-tree", "-r", "-z", "--long", tip)
	if err != nil {
		return nil, fmt.Errorf("git ls-tree: %s: %w", stderrLine(stderr), err)
	}
	entries, err := parseTree(out)
	if err != nil {
		return nil, err
	}
	files := make([]TreeEntry, 0, len(entries))
	for _, e := range entries {
		files = append(files, TreeEntry{Path: e.path, Size: e.size})
	}
	return files, nil
}

// Blob reads the file at path in tip. A file larger than maxBytes is refused
// from the listing alone, before a byte of it is read.
func (r *Repo) Blob(ctx context.Context, tip, path string, maxBytes int64) ([]byte, error) {
	if !treePath(path) {
		return nil, ErrNotInTree
	}
	// The path is matched literally, never as a pathspec or magic.
	out, stderr, err := r.git(ctx, nil, "ls-tree", "-z", "--long", tip, "--", ":(literal)"+path)
	if err != nil {
		return nil, fmt.Errorf("git ls-tree: %s: %w", stderrLine(stderr), err)
	}
	entries, err := parseTree(out)
	if err != nil {
		return nil, err
	}
	if len(entries) != 1 {
		return nil, ErrNotInTree
	}
	if entries[0].size > maxBytes {
		return nil, ErrTooLarge
	}
	body, stderr, err := r.git(ctx, nil, "cat-file", "blob", entries[0].oid)
	if err != nil {
		return nil, fmt.Errorf("git cat-file: %s: %w", stderrLine(stderr), err)
	}
	// The listing's size and the blob's size agreed, so this holds unless the
	// repository changed under the read; a caller's limit is checked anyway.
	if int64(len(body)) > maxBytes {
		return nil, ErrTooLarge
	}
	return body, nil
}

// treePath reports whether path is a plain relative path inside the tree: no
// leading slash, no empty or dot segment, and no "..". A path that is not one
// is not in any tree, and never reaches git.
func treePath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// treeEntry is one parsed ls-tree record. The oid never leaves this file: a
// caller names files by path.
type treeEntry struct {
	path string
	oid  string
	size int64
}

// parseTree reads `git ls-tree -z --long` output: one NUL-terminated record
// per entry, "<mode> <type> <oid> <size>\t<path>". Anything but a blob is
// dropped, so a caller can never ask for a tree or a submodule's content.
func parseTree(out []byte) ([]treeEntry, error) {
	var entries []treeEntry
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		meta, path, ok := strings.Cut(string(rec), "\t")
		if !ok {
			return nil, fmt.Errorf("ls-tree entry without a path: %q", string(rec))
		}
		fields := strings.Fields(meta)
		if len(fields) != 4 {
			return nil, fmt.Errorf("ls-tree entry with %d fields: %q", len(fields), meta)
		}
		if fields[1] != "blob" {
			continue
		}
		// A blob always carries its size; git prints "-" for anything else.
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("ls-tree entry size %q: %w", fields[3], err)
		}
		entries = append(entries, treeEntry{path: path, oid: fields[2], size: size})
	}
	return entries, nil
}
