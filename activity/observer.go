package activity

import "sync"

// Observer is a queued-count writer. An overflow queue notifies one Observer
// on every mutation that changes its length; the Observer forwards the count to
// the session's store. The store can be bound after the queue is built.
type Observer struct {
	mu    sync.Mutex
	store *Store
}

// NewObserver returns an unbound observer. Publish is a no-op until Bound.
func NewObserver() *Observer { return &Observer{} }

// Bound binds the store the observer writes to. A later call replaces the
// binding, so a handle that switches session rebinds. Nil is a valid no-op
// (a surface with no store keeps its queue working, unobserved).
func (o *Observer) Bound(store *Store) {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.store = store
	o.mu.Unlock()
}

// Publish records the overflow length on the bound store. Safe to call before
// Bound and concurrently; a no-op with no store.
func (o *Observer) Publish(n int) {
	if o == nil {
		return
	}
	o.mu.Lock()
	s := o.store
	o.mu.Unlock()
	s.SetQueued(n)
}

// Store returns the bound store, or nil.
func (o *Observer) Store() *Store {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.store
}
