package httpapi

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// episodeRowsTestStore holds one session and records the summaries made.
type episodeRowsTestStore struct {
	store.Store
	logs     []store.ChatLog
	memories []store.Memory
	evidence []store.DirectEvidence
	saved    []store.EpisodeSummary
}

func inTurns(turn, from, to int) bool { return (from <= 0 || turn >= from) && (to <= 0 || turn <= to) }

func (s *episodeRowsTestStore) ListChatLogs(_ context.Context, _ string, from, to int) ([]store.ChatLog, error) {
	return slices.DeleteFunc(slices.Clone(s.logs), func(l store.ChatLog) bool { return !inTurns(l.TurnIndex, from, to) }), nil
}

func (s *episodeRowsTestStore) ListMemories(_ context.Context, _ string, from, to int) ([]store.Memory, error) {
	return slices.DeleteFunc(slices.Clone(s.memories), func(m store.Memory) bool { return !inTurns(m.TurnIndex, from, to) }), nil
}

func (s *episodeRowsTestStore) ListEvidence(context.Context, string) ([]store.DirectEvidence, error) {
	return slices.Clone(s.evidence), nil
}

func (s *episodeRowsTestStore) ListEpisodeSummaries(context.Context, string, int, int, int) ([]store.EpisodeSummary, error) {
	return nil, nil
}

func (s *episodeRowsTestStore) SaveEpisodeSummary(_ context.Context, item *store.EpisodeSummary) error {
	item.CreatedAt = time.Time{}
	s.saved = append(s.saved, *item)
	return nil
}

// A summary made from the rows of its range must be the one the whole session
// gives, down to the counts.
func TestEpisodeCheckpointFromItsRangeEqualsTheWholeSession(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	made, blocked := 0, 0
	for round := range 3000 {
		st := &episodeRowsTestStore{Store: store.NewNoopStore()}
		last := 5 + random.Intn(12)
		memoryChance := []int{0, 50, 97, 100}[random.Intn(4)]
		for turn := random.Intn(3); turn <= last; turn++ {
			for _, role := range []string{"user", "assistant"} {
				if random.Intn(20) > 0 {
					st.logs = append(st.logs, store.ChatLog{ID: int64(len(st.logs) + 1), ChatSessionID: "s", TurnIndex: turn, Role: role, Content: fmt.Sprintf("Mina promised thing %d.", turn)})
				}
			}
			if random.Intn(100) < memoryChance {
				st.memories = append(st.memories, store.Memory{ID: int64(turn + 1), ChatSessionID: "s", TurnIndex: turn, SummaryJSON: fmt.Sprintf(`{"turn_summary":"Rowan found clue %d"}`, turn)})
			}
			if random.Intn(3) == 0 {
				st.evidence = append(st.evidence, store.DirectEvidence{ID: int64(turn + 1), ChatSessionID: "s", SourceTurnStart: turn, SourceTurnEnd: turn + random.Intn(3), TurnAnchor: turn, EvidenceText: fmt.Sprintf("proof %d", turn)})
			}
		}
		srv := &Server{Store: st}
		turn := (1 + random.Intn(last/5)) * 5
		got := srv.completeTurnEpisodeCheckpoint(context.Background(), "s", turn, nil)
		gotSaved := st.saved
		st.saved = nil
		want := srv.backfillEpisodeSummariesFromChatLogs(context.Background(), "s", st.logs, st.memories, st.evidence, 5, false, map[int]bool{turn: true}, false)
		for _, key := range []string{"checked", "triggered", "range", "policy"} {
			delete(got, key)
		}
		if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(gotSaved, st.saved) {
			t.Fatalf("round %d turn %d:\n got %v %v\nwant %v %v", round, turn, got, gotSaved, want, st.saved)
		}
		made += len(gotSaved)
		if want["candidate"] == 1 && len(gotSaved) == 0 {
			blocked++
		}
	}
	if made < 500 || blocked < 200 {
		t.Fatalf("too few cases: %d made, %d blocked", made, blocked)
	}
}
