package httpapi

import (
	"math/rand"
	"strings"
	"testing"
	"unicode/utf16"
)

// utf16Hash is the plain form of the hash: the whole text as UTF-16 first.
func utf16Hash(value string) string {
	if value == "" {
		return ""
	}
	var hash int64 = 5381
	for _, unit := range utf16.Encode([]rune(value)) {
		hash = ((hash << 5) + hash + int64(unit)) & 0x7fffffff
	}
	return "or1c_" + strings.ToLower(base36(hash))
}

func TestPrepareOR1CHashMatchesUTF16Units(t *testing.T) {
	pieces := []string{"a", " ", "\n", "가", "é", "😀", "\u200b", "\uffff", "\ufffd", "\U0010ffff", "\xff", "\xed\xa0\x80", "\x00"}
	random := rand.New(rand.NewSource(1))
	for i := 0; i < 2000; i++ {
		var text strings.Builder
		for n := random.Intn(40); n > 0; n-- {
			text.WriteString(pieces[random.Intn(len(pieces))])
		}
		if got, want := prepareOR1CHash(text.String()), utf16Hash(text.String()); got != want {
			t.Fatalf("hash of %q = %s, want %s", text.String(), got, want)
		}
	}
}

func BenchmarkPrepareOR1CHash(b *testing.B) {
	text := strings.Repeat("가나다 text 😀\n", 5000)
	b.ReportAllocs()
	b.Run("streamed", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			prepareOR1CHash(text)
		}
	})
	b.Run("whole", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			utf16Hash(text)
		}
	})
}
