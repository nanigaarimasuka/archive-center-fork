package store

import (
	"strings"
	"testing"
)

func TestBrokenTextsHoldNoParts(t *testing.T) {
	long := strings.Repeat("x", 200)
	for _, text := range []string{"", "{}", `{"a":"` + long, `{"a":{"b":"` + long + `"}`, `{"a":{"b":"` + long + `"]}`, `]{"a":"` + long + `"}`, `{"a":{"b":"` + long + `"}} {}`, long, `"` + long + `"`, `{"a":"` + long + `\`} {
		if got := takeOutCharacterParts(text, func(_, part string) { t.Errorf("a part of %.20q: %.20q", text, part) }); got != text {
			t.Errorf("%.20q became %.20q", text, got)
		}
	}
	for _, text := range []string{characterPartMarkStart, characterPartMarkStart + "short" + characterPartMarkEnd, characterPartMarkStart + strings.Repeat("0", characterPartHashBytes)} {
		eachCharacterPartMark(text, func(int, string) { t.Errorf("%q is no mark", text) })
	}
}
