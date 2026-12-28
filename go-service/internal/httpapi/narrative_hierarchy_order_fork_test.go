package httpapi

import (
	"slices"
	"testing"
)

// The keys of a stored object used to come out in a random order, and with a
// limit even a different selection of them.
func TestDenseJSONItemsKeepOneOrder(t *testing.T) {
	raw := `[{"zeta":"z","alpha":"a","mid":{"b":"mb","a":"ma"},"text":"first","omega":"o"}]`
	for range 50 {
		if got, want := denseJSONItems(raw, 0), []string{"first", "a", "ma", "mb", "o", "z"}; !slices.Equal(got, want) {
			t.Fatalf("items = %v, want %v", got, want)
		}
		if got, want := denseJSONItems(raw, 3), []string{"first", "a", "ma"}; !slices.Equal(got, want) {
			t.Fatalf("limited items = %v, want %v", got, want)
		}
	}
}
