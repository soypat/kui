package kuidom

import "github.com/soypat/kui"

// ToKey returns the USB HID usage of the key a browser names code (KeyboardEvent.code), which
// does not depend on the keyboard's layout, or zero if kui has no key for it, i.e. keypad keys
// other than Enter, whose text still arrives as text events.
func ToKey(code string) kui.Key {
	if len(code) == 4 && code[:3] == "Key" && code[3] >= 'A' && code[3] <= 'Z' {
		return kui.KeyA + kui.Key(code[3]-'A')
	} else if len(code) == 6 && code[:5] == "Digit" && code[5] >= '1' && code[5] <= '9' {
		return kui.Key1 + kui.Key(code[5]-'1')
	} else if len(code) == 2 && code[0] == 'F' && code[1] >= '1' && code[1] <= '9' {
		return kui.KeyF1 + kui.Key(code[1]-'1')
	}
	switch code {
	case "Digit0":
		return kui.Key0
	case "Enter", "NumpadEnter":
		return kui.KeyEnter
	case "Escape":
		return kui.KeyEscape
	case "Backspace":
		return kui.KeyBackspace
	case "Tab":
		return kui.KeyTab
	case "Space":
		return kui.KeySpace
	case "Minus":
		return kui.KeyMinus
	case "Equal":
		return kui.KeyEqual
	case "BracketLeft":
		return kui.KeyLeftBracket
	case "BracketRight":
		return kui.KeyRightBracket
	case "Backslash":
		return kui.KeyBackslash
	case "Semicolon":
		return kui.KeySemicolon
	case "Quote":
		return kui.KeyApostrophe
	case "Backquote":
		return kui.KeyGrave
	case "Comma":
		return kui.KeyComma
	case "Period":
		return kui.KeyPeriod
	case "Slash":
		return kui.KeySlash
	case "CapsLock":
		return kui.KeyCapsLock
	case "F10":
		return kui.KeyF10
	case "F11":
		return kui.KeyF11
	case "F12":
		return kui.KeyF12
	case "PrintScreen":
		return kui.KeyPrintScreen
	case "ScrollLock":
		return kui.KeyScrollLock
	case "Pause":
		return kui.KeyPause
	case "Insert":
		return kui.KeyInsert
	case "Home":
		return kui.KeyHome
	case "PageUp":
		return kui.KeyPageUp
	case "Delete":
		return kui.KeyDelete
	case "End":
		return kui.KeyEnd
	case "PageDown":
		return kui.KeyPageDown
	case "ArrowRight":
		return kui.KeyArrowRight
	case "ArrowLeft":
		return kui.KeyArrowLeft
	case "ArrowDown":
		return kui.KeyArrowDown
	case "ArrowUp":
		return kui.KeyArrowUp
	case "ControlLeft":
		return kui.KeyLeftCtrl
	case "ShiftLeft":
		return kui.KeyLeftShift
	case "AltLeft":
		return kui.KeyLeftAlt
	case "MetaLeft":
		return kui.KeyLeftSuper
	case "ControlRight":
		return kui.KeyRightCtrl
	case "ShiftRight":
		return kui.KeyRightShift
	case "AltRight":
		return kui.KeyRightAlt
	case "MetaRight":
		return kui.KeyRightSuper
	}
	return 0
}

// ToButton returns the kui button of a browser's button b (MouseEvent.button): left, middle,
// right, back and forward. Others, such as the -1 of events of no button, return [kui.ButtonNone].
func ToButton(b int) kui.PointerButton {
	switch b {
	case 0:
		return kui.ButtonPrimary
	case 1:
		return kui.ButtonTertiary
	case 2:
		return kui.ButtonSecondary
	case 3:
		return kui.ButtonBack
	case 4:
		return kui.ButtonForward
	}
	return kui.ButtonNone
}

// navigates reports whether key k does something in UIs other than type, which browsers have
// uses of their own for: moving the focus, scrolling the page, going back.
func navigates(k kui.Key) bool {
	switch k {
	case kui.KeyEnter, kui.KeyEscape, kui.KeyBackspace, kui.KeyTab, kui.KeyDelete, kui.KeyHome, kui.KeyEnd, kui.KeyPageUp, kui.KeyPageDown,
		kui.KeyArrowLeft, kui.KeyArrowRight, kui.KeyArrowUp, kui.KeyArrowDown:
		return true
	}
	return false
}
