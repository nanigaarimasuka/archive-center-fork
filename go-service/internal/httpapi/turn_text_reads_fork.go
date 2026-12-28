package httpapi

import (
	"context"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// effectiveInputReader answers GetEffectiveInput for every turn of a session
// from one listing: few turns have such an input, and a query a turn took
// seconds in a long session. Without a listing each turn is asked for.
func (s *Server) effectiveInputReader(ctx context.Context, sid string) func(turn int) (*store.EffectiveInput, error) {
	lister, ok := s.Store.(store.EffectiveInputListStore)
	if !ok {
		return func(turn int) (*store.EffectiveInput, error) { return s.Store.GetEffectiveInput(ctx, sid, turn) }
	}
	inputs, err := lister.ListEffectiveInputs(ctx, sid, 0, 0)
	if err != nil {
		return func(turn int) (*store.EffectiveInput, error) { return s.Store.GetEffectiveInput(ctx, sid, turn) }
	}
	// Listed by turn and id, so the last one of a turn is its newest.
	byTurn := make(map[int]*store.EffectiveInput, len(inputs))
	for i := range inputs {
		byTurn[inputs[i].TurnIndex] = &inputs[i]
	}
	return func(turn int) (*store.EffectiveInput, error) {
		if input := byTurn[turn]; input != nil {
			return input, nil
		}
		return nil, store.ErrNotFound
	}
}

// latestTurnChatLogs lists the messages of a session's last turn. Sessions
// whose last turn is the starter (0) are listed whole, as 0 means no limit.
func (s *Server) latestTurnChatLogs(ctx context.Context, sid string) ([]store.ChatLog, error) {
	rows, err := s.Store.ListChatLogs(store.WithRowOutline(ctx), sid, 0, 0)
	if err != nil {
		return nil, err
	}
	latest := 0
	for _, row := range rows {
		latest = max(latest, row.TurnIndex)
	}
	return s.Store.ListChatLogs(ctx, sid, latest, latest)
}
