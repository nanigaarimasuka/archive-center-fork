package httpapi

import (
	"context"
	"sync"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

type characterNamesContextKey struct{}

// knownCharacterNames is the list of character names of one session, read once
// for a step that looks up many names.
type knownCharacterNames struct {
	mu    sync.Mutex
	sid   string
	names []string
	read  bool
}

// withCharacterNames lets the name lookups under ctx share one list of the
// session's character names. A save that can add a name must call
// forgetCharacterNames.
func withCharacterNames(ctx context.Context, sid string) context.Context {
	return context.WithValue(ctx, characterNamesContextKey{}, &knownCharacterNames{sid: sid})
}

func forgetCharacterNames(ctx context.Context) {
	if known, _ := ctx.Value(characterNamesContextKey{}).(*knownCharacterNames); known != nil {
		known.mu.Lock()
		known.read = false
		known.mu.Unlock()
	}
}

// characterNames lists the names of the characters that have a state.
func (s *Server) characterNames(ctx context.Context, sid string) ([]string, error) {
	known, _ := ctx.Value(characterNamesContextKey{}).(*knownCharacterNames)
	if known == nil || known.sid != sid {
		return s.readCharacterNames(ctx, sid)
	}
	known.mu.Lock()
	defer known.mu.Unlock()
	if !known.read {
		names, err := s.readCharacterNames(ctx, sid)
		if err != nil {
			return nil, err
		}
		known.names, known.read = names, true
	}
	return known.names, nil
}

func (s *Server) readCharacterNames(ctx context.Context, sid string) ([]string, error) {
	if lister, ok := s.Store.(store.CharacterNameLister); ok {
		return lister.ListCharacterNames(ctx, sid)
	}
	states, err := s.Store.ListCharacterStates(ctx, sid)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(states))
	for i, state := range states {
		names[i] = state.CharacterName
	}
	return names, nil
}
