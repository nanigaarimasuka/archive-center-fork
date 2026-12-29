package httpapi

import (
	"strings"
	"testing"
)

// The words are the ones strings.Fields and strings.ToLower give, also for
// characters with special spaces, special cases or broken encoding.
func TestLowerWordsMatchesTheStandardFunctions(t *testing.T) {
	for r := rune(0); r <= 0x10ffff; r++ {
		text := " A" + string(r) + "가 " + string(r)
		if got, want := lowerWords(text), strings.ToLower(strings.Join(strings.Fields(text), " ")); got != want {
			t.Fatalf("%U: got %q, want %q", r, got, want)
		}
	}
	for _, text := range []string{"", " ", "\xff", "가\xea\xb0", "a \xe2\x80 B"} {
		if got, want := lowerWords(text), strings.ToLower(strings.Join(strings.Fields(text), " ")); got != want {
			t.Fatalf("%q: got %q, want %q", text, got, want)
		}
	}
	if got := normalizeArtifactDedupeText(" “문을  열었다.”\u00a0‘OK’ "); got != `문을 열었다." 'ok` {
		t.Fatalf("got %q", got)
	}
}
