package httpapi

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/parallel"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// A panic on a goroutine that nobody recovers ends the whole backend. These
// tests make each kind of goroutine panic; that they go on is half the check.

func within(t *testing.T, what string, work func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if caught := parallel.Catch(work); caught != nil {
			t.Errorf("%s: %v\n%s", what, caught, caught.Stack)
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s never ended", what)
	}
}

func TestPanicsReachWhoeverWaits(t *testing.T) {
	const cause = "broken row"
	explode := func() { panic(cause) }
	groups := make([]memoryTextGroup, 50)
	roles := []multiAgentRoleResult{{Role: "event_recent"}, {Role: "character"}}
	for name, work := range map[string]func(){
		"lookups":          func() { lookupConcurrently([]int{1, 2, 3, 4}, 1, func(int) int { explode(); return 0 }) },
		"every text group": func() { eachMemoryTextGroup(groups, func(int, memoryTextGroup) { explode() }) },
		"one text group": func() {
			eachMemoryTextGroup(groups, func(i int, _ memoryTextGroup) {
				if i == 7 {
					explode()
				}
			})
		},
		"parallel for": func() {
			prepareTurnParallelFor(100, func(i int) {
				if i == 99 {
					explode()
				}
			})
		},
		"parallel for, one": func() { prepareTurnParallelFor(1, func(int) { explode() }) },
		"scores": func() {
			prepareTurnParallelScores(make([]string, 9), func() func(string) float64 { return func(string) float64 { explode(); return 0 } })
		},
		"a scorer": func() {
			prepareTurnParallelScores(make([]string, 9), func() func(string) float64 { explode(); return nil })
		},
		"a read made ahead": func() { startPrepareTurnPrefetch(func() (int, error) { explode(); return 0, nil }).wait() },
		"searches of agents": func() {
			run := &multiAgentRun{searchJobs: []multiAgentSearchJob{{"event_recent", "a"}, {"character", "b"}, {"character", "a"}}}
			run.search = func(string) ([]prepareTurnPriorityMemoryCandidate, []prepareTurnPriorityTurnSummaryCandidate, map[string]any) {
				explode()
				return nil, nil, nil
			}
			run.s = &Server{}
			run.runSearches("", &turnWorkflowHUDPreprocessingSearch{Queries: make([]turnWorkflowHUDPreprocessingSearchQuery, 3)})
		},
	} {
		within(t, name, func() {
			caught := parallel.Catch(work)
			if caught == nil || caught.Cause != cause || !strings.Contains(caught.Stack, "TestPanicsReachWhoeverWaits") {
				t.Errorf("%s: %+v", name, caught)
			}
		})
	}
	// The whole server is missing, so every call of a role panics.
	within(t, "roles", func() {
		if caught := parallel.Catch(func() {
			(*Server)(nil).callJevRound(context.Background(), multiAgentSettings{}, 1, roles, []map[string]any{{}, nil})
		}); caught == nil {
			t.Error("a role without a server did not panic")
		}
	})
}

func TestEveryTextGroupIsDoneOnce(t *testing.T) {
	for _, count := range []int{0, 1, memoryTextGroupWorkers, 100} {
		done := make([]atomic.Int32, count)
		eachMemoryTextGroup(make([]memoryTextGroup, count), func(i int, _ memoryTextGroup) { done[i].Add(1) })
		for i := range done {
			if n := done[i].Load(); n != 1 {
				t.Errorf("group %d of %d was done %d times", i, count, n)
			}
		}
	}
}

func TestPanickingJobIsReportedAsFailed(t *testing.T) {
	jobs := newAdminJobManager()
	id := stringFromAny(jobs.start("session_normalize", "s", nil, func(context.Context, adminJobProgressFunc) (map[string]any, error) {
		panic("broken row")
	})["job_id"])
	within(t, "the job", func() {
		for {
			job, found := jobs.get(id)
			if !found {
				t.Fatalf("no job %q", id)
			}
			if status := stringFromAny(job["status"]); status == "failed" {
				if text := stringFromAny(job["error"]); text != "panic: broken row" {
					t.Errorf("error %q in %v", text, job)
				}
				return
			} else if status != "queued" && status != "running" {
				t.Errorf("status %q", status)
				return
			}
			time.Sleep(time.Millisecond)
		}
	})
	// The same kind of job may start again.
	again := jobs.start("session_normalize", "s", nil, func(context.Context, adminJobProgressFunc) (map[string]any, error) { return nil, nil })
	if again["reused_running_job"] == true {
		t.Error("the panicked job still counts as running")
	}
}

type panickingClaimStore struct {
	*memoryWorkerEventStore
	claims atomic.Int32
	next   chan struct{}
}

func (s *panickingClaimStore) ClaimMemoryReprocessingJob(ctx context.Context, owner string, now time.Time, lease time.Duration) (*store.MemoryReprocessingJob, error) {
	if s.claims.Add(1) == 1 {
		defer close(s.next)
		panic("broken job")
	}
	return s.memoryWorkerEventStore.ClaimMemoryReprocessingJob(ctx, owner, now, lease)
}

func TestMemoryWorkerOutlivesAPanic(t *testing.T) {
	base := newMemoryReprocessingWorkerStore(time.Now().UTC())
	base.job = nil
	st := &panickingClaimStore{next: make(chan struct{}), memoryWorkerEventStore: &memoryWorkerEventStore{memoryAdmissionWorkerStore: base,
		claimObserved: make(chan struct{}, 64), completeObserved: make(chan int64, 8)}}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv := &Server{Cfg: cfg, Store: st, Vector: &memoryVectorProcessorVector{VectorStore: vector.NewFakeVectorStore()},
		RuntimeConfig: RuntimeConfig{Synced: true, CriticTimeoutSec: 2, EmbeddingTimeoutSec: 3, FailedQueueMaxAttempts: 4}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !srv.StartMemoryWorkers(ctx) {
		t.Fatal("the worker did not start")
	}
	within(t, "the panic", func() { <-st.next })
	st.addVectorItems(&store.MemoryVectorOutboxItem{ID: 21, Operation: "delete", ChatSessionID: "session", SourceRevision: "revision",
		DocumentID: "memory:21", EmbeddingReady: true, RequiredSourceState: "inactive", Status: "pending"})
	srv.wakeMemoryWorkers()
	within(t, "the next wake", func() {
		if id := <-st.completeObserved; id != 21 {
			t.Errorf("completed %d", id)
		}
	})
}

type panickingRecovery struct{ vector.VectorStore }

func (panickingRecovery) RecoverIndex(context.Context, string, func(vector.VectorStore) error) (string, error) {
	return "", nil
}
func (panickingRecovery) ResumeIndexRecovery(context.Context, string) error { panic("broken index") }
func (panickingRecovery) RecoverySnapshot(context.Context, string) ([]vector.VectorDocument, int, error) {
	return nil, 0, nil
}

func TestPanickingIndexRecoveryCanBeTriedAgain(t *testing.T) {
	s := &Server{Vector: panickingRecovery{}}
	for range 2 {
		s.indexRecoveryState.Store(1)
		s.retryIndexRecoveryAfterConfigSync()
		within(t, "the recovery", func() {
			for s.indexRecoveryState.Load() != 3 {
				time.Sleep(time.Millisecond)
			}
		})
	}
}

func TestPanicWhileBuildingTheKnowledgeIndexStays(t *testing.T) {
	cache := &prepareTurnKnowledgeIndexCache{}
	cache.once.Do(func() { cache.panicked = &parallel.Panic{Cause: "broken row"} })
	for range 2 {
		if caught := parallel.Catch(func() { prepareTurnKnowledgeIndexFor(prepareTurnAssemblyInput{knowledgeIndex: cache}) }); caught != cache.panicked {
			t.Errorf("caught %v", caught)
		}
	}
}

type panickingVectors struct{ vector.VectorStore }

func (panickingVectors) Search(context.Context, string, []float32, int, string) ([]vector.VectorDocument, error) {
	panic("broken index")
}

func (panickingVectors) GetEmbeddedDocuments(context.Context, []string) ([]vector.VectorDocument, error) {
	panic("broken index")
}

type sourceKeys struct{ store.Store }

func (sourceKeys) ListSessionMigrationSourceKeys(context.Context, int64) (map[string]string, error) {
	return map[string]string{"memories:1": "source"}, nil
}

func TestPanicWhileCopyingVectorsIsNoSuccess(t *testing.T) {
	s := &Server{Store: sourceKeys{}, Vector: panickingVectors{vector.NewFakeVectorStore()}}
	cfg := completeTurnEmbeddingConfig{Provider: "openai", APIKey: "k", Endpoint: "http://127.0.0.1:1", Model: "m", TimeoutMs: 1000}
	documents := []store.SessionMigrationVectorDocument{{ID: "a", ChatSessionID: "t", DocumentText: "x", SourceTable: "memories", SourceRowID: "1"}}
	within(t, "the copy", func() {
		caught := parallel.Catch(func() {
			reindex := &sessionMigrationReindex{Server: s, ctx: context.Background(), embedder: cfg, candidates: documents, resp: &sessionMigrationReindexResponse{MigrationID: 1}}
			if reindex.writeSessionMigrationVectors() {
				t.Error("it was reported as done")
			}
		})
		if caught == nil || caught.Cause != "broken index" {
			t.Errorf("caught %v", caught)
		}
	})
}

func TestPanicOfAnEarlySearchIsItsError(t *testing.T) {
	cfg := completeTurnEmbeddingConfig{Provider: "openai", APIKey: "k", Endpoint: "http://panic.invalid", Model: "m", TimeoutMs: 1000}
	oldCache := sharedQueryEmbeddingCache
	sharedQueryEmbeddingCache = newQueryEmbeddingCache(nil)
	defer func() { sharedQueryEmbeddingCache = oldCache }()
	sharedQueryEmbeddingCache.store(newQueryEmbeddingCacheKey(cfg, "earlier turn"), "[1,0]", "m")
	run := &prepareTurnVectorRecall{s: &Server{Vector: panickingVectors{vector.NewFakeVectorStore()}}, limit: 5, sessionIDs: []string{"s"},
		queries:      []prepareTurnRetrievalQuery{{Text: "now"}, {Text: "earlier turn"}},
		passes:       []prepareTurnVectorPass{{name: "memory", filter: func(string) string { return "" }}},
		passContexts: map[string]context.Context{"memory": context.Background()}, early: map[prepareTurnEarlySearchKey]*prepareTurnEarlySearch{}}
	within(t, "the early search", func() {
		run.startEarlySearches(cfg)
		run.waitForEarlySearches()
	})
	search := run.early[prepareTurnEarlySearchKey{"memory", "s", 1}]
	if search == nil || search.err == nil || search.err.Error() != "panic: broken index" || search.results != nil {
		t.Errorf("search %+v", search)
	}
}
