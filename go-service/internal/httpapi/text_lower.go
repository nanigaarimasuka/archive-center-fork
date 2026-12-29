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

// lowerText is strings.ToLower for texts that are mostly Hangul, which has no
// case: only other characters are looked up, and a text that is lower case
// already is returned as it is.
func lowerText(text string) string {
	var out strings.Builder
	written := 0 // text[:written] is in out
	for i := 0; i < len(text); {
		c := text[i]
		if c < utf8.RuneSelf {
			if c >= 'A' && c <= 'Z' {
				if out.Cap() == 0 {
					out.Grow(len(text))
				}
				out.WriteString(text[written:i])
				out.WriteByte(c + 'a' - 'A')
				written = i + 1
			}
			i++
			continue
		}
		if hangulSyllableAt(text, i) {
			i += 3
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		if lower := lowerRune(r); lower != r || r == utf8.RuneError && size == 1 {
			out.WriteString(text[written:i])
			out.WriteRune(lower)
			written = i + size
		}
		i += size
	}
	if written == 0 {
		return text
	}
	out.WriteString(text[written:])
	return out.String()
}

// lowerRune is unicode.ToLower, without a lookup for punctuation and for East
// Asian characters.
func lowerRune(r rune) rune {
	if r >= 0x2000 && r < 0x2070 || r >= 0x3000 && r < 0xA000 {
		return r
	}
	return unicode.ToLower(r)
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

// collapseSpaces is the text's words with one space between them. Most texts
// are that already and are returned as they are.
func collapseSpaces(text string) string {
	return collapseSpacesUpTo(text, len(text))
}

// collapseSpacesUpTo is collapseSpaces, or a beginning of it with more than
// limit characters.
func collapseSpacesUpTo(text string, limit int) string {
	if spacesCollapsed(text) {
		return text
	}
	// A character has at most four bytes.
	maxBytes := len(text)
	if limit < maxBytes/utf8.UTFMax {
		maxBytes = max(limit, 0) * utf8.UTFMax
	}
	var out strings.Builder
	for word := range strings.FieldsSeq(text) {
		if out.Len() == 0 {
			out.Grow(min(len(text), maxBytes+len(word)))
		} else {
			out.WriteByte(' ')
		}
		out.WriteString(word)
		if out.Len() > maxBytes {
			break
		}
	}
	return out.String()
}

// spacesCollapsed reports whether single spaces are the only white space, with
// none around the text. Characters that may be other white space count as such.
func spacesCollapsed(text string) bool {
	space := true // an outer space counts as a second one
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c > ' ' && c < 0xC2 || c > 0xC2 && c < 0xE1 || c > 0xE3:
			space = false
		case c == ' ' && !space:
			space = true
		case c >= utf8.RuneSelf:
			r, size := utf8.DecodeRuneInString(text[i:])
			if unicode.IsSpace(r) {
				return false
			}
			space = false
			i += size - 1
		default:
			return false
		}
	}
	return !space || text == ""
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
