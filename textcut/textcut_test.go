package textcut

import "testing"

func TestString(t *testing.T) {
	if got := String("hello world", 8, "…"); got != "hello w…" {
		t.Fatalf("String() = %q, want %q", got, "hello w…")
	}
}
