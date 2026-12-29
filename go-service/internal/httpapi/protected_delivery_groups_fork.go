package httpapi

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// protectedKind is a list of guarded knowledge in the summary of a memory, and
// the field of its entries that says when it may be told.
type protectedKind struct{ field, policy string }

var protectedKinds = []protectedKind{
	{"protected_secrets", "disclosure_policy"},
	{"character_identity_accuracy", "reveal_policy"},
}

// protectedDisclosure is the latest word on whether a piece of knowledge is
// still guarded.
type protectedDisclosure struct {
	turn    int
	guarded bool
	source  store.Memory
}

// protectedGrouping brings together the guarded knowledge that several
// memories repeat, so that it is delivered once.
type protectedGrouping struct {
	prepared *prepareTurnRequestPreparation
	selected map[string]bool // the memories that may carry a group
	latest   map[string]protectedDisclosure
	groups   map[string]*prepareTurnProtectedDeliveryGroup
	order    []string
	members  map[string]bool // the selected memories that are in a group
}

// buildPrepareTurnProtectedDeliveryGroupsPrepared groups the guarded knowledge
// of the selected memories by the memory that is to deliver it. It also says
// which selected memories are part of a group.
func buildPrepareTurnProtectedDeliveryGroupsPrepared(selection prepareTurnMemoryLaneSelection, prepared *prepareTurnRequestPreparation, canonicalMemories ...store.Memory) (map[string][]prepareTurnProtectedDeliveryGroup, map[string]bool) {
	grouping := protectedGrouping{
		prepared: prepared, selected: map[string]bool{}, latest: map[string]protectedDisclosure{},
		groups: map[string]*prepareTurnProtectedDeliveryGroup{}, members: map[string]bool{},
	}
	selectedItems := []store.Memory{}
	for _, lane := range [][]store.Memory{selection.VectorRelevant, selection.Relevant, selection.Deep, selection.Recent} {
		for _, item := range lane {
			if prepared.guard(item).Active {
				grouping.selected[prepareTurnMemoryLaneKey(item)] = true
			}
		}
		selectedItems = append(selectedItems, lane...)
	}
	for _, item := range selection.ProtectedSelected {
		grouping.selected[prepareTurnMemoryLaneKey(item)] = true
	}
	selectedItems = append(selectedItems, selection.ProtectedSelected...)
	candidates := selection.ProtectedCandidates
	if len(candidates) == 0 {
		candidates = selectedItems
	}
	// Resolve the current disclosure of the same recorded secret before
	// rendering historical guards. Canonical rows themselves remain unchanged.
	for _, memories := range [][]store.Memory{canonicalMemories, candidates, selectedItems} {
		grouping.readDisclosures(memories)
	}
	for _, item := range candidates {
		parsed := prepared.sourceMap(item.SummaryJSON)
		for _, kind := range protectedKinds {
			for ordinal, raw := range sliceFromAny(parsed[kind.field]) {
				if knowledge := mapFromAny(raw); protectedSecretRequiresGuard(knowledge, kind.policy) {
					grouping.add(item, kind.field, ordinal, knowledge)
				}
			}
		}
	}
	return grouping.byRepresentative(), grouping.members
}

func (g *protectedGrouping) readDisclosures(memories []store.Memory) {
	for _, item := range memories {
		parsed := g.prepared.sourceMap(item.SummaryJSON)
		for _, kind := range protectedKinds {
			for _, raw := range sliceFromAny(parsed[kind.field]) {
				knowledge := mapFromAny(raw)
				key := prepareTurnProtectedKnowledgeKey(item.ChatSessionID, kind.field, knowledge)
				if key == "" {
					continue
				}
				guarded := protectedSecretRequiresGuard(knowledge, kind.policy)
				previous, found := g.latest[key]
				if !found || item.TurnIndex > previous.turn || item.TurnIndex == previous.turn && !guarded {
					g.latest[key] = protectedDisclosure{turn: item.TurnIndex, guarded: guarded, source: item}
				}
			}
		}
	}
}

const protectedSecretFactPrefix = "protected-secret-fact:"

// protectedGroupKey is the same for entries that repeat each other. A shared
// owner, category or subject does not identify a secret: repeated claims are
// brought together only with their recorded artifact and knowledge boundary.
func protectedGroupKey(item store.Memory, field string, ordinal int, knowledge map[string]any) string {
	hashed := func(prefix string, parts ...string) string {
		return fmt.Sprintf("%s%x", prefix, sha256.Sum256([]byte(strings.Join(parts, "\x1f"))))
	}
	if field == "protected_secrets" {
		if claim := extractionFirstNonEmpty(stringFromMap(knowledge, "summary"), stringFromMap(knowledge, "secret_summary"), stringFromMap(knowledge, "text")); claim != "" {
			boundary := preciseMemorySemanticPayload(knowledge, []string{"artifact_id", "secret_id", "identity_id", "source_occurrence_id", "subject", "owner", "secret_kind", "knowledge_scope", "owner_entity_id", "knower_entity_id", "visibility", "privacy_guard", "reveal_policy", "disclosure_policy"})
			return hashed(protectedSecretFactPrefix, item.ChatSessionID, field, strings.Join(strings.Fields(claim), " "), mustCompactJSON(boundary))
		}
	}
	place := fmt.Sprintf("ordinal:%d", ordinal)
	if artifactID := strings.TrimSpace(extractionFirstNonEmpty(
		extractionStringFromAny(knowledge["artifact_id"]),
		extractionStringFromAny(knowledge["secret_id"]),
		extractionStringFromAny(knowledge["identity_id"]),
		extractionStringFromAny(knowledge["source_occurrence_id"]),
	)); artifactID != "" {
		place = "artifact:" + artifactID
	}
	occurrence := prepareTurnMemorySourceOccurrenceKey(item)
	if occurrence == "" {
		return hashed("protected-distinct-row:", prepareTurnMemoryLaneKey(item), field, place, mustCompactJSON(knowledge))
	}
	identity := map[string]any{}
	for _, key := range []string{"knowledge_scope", "owner_entity_id", "knower_entity_id", "visibility", "privacy_guard", "reveal_policy", "disclosure_policy"} {
		identity[key] = knowledge[key]
	}
	return hashed("protected-source-group:", occurrence, field, place, mustCompactJSON(identity), mustCompactJSON(knowledge))
}

func (g *protectedGrouping) add(item store.Memory, field string, ordinal int, knowledge map[string]any) {
	groupKey := protectedGroupKey(item, field, ordinal, knowledge)
	group := g.groups[groupKey]
	if group == nil {
		group = &prepareTurnProtectedDeliveryGroup{CoverageKey: groupKey, ProtectionField: field}
		g.groups[groupKey] = group
		g.order = append(g.order, groupKey)
	}
	group.SourceRowIDs = appendUniquePrepareTurnSourceRowID(group.SourceRowIDs, prepareTurnMemorySourceRowID(item))
	itemKey := prepareTurnMemoryLaneKey(item)
	if !g.selected[itemKey] {
		return
	}
	g.members[itemKey] = true
	if group.Representative != "" && !(strings.HasPrefix(groupKey, protectedSecretFactPrefix) && tellsSecretBetter(item, knowledge, group)) {
		return
	}
	group.Representative = itemKey
	group.Memory = item
	group.ProtectedItems = []any{knowledge}
	group.Disclosure = nil
	if latest, found := g.latest[prepareTurnProtectedKnowledgeKey(item.ChatSessionID, field, knowledge)]; found && !latest.guarded {
		group.Disclosure = &latest.source
	}
}

// tellsSecretBetter prefers the latest observation; within that turn the most
// complete recorded boundary, then the latest row. Conflicting historical
// scopes are never united, nor is a missing knower inferred.
func tellsSecretBetter(item store.Memory, knowledge map[string]any, group *prepareTurnProtectedDeliveryGroup) bool {
	if item.TurnIndex != group.Memory.TurnIndex {
		return item.TurnIndex > group.Memory.TurnIndex
	}
	completeness := prepareTurnProtectedBoundaryCompleteness(knowledge)
	previous := prepareTurnProtectedBoundaryCompleteness(mapFromAny(group.ProtectedItems[0]))
	if completeness != previous {
		return completeness > previous
	}
	return item.ID > group.Memory.ID
}

// byRepresentative returns the groups that a selected memory carries, with
// only the knowledge of the group left in the summary of that memory.
func (g *protectedGrouping) byRepresentative() map[string][]prepareTurnProtectedDeliveryGroup {
	out := map[string][]prepareTurnProtectedDeliveryGroup{}
	for _, key := range g.order {
		group := g.groups[key]
		if group.Representative == "" {
			continue
		}
		parsed := maps.Clone(g.prepared.sourceMap(group.Memory.SummaryJSON))
		for _, kind := range protectedKinds {
			delete(parsed, kind.field)
		}
		parsed[group.ProtectionField] = group.ProtectedItems
		encoded, err := json.Marshal(parsed)
		if err != nil {
			continue
		}
		group.Memory.SummaryJSON = string(encoded)
		out[group.Representative] = append(out[group.Representative], *group)
	}
	return out
}
