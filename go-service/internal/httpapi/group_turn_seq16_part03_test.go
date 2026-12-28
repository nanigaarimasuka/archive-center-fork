package httpapi

// SEQ-16-P221: r1d canon-first injection contract — the prepare-turn response must
// seq16DocumentTierIndexes returns the first index where each document tier appears.
func seq16DocumentTierIndexes(docs []any) map[string]int {
	indexes := map[string]int{}
	for i, raw := range docs {
		doc, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		tier, _ := doc["tier"].(string)
		if tier == "" {
			continue
		}
		if _, exists := indexes[tier]; !exists {
			indexes[tier] = i
		}
	}
	return indexes
}
