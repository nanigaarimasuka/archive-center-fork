package httpapi

import (
	"math/rand"
	"strings"
	"testing"
)

func TestTextPieceIndexAnswersLikeContains(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	letters := []rune("가나다라마 바사ab 1é")
	word := func(n int) string {
		runes := make([]rune, n)
		for i := range runes {
			runes[i] = letters[random.Intn(len(letters))]
		}
		return string(runes)
	}
	found := 0
	for range 300 {
		text := word(random.Intn(400))
		index := newTextPieceIndex(text)
		for range 100 {
			needle := word(random.Intn(6))
			want := strings.Contains(text, needle)
			if index.contains(needle) != want {
				t.Fatalf("contains(%q) in %q: want %v", needle, text, want)
			}
			if want {
				found++
			}
		}
	}
	if found == 0 {
		t.Fatal("no needle was ever found")
	}
}
