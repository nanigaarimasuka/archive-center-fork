package httpapi

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// A memory written while a plan or promise was open ("we meet for lunch
// tomorrow") keeps reading as pending after the story finished it. When the
// critic has closed the matching pending thread, the memory carries that
// outcome, so the main model reads both the old plan and that it is done.

// prepareTurnResolvedThreadMinMatch is how much of a thread's description a
// memory must share to be read as being about it, when no lifecycle key
// links them: two of its four most distinctive terms.
const prepareTurnResolvedThreadMinMatch = 0.5

// prepareTurnResolvedThreads reads the session's closed threads, keeping those
// closed before the turn being prepared (a regenerated turn must not see its
// own future). A failed read only leaves the outcomes out.
func (s *Server) prepareTurnResolvedThreads(ctx context.Context, sid string, currentTurn int) []store.PendingThread {
	if s == nil || s.Store == nil || sid == "" {
		return nil
	}
	threads, err := s.Store.ListPendingThreads(ctx, sid, "resolved")
	if err != nil {
		return nil
	}
	kept := threads[:0:0]
	for _, thread := range threads {
		if thread.ResolvedTurn > 0 && !thread.Suppressed && (currentTurn <= 0 || thread.ResolvedTurn < currentTurn) {
			kept = append(kept, thread)
		}
	}
	return kept
}

// prepareTurnClosedThread is a closed thread ready to be matched to memories.
type prepareTurnClosedThread struct {
	from, resolved int
	key            string
	match          func(string) float64
	part           *prepareTurnMemoryPart
}

// openAt reports whether the thread was still open at a turn.
func (thread *prepareTurnClosedThread) openAt(turn int) bool {
	return turn < thread.resolved && (thread.from <= 0 || turn >= thread.from)
}

// prepareTurnClosedThreadSet is a request's closed threads with the memory
// texts analyzed for them so far. Vector-only facts are attached one at a time
// and would otherwise prepare all of it again for each fact.
type prepareTurnClosedThreadSet struct {
	mu       sync.Mutex
	threads  []prepareTurnClosedThread
	analyzed map[string]*prepareTurnPriorityLexicalText
}

func prepareTurnClosedThreads(threads []store.PendingThread) *prepareTurnClosedThreadSet {
	set := &prepareTurnClosedThreadSet{analyzed: map[string]*prepareTurnPriorityLexicalText{}}
	// While threads are matched, analyzed has every text and is only read.
	readText := func(text string) prepareTurnPriorityLexicalText { return *set.analyzed[text] }
	for _, thread := range threads {
		description := strings.TrimSpace(thread.Description)
		if description == "" {
			description = strings.TrimSpace(thread.Title)
		}
		if description == "" {
			continue
		}
		from := thread.CreatedTurn
		if from <= 0 {
			from = thread.SourceTurn
		}
		outcome := strings.TrimSpace(thread.ResolutionNote)
		if outcome == "" {
			outcome = description
		}
		set.threads = append(set.threads, prepareTurnClosedThread{
			from: from, resolved: thread.ResolvedTurn,
			key:   normalizeNarrativeLifecycleKey(stringFromMap(parseJSONMapShared(thread.HookMetadataJSON), "lifecycle_key")),
			match: prepareTurnPriorityRelevanceScorer(nil, description, readText),
			part: &prepareTurnMemoryPart{
				Key:           fmt.Sprintf("@lifecycle/resolved_thread/%d", thread.ID),
				Label:         fmt.Sprintf("later outcome [pending_threads:%d; resolved turn %d]", thread.ID, thread.ResolvedTurn),
				DeliveryLabel: fmt.Sprintf("later outcome [resolved at turn %d; no longer pending]", thread.ResolvedTurn),
				Value:         outcome,
			},
		})
	}
	return set
}

// analyze prepares the texts that have not been matched before.
func (set *prepareTurnClosedThreadSet) analyze(texts []string) {
	missing := []string{}
	for _, text := range texts {
		if set.analyzed[text] == nil {
			set.analyzed[text] = &prepareTurnPriorityLexicalText{}
			missing = append(missing, text)
		}
	}
	prepareTurnParallelFor(len(missing), func(i int) { *set.analyzed[missing[i]] = prepareTurnPriorityAnalyzeText(missing[i]) })
}

// prepareTurnAttachResolvedThreadContext adds the later outcome to each event
// memory written while a closed thread was still open and about that thread.
func prepareTurnAttachResolvedThreadContext(out *prepareTurnInjectionAssembly, closed *prepareTurnClosedThreadSet) {
	if len(closed.threads) == 0 {
		return
	}
	closed.mu.Lock()
	defer closed.mu.Unlock()
	seeds := out.PriorityFactSeeds
	type event struct {
		seed         int
		lifecycleKey string
	}
	events, texts := []event{}, []string{}
	for i := range seeds {
		seed := &seeds[i]
		if !prepareTurnOverflowFloorSources[seed.SourceTable] || seed.SourceTurn <= 0 {
			continue
		}
		for t := range closed.threads {
			if closed.threads[t].openAt(seed.SourceTurn) {
				events = append(events, event{i, normalizeNarrativeLifecycleKey(seed.Fact.LifecycleKey)})
				texts = append(texts, seed.Fact.Text)
				break
			}
		}
	}
	closed.analyze(texts)
	// Each thread has its own matcher, which one goroutine may use at a time.
	about := make([][]bool, len(closed.threads))
	prepareTurnParallelFor(len(closed.threads), func(t int) {
		thread := &closed.threads[t]
		about[t] = make([]bool, len(events))
		for e, event := range events {
			about[t][e] = thread.openAt(seeds[event.seed].SourceTurn) &&
				(thread.key != "" && event.lifecycleKey == thread.key || thread.match(texts[e]) >= prepareTurnResolvedThreadMinMatch)
		}
	})
	for e, event := range events {
		parts := []*prepareTurnMemoryPart{}
		for t := range closed.threads {
			if about[t][e] {
				parts = append(parts, closed.threads[t].part)
			}
		}
		if len(parts) > 0 {
			seeds[event.seed].Fact.attachReadingParts(parts...)
		}
	}
}
