package kuidom

import "unicode/utf8"

// edit returns the change that made old into text: bytes [start, end) of old became ins. caret
// is the offset of the caret in text, after what was inserted, which tells which of two equal
// letters is the new one.
func edit(old, text string, caret int) (start, end int, ins string) {
	tail := len(text) - caret
	if tail > len(old) || old[len(old)-tail:] != text[caret:] { // The caret is not after the change.
		most := min(len(old), len(text))
		for tail = 0; tail < most && old[len(old)-1-tail] == text[len(text)-1-tail]; tail++ {
		}
		for tail > 0 && !utf8.RuneStart(text[len(text)-tail]) {
			tail--
		}
	}
	end, caret = len(old)-tail, len(text)-tail
	for start < min(end, caret) && old[start] == text[start] {
		start++
	}
	for start > 0 && (start < end && !utf8.RuneStart(old[start]) || start < caret && !utf8.RuneStart(text[start])) {
		start--
	}
	return start, end, text[start:caret]
}

// units returns the length of s in UTF-16 units, which browsers count in.
func units(s string) (n int) {
	for _, r := range s {
		n++
		if r >= 0x10000 {
			n++
		}
	}
	return n
}

// offset returns the length in bytes of the first n UTF-16 units of s.
func offset(s string, n int) int {
	for i, r := range s {
		if n <= 0 {
			return i
		}
		n--
		if r >= 0x10000 {
			n--
		}
	}
	return len(s)
}

// cut returns the first limit bytes of s, or fewer not to cut a rune.
func cut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	n := max(limit, 0)
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
