package mdsplit

import "testing"

func TestSplitAll(t *testing.T) {
	chunks := SplitAll("# Title\n\nSome prose here.\n\n| a | b |\n| - | - |\n| 1 | 2 |\n", 24)
	if len(chunks) < 2 {
		t.Fatalf("got %d chunks", len(chunks))
	}
	for _, chunk := range chunks {
		if len(chunk) > 24 {
			t.Fatalf("chunk over limit: %q", chunk)
		}
	}
}
