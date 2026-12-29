package activity

import "testing"

func TestStoreStarts(t *testing.T) {
	store := NewStore("one", nil)
	store.RunStart(false, 100)
	if got := store.Snapshot().State; got != StateStarting {
		t.Fatalf("state = %q, want %q", got, StateStarting)
	}
}
