package httpapi

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// hangulSyllableAt reports whether the three bytes at i are a character of
// 가..힣 (EA B0 80 .. ED 9E A3): a letter without case that is not a space.
func hangulSyllableAt(text string, i int) bool {
	if i+2 >= len(text) || text[i+1]&0xC0 != 0x80 || text[i+2]&0xC0 != 0x80 {
		return false
	}
	switch b0, b1 := text[i], text[i+1]; b0 {
	case 0xEA:
		return b1 >= 0xB0
	case 0xEB, 0xEC:
		return true
	case 0xED:
		return b1 < 0x9E || b1 == 0x9E && text[i+2] <= 0xA3
	}
	return false
}

// lowerText is strings.ToLower. Prepared texts are mostly Hangul and already
// lower case; those are returned as they are, without looking up the case of
// every character.
func lowerText(text string) string {
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c < utf8.RuneSelf && (c < 'A' || c > 'Z'):
			i++
		case hangulSyllableAt(text, i):
			i += 3
		default:
			return strings.ToLower(text)
		}
	}
	return text
}

// collapsedText reports whether text is lower case with single spaces between
// its words and none around them, for texts of ASCII and Hangul.
func collapsedText(text string) bool {
	space := true // an outer space counts as a second one
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == ' ':
			if space {
				return false
			}
			space = true
			i++
			continue
		case c > ' ' && c < utf8.RuneSelf && (c < 'A' || c > 'Z'):
			i++
		case hangulSyllableAt(text, i):
			i += 3
		default:
			return false
		}
		space = false
	}
	return !space
}

// prepareTurnEntityNeedleChars is the letters and digits of text in lower
// case, with every character beyond ASCII.
func prepareTurnEntityNeedleChars(text string) string {
	kept := 0
	for kept < len(text) {
		c := text[kept]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			kept++
		} else if hangulSyllableAt(text, kept) {
			kept += 3
		} else {
			break
		}
	}
	if kept == len(text) {
		return text
	}
	out := make([]byte, kept, len(text))
	copy(out, text)
	for i := kept; i < len(text); {
		c := text[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= '0' && c <= '9':
			out = append(out, c)
			i++
		case c >= 'A' && c <= 'Z':
			out = append(out, c+'a'-'A')
			i++
		case c < utf8.RuneSelf:
			i++
		case hangulSyllableAt(text, i):
			out = append(out, text[i:i+3]...)
			i += 3
		default:
			r, size := utf8.DecodeRuneInString(text[i:])
			// Lower case can be an ASCII letter, as for the Kelvin sign.
			if r = unicode.ToLower(r); r >= 'a' && r <= 'z' || r > 127 {
				out = utf8.AppendRune(out, r)
			}
			i += size
		}
	}
	return string(out)
}
