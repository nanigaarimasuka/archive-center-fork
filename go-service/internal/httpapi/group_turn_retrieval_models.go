package httpapi

import (
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func canonicalLayerEligibleForCurrentTruth(layer store.CanonicalStateLayer) bool {
	sourceType := strings.ToLower(strings.TrimSpace(layer.SourceStateType))
	for _, blocked := range []string{"pending", "rejected", "unverified", "stale", "repair_queue", "manual_review"} {
		if strings.Contains(sourceType, blocked) {
			return false
		}
	}
	if layer.Confidence > 0 && layer.Confidence < 0.7 {
		return false
	}
	return true
}
