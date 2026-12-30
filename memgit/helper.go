package memgit

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/seriousben/agent-pieces/memgit/memstore"
)

// Helper speaks git's remote helper protocol for mem://<profile>.
//
// Only out carries protocol lines. Every diagnostic is an error Run returns,
// for the caller to print once. Git does the refspec parsing, the fast-forward
// check against the local ref, and the advice; the helper only answers list,
// fetch, and push.
type Helper struct {
	Syncer *Syncer
}

// Run drives one helper session from in to out. Push and fetch commands arrive
// in batches that end with a blank line, and each batch gets one reply
// (gitremote-helpers(7)). Run returns at a blank line outside a batch or at the
// end of input, or with an error on a list or fetch failure: a failed fetch is
// an exit code and a message on stderr, never an `error` line (git ignores that
// reply for fetch). A push the backend or the local repo failed gets git's
// error line and the session goes on; Run returns that failure when the session
// ends.
func (h *Helper) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	// pushErr is the first push that failed for a reason other than a refusal.
	var pushErr error
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	w := bufio.NewWriter(out)
	reply := func(lines ...string) error {
		for _, l := range lines {
			if _, err := fmt.Fprintln(w, l); err != nil {
				return err
			}
		}
		return w.Flush()
	}

	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			return pushErr
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "capabilities":
			if err := reply("fetch", "push", "option", ""); err != nil {
				return err
			}
		case "option":
			name := ""
			if len(fields) > 1 {
				name = fields[1]
			}
			if supportedOption(name) {
				if err := reply("ok"); err != nil {
					return err
				}
			} else if err := reply("unsupported"); err != nil {
				return err
			}
		case "list":
			forPush := len(fields) > 1 && fields[1] == "for-push"
			ptr, err := h.Syncer.List(ctx)
			if err != nil {
				return err
			}
			var lines []string
			if ptr != nil {
				if !forPush {
					// The @ line is what makes git create origin/HEAD.
					lines = append(lines, "@"+memstore.MainRef+" HEAD")
				}
				lines = append(lines, ptr.Tip+" "+memstore.MainRef)
			}
			lines = append(lines, "")
			if err := reply(lines...); err != nil {
				return err
			}
		case "fetch":
			batch, err := readBatch(scanner, fields)
			if err != nil {
				return err
			}
			for _, cmd := range batch {
				if len(cmd) < 3 {
					return fmt.Errorf("fetch needs a sha and a ref: %q", strings.Join(cmd, " "))
				}
				if _, err := h.Syncer.Fetch(ctx, cmd[1], cmd[2]); err != nil {
					return err
				}
			}
			// The reply to a fetch batch is one blank line. An `ok` line makes
			// git warn.
			if err := reply(""); err != nil {
				return err
			}
		case "push":
			batch, err := readBatch(scanner, fields)
			if err != nil {
				return err
			}
			lines := make([]string, 0, len(batch)+1)
			for _, cmd := range batch {
				if len(cmd) < 2 {
					return fmt.Errorf("push needs a refspec: %q", strings.Join(cmd, " "))
				}
				line, err := h.push(ctx, cmd[1])
				if pushErr == nil {
					pushErr = err
				}
				lines = append(lines, line)
			}
			// One status line per ref, then the blank line that ends the reply.
			if err := reply(append(lines, "")...); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported remote helper command %q", fields[0])
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("reading helper commands: %w", err)
	}
	return pushErr
}

// readBatch returns the batch that starts with first: first and every line
// after it up to the blank line that ends the batch, or the end of input. Every
// line of a batch is the same command.
func readBatch(scanner *bufio.Scanner, first []string) ([][]string, error) {
	batch := [][]string{first}
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			return batch, nil
		}
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != first[0] {
			return nil, fmt.Errorf("a %s batch holds %q", first[0], line)
		}
		batch = append(batch, fields)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading helper commands: %w", err)
	}
	return batch, nil
}

// push answers one push refspec with one protocol line: ok <dst>, or
// error <dst> <reason>. A backend or repo failure is also returned: git prints
// its own failed-push line, and the detail stays out of the protocol.
func (h *Helper) push(ctx context.Context, refspec string) (string, error) {
	spec := strings.TrimPrefix(refspec, "+")
	src, dst, ok := strings.Cut(spec, ":")
	if !ok || dst == "" {
		return "error " + refspec + " invalid refspec", nil
	}
	err := h.Syncer.Push(ctx, src, dst)
	if err == nil {
		return "ok " + dst, nil
	}
	var rejected *PushRejected
	if errors.As(err, &rejected) {
		return "error " + dst + " " + sanitizeReason(rejected.Reason), nil
	}
	return "error " + dst + " push failed", err
}

// sanitizeReason keeps a reason on one protocol line.
func sanitizeReason(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	if s == "" {
		return "push failed"
	}
	return s
}

func supportedOption(name string) bool {
	switch name {
	case "progress", "verbosity", "followtags", "cloning", "force":
		return true
	default:
		return false
	}
}
