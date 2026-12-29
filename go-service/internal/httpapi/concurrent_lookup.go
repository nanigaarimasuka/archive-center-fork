package httpapi

import "github.com/risulongmemory/archive-center-go/internal/parallel"

// lookupConcurrently calls lookup once for each distinct key, up to limit at a
// time, and returns the results by key. It is for independent store reads
// whose results are then used in their original order.
func lookupConcurrently[K comparable, V any](keys []K, limit int, lookup func(K) V) map[K]V {
	distinct := make([]K, 0, len(keys))
	seen := make(map[K]bool, len(keys))
	for _, key := range keys {
		if !seen[key] {
			seen[key] = true
			distinct = append(distinct, key)
		}
	}
	values := make([]V, len(distinct))
	slots := make(chan struct{}, max(limit, 1))
	var wg parallel.Group
	for i, key := range distinct {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			values[i] = lookup(key)
		})
	}
	wg.Wait()
	out := make(map[K]V, len(distinct))
	for i, key := range distinct {
		out[key] = values[i]
	}
	return out
}

// Concurrent identity reads per request; the store serves them in parallel.
const identityLookupConcurrency = 8
