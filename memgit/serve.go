package memgit

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"github.com/seriousben/agent-pieces/memgit/memstore"
)

// Service is a git service a bare repository serves over smart HTTP.
type Service string

const (
	// UploadPack serves a clone or a fetch.
	UploadPack Service = "upload-pack"
	// ReceivePack takes a push.
	ReceivePack Service = "receive-pack"
)

// MaxPushSize bounds one push to a served repository: the pack receive-pack
// reads (receive.maxInputSize), and the size of the objects the push adds,
// inflated (AddedSize), which every later request that reads them pays again.
// A memory push adds kilobytes, and a first push of a whole memory adds tens
// of megabytes.
const MaxPushSize = 64 << 20

// servedMemoryLimit bounds the address space of each git process a served
// repository runs, and of every process git starts, which inherits it. A pack
// states the size of each delta's result, and git allocates that size while it
// unpacks, before any ref or connectivity check: a pack of a few hundred bytes
// can ask for gigabytes. Under the limit the allocation fails and the push is
// refused. A memory with tens of megabytes of history needs under a tenth of
// it, with one thread per git (bareConfig).
//
// The limit is Linux only: macOS does not enforce RLIMIT_AS.
const servedMemoryLimit = 512 << 20

// bareConfig is set on every repository BuildBare makes. Each request's
// repository serves a caller that may send anything, so receive-pack checks
// every object, takes no pack over MaxPushSize, never deletes a ref or moves
// one backward, and never starts a gc that outlives the request. A fetch may
// want any commit main reaches, so a tip that moved between a fetch's two
// requests is still served. Packing and indexing run one thread each: every
// thread's stack and malloc arena counts against servedMemoryLimit.
var bareConfig = [][2]string{
	{"receive.fsckObjects", "true"},
	{"receive.maxInputSize", strconv.Itoa(MaxPushSize)},
	{"receive.denyDeletes", "true"},
	{"receive.denyNonFastForwards", "true"},
	{"receive.autogc", "false"},
	{"gc.auto", "0"},
	{"pack.threads", "1"},
	{"uploadpack.allowReachableSHA1InWant", "true"},
}

// BuildBare makes dir, an existing empty directory, a bare repository holding
// the profile's published memory: main at the published tip, its objects
// fetched with the Syncer (download, open, unbundle). With nothing published
// the repository is empty. It returns the Syncer that publishes from the
// repository and the tip it was built at, "" when nothing was published.
//
// The repository has no hooks: it is made with an empty template. Every git
// command on it, the Syncer's included, runs bounded (servedCommand), with
// dir as its home and temporary directory.
func BuildBare(ctx context.Context, dir, profile string, backend Backend) (*Syncer, string, error) {
	s := &Syncer{Profile: profile, Backend: backend}
	ptr, _, err := s.CurrentPointer(ctx)
	if err != nil {
		return nil, "", err
	}

	repo := &Repo{dir: dir, served: true}
	initArgs := []string{"init", "--quiet", "--bare", "--template=", "--initial-branch=main"}
	if ptr != nil && len(ptr.Tip) == 64 {
		initArgs = append(initArgs, "--object-format=sha256")
	}
	if _, stderr, err := repo.git(ctx, nil, append(initArgs, ".")...); err != nil {
		return nil, "", fmt.Errorf("git init: %s: %w", strings.TrimSpace(stderr), err)
	}
	for _, kv := range bareConfig {
		if _, stderr, err := repo.git(ctx, nil, "config", kv[0], kv[1]); err != nil {
			return nil, "", fmt.Errorf("git config %s: %s: %w", kv[0], strings.TrimSpace(stderr), err)
		}
	}
	s.Repo = repo
	if ptr == nil {
		return s, "", nil
	}

	if err := s.fetchObjects(ctx, ptr); err != nil {
		return nil, "", err
	}
	if _, stderr, err := repo.git(ctx, nil, "update-ref", memstore.MainRef, ptr.Tip); err != nil {
		return nil, "", fmt.Errorf("git update-ref %s: %s: %w", memstore.MainRef, strings.TrimSpace(stderr), err)
	}
	return s, ptr.Tip, nil
}

// stderrLimit bounds the git output an error carries into a log line.
const stderrLimit = 1024

// stderrLine is git's error output as an error carries it: trimmed, and cut
// at stderrLimit.
func stderrLine(stderr string) string {
	msg := strings.TrimSpace(stderr)
	if len(msg) > stderrLimit {
		msg = msg[:stderrLimit] + "..."
	}
	return msg
}

// ServeStateless runs `git <service> --stateless-rpc` on the repository, the
// command git's http-backend runs for one smart HTTP request, with stdin and
// stdout streamed. advertise answers an info/refs request instead: the service
// line smart HTTP puts first, then the refs from --advertise-refs, with no
// input read.
//
// git gets the allowlisted environment every command here gets, never this
// process's, and on a repository BuildBare made it runs bounded
// (servedCommand). ctx must carry a deadline: the input comes from whoever
// sent the request, and a git process it can hold open has to end.
//
// The protocol is version 0: GIT_PROTOCOL is never set, so a client that
// asked for version 2 falls back.
func (r *Repo) ServeStateless(ctx context.Context, service Service, advertise bool, stdin io.Reader, stdout io.Writer) error {
	if service != UploadPack && service != ReceivePack {
		return fmt.Errorf("git service %q is not served", service)
	}
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("serving git needs a deadline")
	}
	args := []string{string(service), "--stateless-rpc"}
	if advertise {
		args = append(args, "--advertise-refs")
		stdin = nil
		if _, err := stdout.Write(append(appendPkt(nil, "# service=git-"+string(service)+"\n"), pktFlush...)); err != nil {
			return fmt.Errorf("writing the service line: %w", err)
		}
	}
	args = append(args, r.dir)
	cmd := r.command(ctx, args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %s: %w", service, stderrLine(stderr.String()), err)
	}
	return nil
}

// AddedSize is the size, inflated, of the objects reachable from tip and not
// from base: what publishing tip adds to a repository at base. An empty base
// counts all of tip's history. The object list streams from rev-list to
// cat-file, and only the running total is held, however many objects a push
// names.
func (r *Repo) AddedSize(ctx context.Context, tip, base string) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	listArgs := []string{"-C", r.dir, "rev-list", "--objects", "--no-object-names", tip}
	if base != "" {
		listArgs = append(listArgs, "--not", base)
	}
	list := r.command(ctx, listArgs...)
	sizes := r.command(ctx, "-C", r.dir, "cat-file", "--batch-check=%(objectsize)")
	var listErr, sizesErr bytes.Buffer
	list.Stderr = &listErr
	sizes.Stderr = &sizesErr
	idsR, idsW, err := os.Pipe()
	if err != nil {
		return 0, fmt.Errorf("listing the added objects: %w", err)
	}
	list.Stdout = idsW
	sizes.Stdin = idsR
	var out io.ReadCloser
	err = list.Start()
	if err == nil {
		// cat-file's output pipe is made only now: a Start that fails, or that
		// never runs, would leave it open.
		if out, err = sizes.StdoutPipe(); err == nil {
			err = sizes.Start()
		}
		if err != nil {
			cancel()
			// The error that matters is cat-file's; rev-list's is the kill.
			_ = list.Wait()
		}
	}
	// The children hold their own ends of the pipe, so one's exit is the
	// other's end of input or broken pipe.
	_ = idsR.Close()
	_ = idsW.Close()
	if err != nil {
		return 0, fmt.Errorf("listing the added objects: %w", err)
	}

	var total int64
	var parseErr error
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		n, err := strconv.ParseInt(lines.Text(), 10, 64)
		if err != nil {
			parseErr = fmt.Errorf("git cat-file printed %q, not a size", lines.Text())
			cancel()
			break
		}
		total += n
	}
	scanErr := lines.Err()
	sizesWait := sizes.Wait()
	listWait := list.Wait()
	switch {
	case parseErr != nil:
		return 0, parseErr
	case listWait != nil:
		return 0, fmt.Errorf("git rev-list: %s: %w", stderrLine(listErr.String()), listWait)
	case sizesWait != nil:
		return 0, fmt.Errorf("git cat-file: %s: %w", stderrLine(sizesErr.String()), sizesWait)
	case scanErr != nil:
		return 0, fmt.Errorf("reading git cat-file: %w", scanErr)
	}
	return total, nil
}

// servedCommand is git with args for a served repository in dir, bounded so
// that a request can neither outlive its deadline nor take the host's memory:
//
//   - On Linux git runs under servedMemoryLimit. /bin/sh sets the limit and
//     execs git, so it holds for git and every process git starts. Every Linux
//     has /bin/sh, NixOS included.
//   - git leads a process group of its own, and a cancel kills the group:
//     the index-pack, unpack-objects, or pack-objects git started dies with
//     it, rather than write in a directory being removed.
//   - HOME and TMPDIR are dir, so nothing git writes lands outside it.
func servedCommand(ctx context.Context, goos, dir string, args []string) *exec.Cmd {
	name, argv := servedArgv(goos, args)
	cmd := exec.CommandContext(ctx, name, argv...) //nolint:gosec // G204: fixed programs, git's args without a shell
	cmd.WaitDelay = gitWaitDelay
	cmd.Env = gitEnv(dir, dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killGroup(cmd.Process) }
	return cmd
}

// servedArgv is the program and arguments that run git with args on goos: on
// Linux a shell that sets servedMemoryLimit and replaces itself with git
// ($0), elsewhere git itself.
func servedArgv(goos string, args []string) (string, []string) {
	if goos != "linux" {
		return "git", args
	}
	limit := "ulimit -v " + strconv.Itoa(servedMemoryLimit>>10) + ` && exec "$0" "$@"`
	return "/bin/sh", append([]string{"-c", limit, "git"}, args...)
}

// killGroup kills the process group p leads. A group already gone is done.
func killGroup(p *os.Process) error {
	if p == nil {
		return os.ErrProcessDone
	}
	if err := syscall.Kill(-p.Pid, syscall.SIGKILL); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}
