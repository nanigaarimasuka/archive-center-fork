package httpapi

import (
	"math"
	"testing"
)

func TestMaintenanceCDMComparableSimilarity(t *testing.T) {
	for _, item := range []struct {
		left, right string
		want        float64
	}{
		{"red door opened", "Red door opened!", 1},
		{"red door opened", "red window opened", 0.5},
		{"", "red door", 0},
		{"red door", "blue window", 0},
	} {
		left, right := newMaintenanceCDMComparable(item.left), newMaintenanceCDMComparable(item.right)
		if got := left.similarity(right); math.Abs(got-item.want) > 1e-9 {
			t.Errorf("similarity(%q, %q) = %v, want %v", item.left, item.right, got, item.want)
		}
	}
	if newMaintenanceCDMComparable("door red").fingerprint != newMaintenanceCDMComparable("Red, door").fingerprint {
		t.Error("the same words in another order must have the same fingerprint")
	}
}
