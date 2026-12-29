package activity

import "sync"

// maxParentWalk bounds the parent fallthrough in Resolve so a malformed parent
// chain (a cycle or a stale session row) terminates instead of looping.
const maxParentWalk = 8

// Registry hands out one Store per session id, so a shared surface never mixes
// sessions. A store lives until the process ends. A session that closes leaks
// its store; the bound is one small struct per session.
type Registry struct {
	// ParentOf, when set, resolves a session's parent session id. Set once at
	// startup; Resolve uses it to find the nearest ancestor that owns a store,
	// so a subagent approval or login raised in a child shows on the parent's
	// surface instead of nowhere.
	ParentOf func(sessionID string) string

	mu     sync.Mutex
	stores map[string]*Store
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{stores: map[string]*Store{}}
}

// Ensure returns the store for sessionID, creating it (with publish) on first
// use. A later Ensure for the same session keeps the existing store and its
// publish seam, so one store per session id is a hard invariant however many
// components ask for it. Nil-safe: a nil registry returns nil.
func (r *Registry) Ensure(sessionID string, publish PublishFunc) *Store {
	if r == nil || sessionID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.stores[sessionID]; ok {
		return s
	}
	s := NewStore(sessionID, publish)
	r.stores[sessionID] = s
	return s
}

// Lookup returns the store for sessionID, or false when none exists. Nil-safe.
func (r *Registry) Lookup(sessionID string) (*Store, bool) {
	if r == nil || sessionID == "" {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.stores[sessionID]
	return s, ok
}

// Resolve returns the store of sessionID, or of the nearest ancestor that owns
// one, or nil when neither does. A caller can use it when a subagent child has
// no store of its own, so the child's request marks the parent waiting instead
// of vanishing. The walk is bounded. Nil-safe.
func (r *Registry) Resolve(sessionID string) *Store {
	if r == nil || sessionID == "" {
		return nil
	}
	id := sessionID
	for range maxParentWalk {
		if s, ok := r.Lookup(id); ok {
			return s
		}
		if r.ParentOf == nil {
			return nil
		}
		parent := r.ParentOf(id)
		if parent == "" || parent == id {
			return nil
		}
		id = parent
	}
	return nil
}
