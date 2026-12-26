package mdsplit

import "strings"

// fenceSpan marks the byte range [start, end) of a fenced code block
// including the opening and closing ``` lines.
type fenceSpan struct {
	start int
	end   int
}

// parseFenceSpans returns the byte ranges of all fenced code blocks in text.
func parseFenceSpans(text string) []fenceSpan {
	var spans []fenceSpan
	lines := strings.SplitAfter(text, "\n")
	offset := 0
	inFence := false
	fenceStart := 0

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if !inFence {
				inFence = true
				fenceStart = offset
			} else {
				spans = append(spans, fenceSpan{start: fenceStart, end: offset + len(line)})
				inFence = false
			}
		}
		offset += len(line)
	}
	// Unclosed fence extends past the end of text.
	if inFence {
		spans = append(spans, fenceSpan{start: fenceStart, end: len(text) + 1})
	}
	return spans
}

// containingFence returns the fence span that contains byte offset pos,
// or false if pos is not inside any fenced code block.
func containingFence(spans []fenceSpan, pos int) (fenceSpan, bool) {
	for _, s := range spans {
		if pos > s.start && pos < s.end {
			return s, true
		}
	}
	return fenceSpan{}, false
}

// FindSplitPoint returns the best byte offset at which to split text,
// given a maximum chunk size of limit bytes.
//
// The heuristics, applied in order:
//  1. Find the last newline before limit as the baseline split.
//  2. If that lands inside a fenced code block, back up to before the fence.
//  3. If that lands inside a markdown table, back up to before the table.
//  4. If a markdown header exists between floor and the candidate, prefer it.
//  5. Floor at limit/4 to prevent pathological backtracking.
func FindSplitPoint(text string, limit int) int {
	if len(text) <= limit {
		return len(text)
	}

	floor := limit / 4
	window := text[:limit]
	spans := parseFenceSpans(window)

	nl := strings.LastIndex(window, "\n")
	if nl < floor {
		// No good newline found; hard split at limit.
		return limit
	}
	best := nl + 1

	// If best lands inside a code fence, back up to before the fence opener.
	if fence, ok := containingFence(spans, best); ok {
		if fence.start >= floor {
			best = fence.start
		} else {
			return limit
		}
	}

	// Check if best lands inside a markdown table. Back up to before
	// the first row.
	best = backUpPastTable(text, best, floor)

	// Prefer splitting just before a header (# line) so it starts the
	// next chunk.
	if headerIdx := findLastHeaderBefore(text, best, floor); headerIdx >= floor {
		if _, inFence := containingFence(spans, headerIdx); !inFence {
			best = headerIdx
		}
	}

	return best
}

// SplitAll splits text into chunks of at most limit bytes each,
// using markdown-aware boundaries.
func SplitAll(text string, limit int) []string {
	if text == "" {
		return nil
	}
	var chunks []string
	for len(text) > 0 {
		chunk := text
		if len(chunk) > limit {
			idx := FindSplitPoint(text, limit)
			chunk, text = text[:idx], text[idx:]
		} else {
			text = ""
		}
		chunks = append(chunks, chunk)
	}
	return chunks
}

// backUpPastTable returns pos unchanged unless it falls inside a run of
// markdown table rows (lines matching |...|). In that case it returns the
// position of the first row, or pos if that would fall below floor.
func backUpPastTable(text string, pos, floor int) int {
	lineStart := strings.LastIndex(text[:pos], "\n")
	if lineStart < 0 {
		lineStart = 0
	} else {
		lineStart++
	}

	line := lineAtOffset(text, lineStart)
	if !isTableRow(line) {
		return pos
	}

	candidate := lineStart
	for candidate > 0 {
		prevStart := strings.LastIndex(text[:candidate-1], "\n")
		if prevStart < 0 {
			prevStart = 0
		} else {
			prevStart++
		}
		prevLine := lineAtOffset(text, prevStart)
		if !isTableRow(prevLine) {
			break
		}
		candidate = prevStart
	}

	if candidate >= floor {
		return candidate
	}
	return pos
}

// findLastHeaderBefore scans backwards from pos looking for a header line
// (starts with #). Returns the byte offset of the start of that line,
// or -1 if none found above floor.
func findLastHeaderBefore(text string, pos, floor int) int {
	search := pos
	for search > floor {
		lineStart := strings.LastIndex(text[:search], "\n")
		if lineStart < 0 {
			break
		}
		lineStart++ // skip \n
		line := lineAtOffset(text, lineStart)
		trimmed := strings.TrimLeft(line, " ")
		if strings.HasPrefix(trimmed, "#") && lineStart >= floor {
			return lineStart
		}
		search = lineStart - 1
	}
	return -1
}

// lineAtOffset returns the content of the line starting at offset,
// up to the next newline (exclusive) or end of text.
func lineAtOffset(text string, offset int) string {
	end := strings.Index(text[offset:], "\n")
	if end < 0 {
		return text[offset:]
	}
	return text[offset : offset+end]
}

// isTableRow reports whether line looks like a markdown table row.
// Requires both leading and trailing | to reduce false positives.
func isTableRow(line string) bool {
	trimmed := strings.TrimSpace(line)
	return len(trimmed) > 1 && trimmed[0] == '|' && trimmed[len(trimmed)-1] == '|'
}
