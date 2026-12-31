package fileshare

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Refusal reasons, distinct so a model can tell a typo from a policy denial: a
// hallucinated path is not a security event.
var (
	ErrNotFound  = errors.New("not found on this session")
	ErrDenied    = errors.New("denied by the delivery policy")
	ErrDirectory = errors.New("path is a directory")
)

// deniedFilePatterns are base-name patterns (filepath.Match syntax) never
// delivered: dotfile secrets, key material, and the credential store. A plain
// name is a pattern matching itself, so both cases share one list.
var deniedFilePatterns = []string{
	".env",
	".env.*",
	".netrc",
	".pgpass",
	"credentials",
	"id_*",
	"*.age",
	"*.pem",
	"*.key",
	"*.p12",
	"*.pfx",
	"*.keystore",
	"*.jks",
}

// FS is the filesystem the policy inspects. A sandbox session supplies one that
// resolves and stats inside its container, so the policy sees the paths the
// agent names. A zero FS means the host filesystem.
type FS struct {
	// Resolve makes a path absolute and follows symlinks.
	Resolve func(ctx context.Context, path string) (string, error)
	// Stat reports whether the path exists and is a directory.
	Stat func(ctx context.Context, path string) (isDir bool, err error)
}

// HostFS resolves and stats on the local filesystem.
func HostFS() FS {
	return FS{
		Resolve: func(_ context.Context, p string) (string, error) {
			abs, err := filepath.Abs(p)
			if err != nil {
				return "", err
			}
			return filepath.EvalSymlinks(abs)
		},
		Stat: func(_ context.Context, p string) (bool, error) {
			info, err := os.Stat(p)
			if err != nil {
				return false, err
			}
			return info.IsDir(), nil
		},
	}
}

// Policy is the delivery path policy: which paths may leave the session. Roots
// are directories always refused (the harness's config, credential, data and
// state directories), because the agent runs beside the secrets that configure
// it.
type Policy struct {
	// Roots are refused, as is everything under them. A ~ root expands to Home.
	Roots []string
	// Home is the user's home directory for ~ expansion and the home denylist.
	// Empty means the process user's home.
	Home string
	// Workspace is the session's own workspace. For a path inside it, a refused
	// root the workspace itself sits under is left out, because a session's
	// workspace can live under the data directory. The name patterns
	// still refuse key material and dotfile secrets, and a lane still refuses a
	// path outside the workspace.
	Workspace string
	// FS inspects paths. Nil means the host filesystem.
	FS FS
}

// Check resolves path and reports whether it may be delivered. It returns the
// resolved path, so a ticket is minted against the symlink's target and cannot
// be retargeted between mint and serve.
func (p Policy) Check(ctx context.Context, path string) (string, error) {
	return p.check(ctx, path, false)
}

// CheckDir reports whether dir may receive an upload: it must be a directory.
func (p Policy) CheckDir(ctx context.Context, dir string) (string, error) {
	return p.check(ctx, dir, true)
}

// check is the body of Check and CheckDir; wantDir picks which refusal a wrong
// kind of entry produces.
func (p Policy) check(ctx context.Context, path string, wantDir bool) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", ErrNotFound
	}
	fs := p.fs()
	resolved, err := fs.Resolve(ctx, p.expand(path))
	if err != nil {
		return "", ErrNotFound
	}
	isDir, err := fs.Stat(ctx, resolved)
	if err != nil {
		return "", ErrNotFound
	}
	if wantDir && !isDir {
		return "", fmt.Errorf("%w: not a directory", ErrNotFound)
	}
	if !wantDir && isDir {
		return "", ErrDirectory
	}
	if p.denied(ctx, resolved) {
		return "", ErrDenied
	}
	return resolved, nil
}

// denied reports whether an already-resolved path is refused. Name patterns run
// first, so a secret in the workspace stays refused. Inside the workspace, a
// refused root the workspace itself sits under is left out; every other root
// still applies, so a home folder inside the workspace stays refused.
func (p Policy) denied(ctx context.Context, resolved string) bool {
	base := filepath.Base(resolved)
	for _, pattern := range deniedFilePatterns {
		if ok, _ := filepath.Match(pattern, base); ok {
			return true
		}
	}
	workspace := p.resolvedWorkspace(ctx)
	inWorkspace := workspace != "" && within(resolved, workspace)
	for _, root := range p.deniedRoots(ctx) {
		// A workspace equal to the root is refused with it: only a workspace
		// strictly inside a root is the carve-out.
		if inWorkspace && workspace != root && within(workspace, root) {
			continue
		}
		if within(resolved, root) {
			return true
		}
	}
	return false
}

// resolvedWorkspace is Workspace resolved by the policy's filesystem, or ""
// when the policy names none.
func (p Policy) resolvedWorkspace(ctx context.Context) string {
	if p.Workspace == "" {
		return ""
	}
	ws, err := p.fs().Resolve(ctx, p.expand(p.Workspace))
	if err != nil {
		return ""
	}
	return ws
}

// deniedRoots is the configured, system and home roots, resolved by the same FS
// as the path they are compared with. A root resolved on the host never matches
// a container path: macOS's /etc is /private/etc on the host, and the
// container's /etc is itself. A root that cannot be resolved keeps its lexical
// form, so a path cannot slip under a directory that does not exist yet.
func (p Policy) deniedRoots(ctx context.Context) []string {
	resolve := p.fs().Resolve
	out := make([]string, 0, len(p.Roots)+len(systemDeniedRoots)+len(homeDeniedSubpaths)+1)
	add := func(root string) {
		if root == "" {
			return
		}
		if resolved, err := resolve(ctx, root); err == nil {
			out = append(out, resolved)
			return
		}
		if abs, err := filepath.Abs(root); err == nil {
			out = append(out, abs)
		}
	}
	for _, r := range p.Roots {
		add(p.expand(r))
	}
	for _, r := range systemDeniedRoots {
		add(r)
	}
	for _, sub := range homeDeniedSubpaths {
		add(filepath.Join(p.home(), sub))
	}
	return out
}

// systemDeniedRoots are refused on every host.
var systemDeniedRoots = []string{
	"/etc",
	"/proc",
	"/sys",
	"/dev",
	"/boot",
	"/root",
	"/var/lib/harness",
}

// homeDeniedSubpaths are refused under the user's home.
var homeDeniedSubpaths = []string{
	".ssh",
	".gnupg",
	".aws",
	".azure",
	".kube",
	".docker",
	".config/gh",
	".config/harness",
	".local/share/harness",
	".local/state/harness",
}

// home is the configured home, else the process user's.
func (p Policy) home() string {
	if p.Home != "" {
		return p.Home
	}
	home, _ := os.UserHomeDir()
	return home
}

// expand applies Home to a ~ path.
func (p Policy) expand(path string) string {
	if !strings.HasPrefix(path, "~") {
		return path
	}
	home := p.home()
	if home == "" {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), string(os.PathSeparator)))
}

// fs is the configured filesystem, or the host's.
func (p Policy) fs() FS {
	if p.FS.Resolve != nil && p.FS.Stat != nil {
		return p.FS
	}
	return HostFS()
}

// within reports whether path is base or sits under it.
func within(path, base string) bool {
	if base == "" {
		return false
	}
	if path == base {
		return true
	}
	return strings.HasPrefix(path, base+string(os.PathSeparator))
}
