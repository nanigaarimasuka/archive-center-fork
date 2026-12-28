package httpapi

import (
	"math/rand"
	"strings"
	"testing"
)

// The fast paths return what the plain definitions return.
func TestTextLoweringMatchesPlainDefinitions(t *testing.T) {
	pieces := []string{"가", "힣", "하늘", "a", "Z", "7", " ", "  ", "\n", "\t", "\u00a0", "\u3000", "-", ".", "é", "É", "İ", "\u212a", "ß",
		"漢字", "꿿", "ힰ", "\xea", "\xea\xb0", "\xed\x9e\xa4", "\xff", "\x7f", "\x80", "ᄀ", "😀", "\x00", ""}
	needle := func(text string) string {
		var b strings.Builder
		for _, r := range strings.ToLower(text) {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127 {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	r := rand.New(rand.NewSource(5))
	for i := 0; i < 60000; i++ {
		var b strings.Builder
		// Few kinds of pieces, so that every fast path is also taken whole.
		kinds := 1 + r.Intn(4)
		chosen := make([]string, kinds)
		for k := range chosen {
			chosen[k] = pieces[r.Intn(len(pieces))]
		}
		for n := r.Intn(9); n > 0; n-- {
			b.WriteString(chosen[r.Intn(kinds)])
		}
		text := b.String()
		if got, want := lowerText(text), strings.ToLower(text); got != want {
			t.Fatalf("lowerText(%q) = %q, want %q", text, got, want)
		}
		if got, want := prepareTurnEntityNeedleChars(text), needle(text); got != want {
			t.Fatalf("needle of %q = %q, want %q", text, got, want)
		}
		want := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(text))), " ")
		if got := collapseTextKey(text); got != want {
			t.Fatalf("collapseTextKey(%q) = %q, want %q", text, got, want)
		}
	}
}
