package httpapi

import (
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// record adds calls measured together, such as work spread across goroutines,
// as if they ran inside the current span.
func (m *prepareTurnMeasurement) record(name string, calls int, elapsed time.Duration) {
	if m == nil || calls <= 0 {
		return
	}
	stage := m.stages[name]
	if stage == nil {
		stage = &prepareTurnMeasuredStage{}
		m.stages[name] = stage
	}
	stage.inclusive += elapsed
	stage.exclusive += elapsed
	stage.calls += int64(calls)
	if m.current != nil {
		m.current.children += elapsed
	}
}

// prepareTurnPrefetch runs a read on its own goroutine; wait returns its
// result and how long it took.
type prepareTurnPrefetch[T any] struct {
	done    chan struct{}
	rows    T
	err     error
	elapsed time.Duration
}

func startPrepareTurnPrefetch[T any](read func() (T, error)) *prepareTurnPrefetch[T] {
	p := &prepareTurnPrefetch[T]{done: make(chan struct{})}
	go func() {
		defer close(p.done)
		started := time.Now()
		p.rows, p.err = read()
		p.elapsed = time.Since(started)
	}()
	return p
}

func (p *prepareTurnPrefetch[T]) wait() (T, error, time.Duration) {
	<-p.done
	return p.rows, p.err, p.elapsed
}

// prepareTurnRecordPrefetchedRead records a prefetched read as
// prepareTurnMeasureRead records one made in place.
func prepareTurnRecordPrefetchedRead[T any](m *prepareTurnMeasurement, name string, prefetch *prepareTurnPrefetch[T]) (T, error) {
	rows, err, elapsed := prefetch.wait()
	m.record(name, 1, elapsed)
	prepareTurnMeasureReadRows(m, name, rows, err)
	return rows, err
}

// startPrepareTurnRecallMemories analyzes the prefetched memories for recall
// while the vector search runs. A memory is found again by the same strings;
// one that is not among them is analyzed where it is needed.
func startPrepareTurnRecallMemories(memories *prepareTurnPrefetch[[]store.Memory], currentTurnFence int) *prepareTurnPrefetch[map[prepareTurnMemoryKey]prepareTurnRecallMemory] {
	return startPrepareTurnPrefetch(func() (map[prepareTurnMemoryKey]prepareTurnRecallMemory, error) {
		rows, _, _ := memories.wait()
		rows = prepareTurnHistoryBeforeCurrent(rows, currentTurnFence, func(item store.Memory) int { return item.TurnIndex })
		general, _ := projectPrepareTurnGeneralMemories(rows)
		return prepareTurnRecallMemories(general, nil), nil
	})
}

// startPrepareTurnRetrievalDocuments builds the unified retrieval documents
// beside the assembly, which needs them only at its end. The returned function
// waits for them. The rows are only read, here and by the assembly.
func startPrepareTurnRetrievalDocuments(sid string, memories []store.Memory, evidence []store.DirectEvidence, triples []store.KGTriple, episodes []store.EpisodeSummary, pack *store.ResumePack) func() []map[string]any {
	documents := startPrepareTurnPrefetch(func() ([]map[string]any, error) {
		safeMemories, _ := projectPrepareTurnGeneralMemories(memories)
		safeEvidence, _ := filterPrepareTurnPerspectiveScopedEvidence(evidence, memories)
		return buildUnifiedRetrievalDocuments(sid, safeMemories, safeEvidence, triples, episodes, pack, nil), nil
	})
	return func() []map[string]any {
		rows, _, _ := documents.wait()
		return rows
	}
}
