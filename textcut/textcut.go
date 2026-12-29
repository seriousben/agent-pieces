// Package textcut truncates display text to a budget without splitting a
// character or counting ANSI escape codes against it.
package textcut

import xansi "github.com/charmbracelet/x/ansi"

// String truncates s to at most width display cells, appending tail when it
// cuts. The tail counts against the budget, so the result never exceeds width.
// A tail too wide to fit is dropped rather than shown alone with no text.
//
// Width counts terminal display cells.
func String(s string, width int, tail string) string {
	if width <= 0 {
		return ""
	}
	if xansi.StringWidth(s) <= width {
		return s
	}
	if tail != "" && xansi.StringWidth(tail) > width {
		return xansi.Truncate(s, width, "")
	}
	return xansi.Truncate(s, width, tail)
}
