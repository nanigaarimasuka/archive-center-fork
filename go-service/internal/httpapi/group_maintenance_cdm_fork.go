package httpapi

// maintenanceCDMComparable is one row's text with its words read once. The
// duplicate scans compare every pair of rows, so reading the words (or a
// memory's JSON) per pair repeated the same work for each row up to 159 times.
type maintenanceCDMComparable struct {
	text        string
	tokens      map[string]bool
	fingerprint string
}

func newMaintenanceCDMComparable(text string) maintenanceCDMComparable {
	tokens := maintenanceCDMTokens(text)
	return maintenanceCDMComparable{text: text, tokens: tokens, fingerprint: maintenanceCDMTokenFingerprint(tokens)}
}

// similarity is the share of words two texts have in common, from 0 to 1.
func (left maintenanceCDMComparable) similarity(right maintenanceCDMComparable) float64 {
	if len(left.tokens) == 0 || len(right.tokens) == 0 {
		return 0
	}
	shared := 0
	for token := range left.tokens {
		if right.tokens[token] {
			shared++
		}
	}
	return float64(shared) / float64(len(left.tokens)+len(right.tokens)-shared)
}

// maintenanceCDMComparables prepares each item once, in order.
func maintenanceCDMComparables[T any](items []T, text func(T) string) []maintenanceCDMComparable {
	out := make([]maintenanceCDMComparable, 0, len(items))
	for _, item := range items {
		out = append(out, newMaintenanceCDMComparable(text(item)))
	}
	return out
}
