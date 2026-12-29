package httpapi

import (
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCollapsedSpacesEqualJoinedFields(t *testing.T) {
	random := rand.New(rand.NewSource(12))
	pieces := []string{"가", "나다", "a", "BC", " ", " ", "  ", "\n", "\t", "\u0085", "\u00a0", "é", "\u1680", "\u2003", "\u2028", "\u3000", "ㅋ", "漢", "😀", "\xc2", "\xe2\x80", "\xe3", "\xff", "\x85", "\xa0"}
	check := func(text string) {
		want := strings.Join(strings.Fields(text), " ")
		if got := collapseSpaces(text); got != want {
			t.Fatalf("%q: %q, want %q", text, got, want)
		}
		if spacesCollapsed(text) && text != want {
			t.Fatalf("%q counts as collapsed", text)
		}
		for _, limit := range []int{-1, 0, 2, 3, 4, 7, 20} {
			short, runes := want, []rune(want)
			switch {
			case limit <= 0:
				short = ""
			case len(runes) <= limit:
			case limit <= 3:
				short = string(runes[:limit])
			default:
				short = string(runes[:limit-3]) + "..."
			}
			if got := truncateTextForShadow(text, limit); got != short {
				t.Fatalf("%q up to %d: %q, want %q", text, limit, got, short)
			}
		}
	}
	for range 100000 {
		var text strings.Builder
		for range random.Intn(14) {
			text.WriteString(pieces[random.Intn(len(pieces))])
		}
		check(text.String())
	}
	for r := rune(0); r <= utf8.MaxRune; r++ {
		check("a" + string(r) + "b")
	}
}

func TestSummaryFormTextIsItsPartsJoined(t *testing.T) {
	form := prepareTurnSummaryForm(&prepareTurnPriorityTurnSummaryCandidate{CompleteText: "요약\xe2"},
		[]*prepareTurnPriorityMemoryCandidate{{Minimum: &prepareTurnMemoryForm{Heading: "제목", partsText: true, Parts: []*prepareTurnMemoryFormPart{
			{Key: "/fact", Text: "not taken"}, {Key: "@current/place", Text: "장소: 저택"}, {Key: "@temporal/x", Text: "\x82\xac"}}}}})
	if got, want := form.text(), "요약\xe2\n장소: 저택\n\x82\xac"; got != want || form.Chars != utf8.RuneCountInString(want) {
		t.Fatalf("%q with %d characters, want %q", got, form.Chars, want)
	}
}
