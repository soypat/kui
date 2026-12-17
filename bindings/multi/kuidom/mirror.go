package kuidom

import (
	"unicode/utf8"

	"github.com/soypat/kui"
)

// autocomplete returns the type of the <input> of a text, and its autocomplete attribute, which tells
// password managers what to fill it with.
func autocomplete(p kui.TextPurpose) (kind, token string) {
	switch p {
	case kui.PurposeUsername:
		return "text", "username"
	case kui.PurposePassword:
		return "password", "current-password"
	case kui.PurposeNewPassword:
		return "password", "new-password"
	case kui.PurposeOneTimeCode:
		return "text", "one-time-code"
	}
	return "text", "off"
}

// Fields of credentials are transparent and over what the UI paints for them. Password managers do not
// fill those of no opacity, which is how pages trick users into filling what they do not see, nor
// those the pointer does not reach.
const (
	credentialClass = "kuidom-credential"
	credentialStyle = "outline:0;background:transparent;color:transparent;-webkit-text-fill-color:transparent;caret-color:transparent;" +
		"pointer-events:auto;cursor:inherit;" +
		"transition:background-color 1s 1000000s;" // Browsers color what they fill, over any other style, but not before this delay.
	// credentialRules are for what the style of an element cannot change: the color of the selection,
	// and a button of Edge to show the password.
	credentialRules = "." + credentialClass + "::selection{background:transparent;color:transparent}" +
		"." + credentialClass + "::-ms-reveal{display:none}"
	// formStyle makes fields be within the element, as the UI is.
	formStyle = "position:absolute;left:0;top:0;width:100%;height:100%;margin:0;border:0;padding:0;z-index:1;pointer-events:none;overflow:hidden;overflow:clip"
)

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
