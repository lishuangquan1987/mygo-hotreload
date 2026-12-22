package hostlib

import "github.com/egoist/mygo/ui"

// keyFor maps a DOM KeyboardEvent.key name to a mygo key code. Named keys
// have their own table; printable one-rune keys are mapped by position in
// mygo's Key enum, NOT by their ASCII value (KeyA is 50, not 'A').
func keyFor(name string) (ui.Key, bool) {
	if k, ok := namedKeys[name]; ok {
		return k, true
	}
	runes := []rune(name)
	if len(runes) != 1 {
		return 0, false
	}
	r := runes[0]
	switch {
	case r >= 'a' && r <= 'z':
		return ui.KeyA + ui.Key(r-'a'), true
	case r >= 'A' && r <= 'Z':
		return ui.KeyA + ui.Key(r-'A'), true
	case r >= '0' && r <= '9':
		return ui.Key0 + ui.Key(r-'0'), true
	}
	switch r {
	case '_':
		return ui.KeyMinus, true
	case '-':
		return ui.KeyMinus, true
	case '=', '+':
		return ui.KeyEqual, true
	case '<':
		return ui.KeyComma, true
	case ',':
		return ui.KeyComma, true
	case '>':
		return ui.KeyPeriod, true
	case '.':
		return ui.KeyPeriod, true
	case '?':
		return ui.KeySlash, true
	case '/':
		return ui.KeySlash, true
	case ':':
		return ui.KeySemicolon, true
	case ';':
		return ui.KeySemicolon, true
	case '"':
		return ui.KeyQuote, true
	case '\'':
		return ui.KeyQuote, true
	case '{':
		return ui.KeyBracketLeft, true
	case '[':
		return ui.KeyBracketLeft, true
	case '}':
		return ui.KeyBracketRight, true
	case ']':
		return ui.KeyBracketRight, true
	case '|':
		return ui.KeyBackslash, true
	case '\\':
		return ui.KeyBackslash, true
	case '~':
		return ui.KeyBackquote, true
	case '`':
		return ui.KeyBackquote, true
	}
	switch r {
	case '!':
		return ui.Key1, true
	case '@':
		return ui.Key2, true
	case '#':
		return ui.Key3, true
	case '$':
		return ui.Key4, true
	case '%':
		return ui.Key5, true
	case '^':
		return ui.Key6, true
	case '&':
		return ui.Key7, true
	case '*':
		return ui.Key8, true
	case '(':
		return ui.Key9, true
	case ')':
		return ui.Key0, true
	}
	return 0, false
}

var namedKeys = map[string]ui.Key{
	"Enter": ui.KeyEnter, "NumpadEnter": ui.KeyEnter,
	"Escape": ui.KeyEscape, "Backspace": ui.KeyBackspace,
	"Tab": ui.KeyTab, "Delete": ui.KeyDelete, "Insert": ui.KeyInsert,
	"Home": ui.KeyHome, "End": ui.KeyEnd,
	"PageUp": ui.KeyPageUp, "PageDown": ui.KeyPageDown,
	"ArrowLeft": ui.KeyLeft, "ArrowRight": ui.KeyRight,
	"ArrowUp": ui.KeyUp, "ArrowDown": ui.KeyDown,
	"F1": ui.KeyF1, "F2": ui.KeyF2, "F3": ui.KeyF3, "F4": ui.KeyF4,
	"F5": ui.KeyF5, "F6": ui.KeyF6, "F7": ui.KeyF7, "F8": ui.KeyF8,
	"F9": ui.KeyF9, "F10": ui.KeyF10, "F11": ui.KeyF11, "F12": ui.KeyF12,
	"Minus": ui.KeyMinus, "Equal": ui.KeyEqual,
	"Comma": ui.KeyComma, "Period": ui.KeyPeriod, "Slash": ui.KeySlash,
	"Semicolon": ui.KeySemicolon, "Quote": ui.KeyQuote,
	"BracketLeft": ui.KeyBracketLeft, "BracketRight": ui.KeyBracketRight,
	"Backslash": ui.KeyBackslash, "Backquote": ui.KeyBackquote,
	"ContextMenu": ui.KeyContextMenu,
	" ":           ui.KeySpace, "Spacebar": ui.KeySpace,
}
