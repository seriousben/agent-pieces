package fileshare

import (
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

// ErrTooLarge: a body or file passed its byte cap.
var ErrTooLarge = errors.New("fileshare: upload too large")

// uploadCapMiddleware bounds an upload body before the multipart parser spools
// it. A declared Content-Length over the cap is refused at once, else the first
// chunk past it, so an oversized body never reaches disk.
func uploadCapMiddleware(max int64, next http.Handler) http.Handler {
	if next == nil {
		return nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		if r.ContentLength > max {
			http.Error(w, "file is too large", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = &cappedBody{rc: r.Body, remaining: max}
		next.ServeHTTP(w, r)
	})
}

// cappedBody fails the read that crosses the cap. The multipart reader surfaces
// the error, and handleUpload maps it to 413.
type cappedBody struct {
	rc        io.ReadCloser
	remaining int64
}

func (c *cappedBody) Read(p []byte) (int, error) {
	if c.remaining <= 0 {
		// The cap is used up. Peek one byte to tell a body that ended exactly at
		// the cap (a normal EOF) from one that keeps going (too large).
		var one [1]byte
		n, err := c.rc.Read(one[:])
		if n > 0 {
			return 0, ErrTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.rc.Read(p)
	c.remaining -= int64(n)
	return n, err
}

func (c *cappedBody) Close() error { return c.rc.Close() }

// Burner remembers spent tickets so an upload link works once: one entry per
// spent ticket, pruned at its expiry, gone with the process like the ticket
// key.
type Burner struct {
	mu   sync.Mutex
	used map[string]time.Time
	now  func() time.Time
}

// NewBurner builds an empty burner.
func NewBurner() *Burner {
	return &Burner{used: map[string]time.Time{}, now: time.Now}
}

// Burn marks token spent until expiry and reports false when it was spent
// before.
func (b *Burner) Burn(token string, expiry time.Time) (ok bool) {
	if b == nil {
		return true
	}
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()
	for tok, exp := range b.used {
		if now.After(exp) {
			delete(b.used, tok)
		}
	}
	if _, seen := b.used[token]; seen {
		return false
	}
	b.used[token] = expiry
	return true
}
