package httpapi

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// lowerWords is the text's words in lower case with one space between them.
func lowerWords(text string) string {
	if collapsedText(text) {
		return text
	}
	return foldWords(text, unicode.ToLower)
}

// normalizeArtifactDedupeText is lowerWords with plain quotation marks and
// without punctuation around the text, to find the same text written again.
func normalizeArtifactDedupeText(text string) string {
	if !collapsedText(text) {
		text = foldWords(text, func(r rune) rune {
			switch r {
			case '\u201c', '\u201d', '\u2033':
				return '"'
			case '\u2018', '\u2019', '\u2032':
				return '\''
			}
			return unicode.ToLower(r)
		})
	}
	return strings.Trim(text, " \t\r\n.,;:!?\"'`()[]{}")
}

// foldWords writes the text's words with one space between them, ASCII in
// lower case, Hangul as it is and any other character as fold makes it.
func foldWords(text string, fold func(rune) rune) string {
	var out strings.Builder
	out.Grow(len(text))
	space := false
	for i := 0; i < len(text); {
		c := text[i]
		hangul := hangulSyllableAt(text, i)
		r, size := rune(c), 1
		if hangul {
			size = 3
		} else if c >= utf8.RuneSelf {
			r, size = utf8.DecodeRuneInString(text[i:])
		}
		if !hangul && unicode.IsSpace(r) {
			space = out.Len() > 0
			i += size
			continue
		}
		if space {
			out.WriteByte(' ')
			space = false
		}
		switch {
		case hangul:
			out.WriteString(text[i : i+size])
		case c >= utf8.RuneSelf:
			out.WriteRune(fold(r))
		case c >= 'A' && c <= 'Z':
			out.WriteByte(c + 'a' - 'A')
		default:
			out.WriteByte(c)
		}
		i += size
	}
	return out.String()
}
