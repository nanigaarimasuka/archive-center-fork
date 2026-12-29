package httpapi

import (
	"runtime"
	"sync/atomic"

	"github.com/risulongmemory/archive-center-go/internal/parallel"
)

// prepareTurnParallelFor runs fn for every index in [0, n) on up to
// GOMAXPROCS goroutines. fn must only write state owned by its index.
func prepareTurnParallelFor(n int, fn func(int)) {
	workers := min(runtime.GOMAXPROCS(0), n)
	if workers <= 1 {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	var next atomic.Int64
	var wg parallel.Group
	for w := 0; w < workers; w++ {
		wg.Go(func() {
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				fn(i)
			}
		})
	}
	wg.Wait()
}

// prepareTurnParallelScores scores texts on up to GOMAXPROCS goroutines.
// Scorers keep per-instance caches, so each goroutine builds its own with
// newScorer; a scorer's results must not depend on what it scored before.
func prepareTurnParallelScores(texts []string, newScorer func() func(string) float64) []float64 {
	scores := make([]float64, len(texts))
	workers := min(runtime.GOMAXPROCS(0), len(texts))
	if workers == 0 {
		return scores
	}
	var wg parallel.Group
	for w := 0; w < workers; w++ {
		wg.Go(func() {
			score := newScorer()
			// Interleaved indexes spread long and short texts across workers.
			for i := w; i < len(texts); i += workers {
				scores[i] = score(texts[i])
			}
		})
	}
	wg.Wait()
	return scores
}
