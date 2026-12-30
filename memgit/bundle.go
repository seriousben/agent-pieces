// Package memgit turns a local git clone into a memory remote: it builds and
// unbundles full-history bundles, runs the memory sync loop, speaks git's
// remote helper protocol, and serves a bare repository over git's smart HTTP
// protocol.
//
// The pointer CAS is the only serializer. Ancestry is checked in the clone and
// only produces a good error; it is never the guard.
package memgit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// gitWaitDelay bounds how long a command may hold the pipes after its context
// ends.
const gitWaitDelay = 5 * time.Second

// commandEnv is the whole environment of a git command, built from an
// allowlist and never from this process's environment. The process that runs
// these commands can hold credentials (the age identity, tokens, credential
// config in GIT_CONFIG_KEY_*), and none of them belongs in git. Git also sets
// repository variables when it runs the helper, GIT_DIR=.git relative to its
// own working directory among them; every command here names its repository
// with -C, so it takes none of them.
//
// The rest keeps a command from stopping for a person and from reading any git
// config but the repository's own: HOME is a directory with no person's
// config, and the system and global config files are off.
func commandEnv() []string {
	return gitEnv(os.TempDir(), os.Getenv("TMPDIR"))
}

// gitEnv is commandEnv with HOME at home and TMPDIR at tmpdir, none when "".
func gitEnv(home, tmpdir string) []string {
	env := []string{
		"HOME=" + home,
		"LC_ALL=C",
		"GIT_TERMINAL_PROMPT=0",
		"SSH_ASKPASS_REQUIRE=never",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ATTR_NOSYSTEM=1",
	}
	if path := os.Getenv("PATH"); path != "" {
		env = append(env, "PATH="+path)
	}
	if tmpdir != "" {
		env = append(env, "TMPDIR="+tmpdir)
	}
	return env
}

// Repo is a local git repository the helper operates on.
type Repo struct {
	dir string
	// served marks a repository BuildBare made to answer one request of the
	// memory remote, whose git runs bounded (servedCommand).
	served bool
}

// Open checks that dir is a git repository and returns a handle. dir may be a
// worktree or a git directory (GIT_DIR).
func Open(ctx context.Context, dir string) (*Repo, error) {
	if dir == "" {
		return nil, errors.New("no git directory")
	}
	r := &Repo{dir: dir}
	if _, _, err := r.git(ctx, nil, "rev-parse", "--git-dir"); err != nil {
		return nil, fmt.Errorf("%q is not a git repository: %w", dir, err)
	}
	return r, nil
}

// Dir is the repository directory.
func (r *Repo) Dir() string { return r.dir }

// LocalTip resolves ref to a commit id.
func (r *Repo) LocalTip(ctx context.Context, ref string) (string, error) {
	out, _, err := r.git(ctx, nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("ref %s has no commit: %w", ref, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// HasCommit reports whether tip is present as a commit object locally.
func (r *Repo) HasCommit(ctx context.Context, tip string) (bool, error) {
	_, _, err := r.git(ctx, nil, "cat-file", "-e", tip+"^{commit}")
	if err == nil {
		return true, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false, err
	}
	return false, nil
}

// IsAncestor reports whether ancestor is reachable from descendant.
func (r *Repo) IsAncestor(ctx context.Context, ancestor, descendant string) (bool, error) {
	_, stderr, err := r.git(ctx, nil, "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("git merge-base --is-ancestor: %s: %w", strings.TrimSpace(stderr), err)
}

// CreateBundle returns a full-history git bundle of ref, streamed to stdout by
// git. An empty repository is refused by git, which is correct: a first
// publish always has a commit.
func (r *Repo) CreateBundle(ctx context.Context, ref string) ([]byte, error) {
	out, stderr, err := r.git(ctx, nil, "bundle", "create", "-", ref)
	if err != nil {
		return nil, fmt.Errorf("git bundle create %s: %s: %w", ref, strings.TrimSpace(stderr), err)
	}
	return out, nil
}

// Unbundle adds the bundle's objects to the local repository without moving any
// ref: `git bundle unbundle` prints the ref it would move and moves nothing.
func (r *Repo) Unbundle(ctx context.Context, bundle []byte) error {
	_, stderr, err := r.git(ctx, bundle, "bundle", "unbundle", "/dev/stdin")
	if err != nil {
		return fmt.Errorf("git bundle unbundle: %s: %w", strings.TrimSpace(stderr), err)
	}
	return nil
}

func (r *Repo) git(ctx context.Context, stdin []byte, args ...string) ([]byte, string, error) {
	cmd := r.command(ctx, append([]string{"-C", r.dir}, args...)...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), stderr.String(), err
	}
	return stdout.Bytes(), stderr.String(), nil
}

// command is git with args, on this repository's terms: a served repository's
// git runs bounded (servedCommand), any other with commandEnv.
func (r *Repo) command(ctx context.Context, args ...string) *exec.Cmd {
	if r.served {
		return servedCommand(ctx, runtime.GOOS, r.dir, args)
	}
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // G204: fixed git binary, args without a shell
	cmd.WaitDelay = gitWaitDelay
	cmd.Env = commandEnv()
	return cmd
}
