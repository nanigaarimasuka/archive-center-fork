package httpapi

import (
	"context"
	"sort"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// characterProjector brings the rows of one character together that were
// stored under several of its names.
type characterProjector struct {
	server *Server
	ctx    context.Context
	sid    string
	find   func(name string) characterSurface
	groups map[string]*projectedCharacter
	order  []*projectedCharacter
}

// characterSurface says which character a name stands for. A name without a
// reviewed identity stands for itself.
type characterSurface struct{ groupKey, label, stableID string }

type projectedCharacter struct {
	state    store.CharacterState
	stableID string
	aliases  []string
}

// canonicalCharacterReadProjection composes existing alias rows for display
// through the reviewed entity-identity owner. It does not rewrite stored rows
// or infer identity from display-name similarity.
func (s *Server) canonicalCharacterReadProjection(ctx context.Context, sid string, states []store.CharacterState, events []store.CharacterEvent) characterReadProjection {
	out := characterReadProjection{
		States: append([]store.CharacterState(nil), states...), Events: append([]store.CharacterEvent(nil), events...),
		Aliases: map[string][]string{}, StableIDs: map[string]string{},
	}
	resolver, ok := s.Store.(store.UniqueActiveEntitySurfaceIdentityResolver)
	if !ok || strings.TrimSpace(sid) == "" {
		return out
	}
	projector := characterProjector{server: s, ctx: ctx, sid: sid, groups: map[string]*projectedCharacter{}}
	projector.findNames(resolver, states, events)
	sort.SliceStable(out.States, func(i, j int) bool {
		if out.States[i].TurnIndex != out.States[j].TurnIndex {
			return out.States[i].TurnIndex > out.States[j].TurnIndex
		}
		return out.States[i].ID > out.States[j].ID
	})
	for _, state := range out.States {
		projector.add(state)
	}
	out.States = make([]store.CharacterState, 0, len(projector.order))
	for _, character := range projector.order {
		state := character.state
		state.PersonalityJSON = canonicalCharacterTypedProjectionForRead(state.PersonalityJSON, characterProfileContractVersion, character.stableID, state.CharacterName)
		state.SpeechStyleJSON = canonicalCharacterTypedProjectionForRead(state.SpeechStyleJSON, voiceBehaviorProjectionContractVersion, character.stableID, state.CharacterName)
		out.States = append(out.States, state)
		nameKey := comparableEntityKey(state.CharacterName)
		out.Aliases[nameKey] = character.aliases
		out.StableIDs[nameKey] = character.stableID
	}
	projector.addReviewedNames(&out)
	for index := range out.Events {
		if surface := projector.find(out.Events[index].CharacterName); surface.stableID != "" && surface.label != "" {
			out.Events[index].CharacterName = surface.label
		}
	}
	return out
}

// findNames looks up every name of the rows at once.
func (p *characterProjector) findNames(resolver store.UniqueActiveEntitySurfaceIdentityResolver, states []store.CharacterState, events []store.CharacterEvent) {
	names := []string{}
	for _, state := range states {
		if name := strings.TrimSpace(state.CharacterName); name != "" {
			names = append(names, name)
		}
	}
	for _, event := range events {
		names = append(names, strings.TrimSpace(event.CharacterName))
	}
	surfaces := lookupConcurrently(names, identityLookupConcurrency, func(name string) characterSurface {
		resolved, err := resolver.ResolveUniqueActiveEntityIdentityBySurface(p.ctx, p.sid, comparableEntityKey(name))
		stableID := strings.TrimSpace(resolved.StableEntityID)
		if err != nil || stableID == "" {
			return characterSurface{groupKey: "surface:" + name, label: name}
		}
		return characterSurface{groupKey: "entity:" + stableID, label: extractionFirstNonEmpty(resolved.CanonicalLabel, name), stableID: stableID}
	})
	p.find = func(name string) characterSurface { return surfaces[strings.TrimSpace(name)] }
}

// add takes the rows newest first: an older row fills only what the newer
// ones lack, so a profile or voice stored under an older alias is not lost.
func (p *characterProjector) add(state store.CharacterState) {
	name := strings.TrimSpace(state.CharacterName)
	if name == "" {
		return
	}
	surface := p.find(name)
	character := p.groups[surface.groupKey]
	if character == nil {
		character = &projectedCharacter{state: state, stableID: surface.stableID}
		character.state.CharacterName = surface.label
		p.groups[surface.groupKey] = character
		p.order = append(p.order, character)
	}
	if name != surface.label {
		character.aliases = appendUniqueString(character.aliases, name)
	}
	current := &character.state
	for _, field := range []struct {
		target          *string
		value, category string
	}{
		{&current.AppearanceJSON, state.AppearanceJSON, "/appearance"},
		{&current.PersonalityJSON, state.PersonalityJSON, "/personality"},
		{&current.StatusJSON, state.StatusJSON, "/status"},
		{&current.RelationshipsJSON, state.RelationshipsJSON, "/relationships"},
		{&current.SpeechStyleJSON, state.SpeechStyleJSON, "/speech_style"},
	} {
		if strings.TrimSpace(*field.target) == "" && strings.TrimSpace(field.value) != "" {
			*field.target = field.value
			current.FieldProvenanceJSON = provenanceWithCategory(current.FieldProvenanceJSON, state.FieldProvenanceJSON, field.category)
		}
	}
	if current.CreatedAt.IsZero() || (!state.CreatedAt.IsZero() && state.CreatedAt.Before(current.CreatedAt)) {
		current.CreatedAt = state.CreatedAt
	}
	if state.UpdatedAt.After(current.UpdatedAt) {
		current.UpdatedAt = state.UpdatedAt
	}
}

// provenanceWithCategory replaces where the fields of one category come from
// with what another row says about them.
func provenanceWithCategory(current, from, category string) string {
	inCategory := func(path string) bool { return path == category || strings.HasPrefix(path, category+"/") }
	fields := store.DecodeCharacterFieldProvenance(current)
	for path := range fields {
		if inCategory(path) {
			delete(fields, path)
		}
	}
	for path, provenance := range store.DecodeCharacterFieldProvenance(from) {
		if inCategory(path) {
			fields[path] = provenance
		}
	}
	if len(fields) == 0 {
		return ""
	}
	return mustCompactJSON(map[string]any{"contract_version": store.CharacterFieldProvenanceContract, "fields": fields})
}

// addReviewedNames adds the names that the identity catalog knows for the
// characters.
func (p *characterProjector) addReviewedNames(out *characterReadProjection) {
	catalog, ok := p.server.Store.(store.EntityIdentityCatalogReader)
	if !ok {
		return
	}
	surfaces, err := catalog.ListActiveEntityIdentitySurfaces(p.ctx, p.sid)
	if err != nil {
		return
	}
	ids := make([]string, len(surfaces))
	for i, surface := range surfaces {
		ids[i] = surface.StableEntityID
	}
	roots := p.server.characterIdentityRoots(p.ctx, p.sid, ids)
	nameKeys := map[string][]string{}
	for nameKey, stableID := range out.StableIDs {
		nameKeys[stableID] = append(nameKeys[stableID], nameKey)
	}
	for _, surface := range surfaces {
		label := strings.TrimSpace(surface.SurfaceText)
		if label == "" {
			continue
		}
		for _, nameKey := range nameKeys[roots[surface.StableEntityID]] {
			if comparableEntityKey(label) != nameKey {
				out.Aliases[nameKey] = appendUniqueString(out.Aliases[nameKey], label)
			}
		}
	}
}
