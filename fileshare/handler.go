package fileshare

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
	"time"

	"github.com/seriousben/agent-pieces/fileshare/sharelog"
)

// HandlerDeps wires the HTTP routes to the process. OpenFile and StoreFile are
// the only session-storage seams, so the handler tests without Docker.
type HandlerDeps struct {
	Issuer *Issuer
	// PolicyAt returns the download policy for one session, bound to that
	// session's own filesystem: a sandbox ticket carries a container path, which
	// the host cannot resolve. Nil means no policy, for tests only.
	PolicyAt func(ctx context.Context, sessionID string) Policy

	// UploadPolicyAt returns the policy for an upload's target directory. It is
	// separate from PolicyAt because the two paths are in different filesystems:
	// the lane writes an upload into the session's workspace on the host, which
	// is what the container mounts, so a put ticket names a host directory even
	// for a sandboxed session. Nil falls back to PolicyAt.
	UploadPolicyAt func(ctx context.Context, sessionID string) Policy

	// SessionLive reports whether a session is still open. A ticket for a
	// closed session answers 410 regardless of its expiry.
	SessionLive func(ctx context.Context, sessionID string) bool

	// OpenFile streams a shared file out of the session and reports its size.
	// path is the resolved absolute path the ticket carries. The caller closes
	// the reader; the context cancels the read.
	OpenFile func(ctx context.Context, sessionID, path string) (io.ReadCloser, int64, error)

	// StoreFile writes an upload into the session and returns the final path.
	// dir is the resolved directory the ticket carries. StoreFile alone decides
	// the final name, so the route and the writer cannot disagree.
	StoreFile func(ctx context.Context, sessionID, dir, name string, data io.Reader, maxBytes int64) (string, error)

	// Dispatch re-enters the session with one synthetic prompt naming the file.
	// Nil leaves the upload without a turn; the file still lands.
	Dispatch func(sessionID, prompt string) error

	// Burn makes an upload link single use. Spent before the body is read, so a
	// replay answers 410 and costs no upload.
	Burn func(ticket string, expiresAt time.Time) bool

	// Observe records one thing this route family did: a download served, an
	// upload stored, or a refusal with its class. Nil records nothing.
	//
	// Profile is empty here: a ticket names a session, and the caller that
	// minted it records the profile on its own row. A served download is the
	// event that says whether the person actually opened the link.
	Observe func(ctx context.Context, e sharelog.Event)
}

// observe records one event when the caller wired an observer.
func (d HandlerDeps) observe(ctx context.Context, e sharelog.Event) {
	if d.Observe != nil {
		d.Observe(ctx, e)
	}
}

// downloadRefusal names the class of a ticket or path refusal.
func downloadRefusal(err error) string {
	switch {
	case errors.Is(err, ErrExpired):
		return sharelog.ReasonExpired
	case errors.Is(err, ErrWrongDirection):
		return sharelog.ReasonWrongDirection
	case errors.Is(err, ErrDenied):
		return sharelog.ReasonPolicy
	case errors.Is(err, ErrTooLarge):
		return sharelog.ReasonTooLarge
	case errors.Is(err, ErrNotFound):
		return sharelog.ReasonNotFound
	default:
		return sharelog.ReasonInvalid
	}
}

const (
	// MaxServeBytes caps a shared file.
	MaxServeBytes = 50 * 1024 * 1024
	// MaxUploadBytes caps an upload body, plus maxUploadSlack for the multipart
	// headers and closing boundary.
	MaxUploadBytes = 50 * 1024 * 1024
	maxUploadSlack = 64 * 1024
)

// Routes serves both file routes with the upload body cap in front:
//
//	GET  /f/<ticket>/<name>   download a shared file
//	GET  /u/<ticket>          upload page
//	POST /u/<ticket>          accept one upload
//
// Mount it on the mux already behind the tailnet login allowlist, so there is
// no second gate to keep in step.
func Routes(deps HandlerDeps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /f/{ticket}/{$}", deps.handleDownload)
	mux.HandleFunc("GET /f/{ticket}/{name...}", deps.handleDownload)
	mux.HandleFunc("GET /u/{ticket}", deps.handleUploadPage)
	mux.HandleFunc("POST /u/{ticket}", deps.handleUpload)
	return uploadCapMiddleware(MaxUploadBytes+maxUploadSlack, mux)
}

// notDeliverable is the one answer a person gets for a path the lane refuses,
// whether the serve-time policy or the open refused it.
const notDeliverable = "file is not deliverable"

// openError maps a failed open to a status. A refusal (a path that leaves the
// session's workspace) reads as the policy's does; anything else is a file that
// is gone or cannot be read.
func openError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrDenied) {
		http.Error(w, notDeliverable, http.StatusForbidden)
		return
	}
	http.Error(w, "file unavailable", http.StatusNotFound)
}

// ticketError maps a verification failure to a status. The body names the reason
// class, never the ticket.
func ticketError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrExpired), errors.Is(err, ErrWrongDirection):
		http.Error(w, "link expired", http.StatusGone)
	default:
		http.Error(w, "invalid link", http.StatusForbidden)
	}
}

// downloadHeaders sets the response headers for a served file. Nothing on this
// origin renders: `attachment`, `nosniff`, and a CSP that allows nothing.
func downloadHeaders(w http.ResponseWriter, name string) {
	h := w.Header()
	h.Set("Content-Type", contentTypeFor(name))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
}

// handleDownload serves GET /f/<ticket>/<name>. The ticket is the capability;
// the name segment is decorative, so an edited link still downloads the claim's
// name.
func (d HandlerDeps) handleDownload(w http.ResponseWriter, r *http.Request) {
	refuse := func(session, path, reason string, err error) {
		d.observe(r.Context(), sharelog.Event{
			Kind: sharelog.KindDownload, Session: session, Detail: path,
			Outcome: sharelog.OutcomeRefused, Reason: reason,
		})
		if err != nil {
			slog.Warn("fileshare: download refused",
				"session", session, "reason", reason, "error", err)
		}
	}
	claims, err := d.Issuer.Verify(r.PathValue("ticket"))
	if err != nil {
		refuse("", "", downloadRefusal(err), nil)
		ticketError(w, err)
		return
	}
	if claims.Dir != DirGet {
		refuse(claims.SessionID, claims.Path, downloadRefusal(ErrWrongDirection), nil)
		ticketError(w, ErrWrongDirection)
		return
	}
	if d.SessionLive != nil && !d.SessionLive(r.Context(), claims.SessionID) {
		refuse(claims.SessionID, claims.Path, sharelog.ReasonSessionClosed, nil)
		http.Error(w, "session closed", http.StatusGone)
		return
	}
	// Re-check at serve time: a path denied after the ticket was minted must not
	// be served. The check runs in the session's filesystem, so a container path
	// resolves where the agent named it.
	if _, err := d.policyFor(r.Context(), claims.SessionID).Check(r.Context(), claims.Path); err != nil {
		refuse(claims.SessionID, claims.Path, downloadRefusal(err), err)
		http.Error(w, notDeliverable, http.StatusForbidden)
		return
	}

	rc, size, err := d.OpenFile(r.Context(), claims.SessionID, claims.Path)
	if err != nil {
		refuse(claims.SessionID, claims.Path, downloadRefusal(err), err)
		openError(w, err)
		return
	}
	defer func() { _ = rc.Close() }()

	if size > MaxServeBytes {
		refuse(claims.SessionID, claims.Path, sharelog.ReasonTooLarge, nil)
		http.Error(w, "file is too large to share", http.StatusRequestEntityTooLarge)
		return
	}

	downloadHeaders(w, claims.Name)
	// mime.FormatMediaType gives RFC 6266 for free: a quoted ASCII name, or
	// filename*=utf-8''… when the name needs encoding.
	w.Header().Set("Content-Disposition",
		mime.FormatMediaType("attachment", map[string]string{"filename": claims.Name}))
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	written, copyErr := io.Copy(w, rc)
	// The served row carries the bytes the person actually received, so an
	// interrupted transfer reads as a short one rather than as a success.
	d.observe(r.Context(), sharelog.Event{
		Kind: sharelog.KindDownload, Session: claims.SessionID, Detail: claims.Path,
		Outcome: sharelog.OutcomeServed, Bytes: written,
	})
	if copyErr != nil && !errors.Is(copyErr, context.Canceled) {
		// The status line is already sent, so log the boundary and stop.
		slog.Warn("fileshare: streaming shared file interrupted",
			"session", claims.SessionID, "bytes", written, "error", copyErr)
	}
}

// uploadPolicyFor returns the policy an upload target is judged by, which is
// the session's own only when no separate host policy was wired.
func (d HandlerDeps) uploadPolicyFor(ctx context.Context, sessionID string) Policy {
	if d.UploadPolicyAt != nil {
		return d.UploadPolicyAt(ctx, sessionID)
	}
	return d.policyFor(ctx, sessionID)
}

// policyFor returns the session's policy, or an empty one when none is wired.
func (d HandlerDeps) policyFor(ctx context.Context, sessionID string) Policy {
	if d.PolicyAt == nil {
		return Policy{}
	}
	return d.PolicyAt(ctx, sessionID)
}

// contentTypeFor guesses a MIME type from the name. Only a hint: the response is
// always an attachment, so a wrong guess costs nothing.
func contentTypeFor(name string) string {
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}
