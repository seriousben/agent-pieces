package event

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// SanitizeApprovalValue flattens an untrusted value for an approval prompt so
// it cannot add a line, a label, or a terminal escape to the prompt on any
// channel. A caller applies it where it builds labels and request fields, and
// each channel applies it again where it renders the prompt, so values that
// reach a channel by another path are covered too.
//
// Rules, in order:
//   - A CSI escape sequence (ESC [ ... final byte) is removed: it only styles
//     or moves the cursor. Any other ESC, every C0 and C1 control (newline,
//     CR, and tab included), DEL, every Unicode format character (bidi
//     overrides and isolates, zero-width characters, tag characters), and the
//     line and paragraph separators become a space. The text after a non-CSI
//     ESC stays visible, so nothing the request carries is hidden.
//   - Runs of spaces collapse to one, and the result is trimmed.
//   - Characters that carry prompt structure are replaced: a backtick (a
//     markdown code span) becomes ', a box-drawing or block-element character
//     (a table border or status marker) becomes -, the label separator →
//     becomes ->, and a leading > (a markdown quote) becomes ›. Quotes are
//     kept: no renderer wraps a value in quotes.
//   - Invalid UTF-8 becomes U+FFFD.
//   - The result is clipped to maxRunes runes plus an ellipsis, never inside
//     a rune. maxRunes <= 0 disables clipping.
func SanitizeApprovalValue(s string, maxRunes int) string {
	var b strings.Builder
	written := 0
	pendingSpace := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == '\x1b' && i < len(s) && s[i] == '[' {
			i = skipCSI(s, i+1)
			continue
		}
		if isApprovalSpace(r) {
			pendingSpace = true
			continue
		}
		if maxRunes > 0 && written > maxRunes {
			// Enough is written to know the value is clipped below.
			break
		}
		if pendingSpace && b.Len() > 0 {
			b.WriteByte(' ')
			written++
		}
		pendingSpace = false
		switch {
		case r == '`':
			b.WriteByte('\'')
		case r == '→':
			b.WriteString("->")
			written++
		case r >= 0x2500 && r <= 0x259f:
			b.WriteByte('-')
		case r == '>' && b.Len() == 0:
			b.WriteRune('›')
		default:
			b.WriteRune(r)
		}
		written++
	}

	out := b.String()
	if maxRunes <= 0 || written <= maxRunes {
		return out
	}
	cut := 0
	for range maxRunes {
		_, size := utf8.DecodeRuneInString(out[cut:])
		cut += size
	}
	return strings.TrimRight(out[:cut], " ") + "…"
}

// isApprovalSpace reports whether r is flattened to a space: an ordinary
// space, a C0 or C1 control or DEL, a Unicode format character, or a line or
// paragraph separator.
func isApprovalSpace(r rune) bool {
	return r == ' ' || r < 0x20 || (r >= 0x7f && r <= 0x9f) ||
		unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

// skipCSI returns the index just past the CSI sequence whose parameter bytes
// start at i. A sequence cut short by a byte outside the CSI grammar ends
// there, so that byte is still sanitized on its own.
func skipCSI(s string, i int) int {
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x3f {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
		i++
	}
	return i
}
