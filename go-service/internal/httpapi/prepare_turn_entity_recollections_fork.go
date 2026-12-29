package httpapi

import (
	"cmp"
	"slices"
	"sort"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// selectPrepareTurnEntityRecollections chooses the characters' own memories
// that belong to the scene: of characters who are in it or are mentioned, and
// about what happens in it. Each character's best one comes first, so that the
// delivery budget, which is the only cap, reaches every character.
func selectPrepareTurnEntityRecollections(scene prepareTurnRecollectionContext, memories []store.Memory, private []store.ProtagonistEntityMemory, identityAliases map[string]any) prepareTurnEntityRecollections {
	run := newPrepareTurnEntityRecollectionRun(scene, private, identityAliases)
	run.sortCandidates()
	eligible := run.eligible(prepareTurnProtectedPrivateGuardIndex(memories))

	selected := make([]store.ProtagonistEntityMemory, 0, len(eligible))
	covered, ids, texts := map[string]bool{}, map[int64]bool{}, map[string]bool{}
	add := func(candidate *prepareTurnEntityRecollection) {
		item, owner := candidate.item, candidate.owner.identity
		if item.ID > 0 && ids[item.ID] {
			return
		}
		text := collapseTextKey(strings.Join(nonEmptyStrings([]string{owner, item.MemoryText, item.EvidenceExcerpt}), "\n"))
		if text != "" && texts[text] {
			run.drop(item, "subjective_memory_semantic_duplicate")
			return
		}
		selected = append(selected, *item)
		covered[owner], ids[item.ID], texts[text] = true, true, true
	}
	for _, candidate := range eligible {
		if owner := candidate.owner.identity; owner == "" || !covered[owner] {
			add(candidate)
		}
	}
	for _, candidate := range eligible {
		add(candidate)
	}
	run.result.Selected = selected
	return run.result
}

type prepareTurnEntityRecollections struct {
	Selected []store.ProtagonistEntityMemory
	// Dropped are the memories left out, with the reason.
	Dropped []prepareTurnDroppedRecollection
	// Scope are the characters of the input and of the scene.
	Scope prepareTurnRequestEntityScope
}

type prepareTurnDroppedRecollection struct {
	ID     int64
	Reason string
}

type prepareTurnEntityRecollection struct {
	item  *store.ProtagonistEntityMemory
	owner *prepareTurnRecollectionOwner
	// overlap is how many words the memory shares with the scene's characters
	// and the input, or -1 until it is asked for.
	overlap int
}

// prepareTurnRecollectionOwner is what the selection asks about a character. A
// long session has thousands of memories of a few characters.
type prepareTurnRecollectionOwner struct {
	key, name       string
	label, identity string
	mentionRank     int
	mentionPosition int
	inScene         bool
	// query finds the character's memories about the scene. It is nil if the
	// character is not in it, for the reason in absent.
	query  *prepareTurnPrivateOwnerQuery
	absent string
}

type prepareTurnEntityRecollectionRun struct {
	scene        *prepareTurnPrivateMemoryContext
	aliases      map[string][]string
	candidates   []*prepareTurnEntityRecollection
	owners       []*prepareTurnRecollectionOwner
	sceneTerms   []string
	anyoneInside bool
	result       prepareTurnEntityRecollections
}

func newPrepareTurnEntityRecollectionRun(scene prepareTurnRecollectionContext, private []store.ProtagonistEntityMemory, identityAliases map[string]any) *prepareTurnEntityRecollectionRun {
	run := &prepareTurnEntityRecollectionRun{aliases: prepareTurnExplicitAliasLists(identityAliases)}
	byNames := map[[2]string]*prepareTurnRecollectionOwner{}
	labels := []string{}
	for i := range private {
		item := &private[i]
		names := [2]string{item.OwnerEntityKey, item.OwnerEntityName}
		owner := byNames[names]
		if owner == nil {
			owner = &prepareTurnRecollectionOwner{
				key: names[0], name: names[1],
				label: prepareTurnMemoryOwnerLabel(names[0], names[1]), identity: prepareTurnMemoryOwnerIdentity(names[0], names[1]),
			}
			byNames[names] = owner
			run.owners = append(run.owners, owner)
			labels = append(labels, owner.label)
		}
		run.candidates = append(run.candidates, &prepareTurnEntityRecollection{item: item, owner: owner, overlap: -1})
	}
	scope := buildPrepareTurnRequestEntityScopeWithAliases(scene.rawUserInput, scene.currentEntities, labels, identityAliases, scene.currentAssistantContext, scene.previousEventSummary)
	if len(scope.Scene) > 0 {
		scene.currentEntities = strings.TrimSpace(strings.Join(nonEmptyStrings([]string{scene.currentEntities, strings.Join(scope.Scene, "\n")}), "\n"))
	}
	run.result.Scope = scope
	run.sceneTerms = prepareTurnRecallTerms(prepareTurnEntityScopeQuery(scene.rawUserInput, scope.Direct, scope.Scene))
	run.scene = newPrepareTurnPrivateMemoryContext(scene)
	for _, owner := range run.owners {
		run.describe(owner)
	}
	// Two spellings of one identity stand for the same character.
	present := map[string]bool{}
	for _, owner := range run.owners {
		if owner.inScene {
			present[owner.identity] = true
		}
	}
	for _, owner := range run.owners {
		owner.inScene = present[owner.identity]
	}
	run.anyoneInside = len(present) > 0
	return run
}

func (run *prepareTurnEntityRecollectionRun) describe(owner *prepareTurnRecollectionOwner) {
	input, scope := run.scene.rawUserInput, run.result.Scope
	owner.mentionRank = prepareTurnDirectEntityMentionRank(input, owner.label, run.aliases)
	owner.mentionPosition = prepareTurnEntityMentionPosition(input, owner.label, run.aliases)
	owner.inScene = prepareTurnRelationshipNameInList(owner.label, scope.Direct) || prepareTurnRelationshipNameInList(owner.label, scope.Scene)

	names := prepareTurnOwnerTokens(owner.key, owner.name)
	if len(names) == 0 {
		owner.absent = "missing_owner_entity"
		return
	}
	for _, name := range []string{owner.name, owner.key, owner.identity} {
		for _, alias := range run.aliases[normalizePrepareTurnEntityNeedle(name)] {
			if !slices.Contains(names, alias) {
				names = append(names, alias)
			}
		}
	}
	if !prepareTurnAnyOwnerTokenMatches(names, input) && !prepareTurnAnyOwnerTokenMatches(names, run.scene.currentEntities) {
		owner.absent = "owner_not_in_current_input_or_observed_scene"
		return
	}
	owner.query = run.scene.ownerQuery(names)
}

// prepareTurnEntityMentionPosition is where the input first names a character,
// or after its end if it does not.
func prepareTurnEntityMentionPosition(rawUserInput, ownerName string, aliases map[string][]string) int {
	haystack := strings.ToLower(rawUserInput)
	first := len(haystack) + 1
	for _, name := range append([]string{ownerName}, aliases[normalizePrepareTurnEntityNeedle(ownerName)]...) {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || !prepareTurnRecallContainsAnchor(rawUserInput, name) {
			continue
		}
		if position := strings.Index(haystack, name); position >= 0 {
			first = min(first, position)
		}
	}
	return first
}

// sortCandidates puts the memories of mentioned characters first, in the order
// of the input, and the most fitting ones of a character before its others.
func (run *prepareTurnEntityRecollectionRun) sortCandidates() {
	sort.SliceStable(run.candidates, func(i, j int) bool {
		a, b := run.candidates[i], run.candidates[j]
		if a.owner.mentionRank != b.owner.mentionRank {
			return a.owner.mentionRank > b.owner.mentionRank
		}
		if a.owner.identity != b.owner.identity {
			return a.owner.mentionPosition < b.owner.mentionPosition
		}
		return cmp.Or(
			cmp.Compare(run.overlap(b), run.overlap(a)), cmp.Compare(b.item.EmotionalWeight, a.item.EmotionalWeight),
			cmp.Compare(b.item.Importance10, a.item.Importance10), cmp.Compare(b.item.SourceTurn, a.item.SourceTurn), cmp.Compare(b.item.ID, a.item.ID),
		) < 0
	})
}

func (run *prepareTurnEntityRecollectionRun) overlap(candidate *prepareTurnEntityRecollection) int {
	if candidate.overlap < 0 {
		candidate.overlap = prepareTurnDistinctiveRecallOverlapCount(run.sceneTerms, privateMemoryText(candidate.item, " "))
	}
	return candidate.overlap
}

func (run *prepareTurnEntityRecollectionRun) eligible(protected map[string]bool) []*prepareTurnEntityRecollection {
	eligible := []*prepareTurnEntityRecollection{}
	for _, candidate := range run.candidates {
		item, owner := candidate.item, candidate.owner
		switch {
		case !prepareTurnNonPlayerRole(item.OwnerEntityRole):
			run.drop(item, "non_npc_memory_domain")
		case item.SecretGuard && prepareTurnProtectedMemoryOwnsPrivateGuard(protected, *item):
			run.drop(item, "protected_secret_owned_by_protected_lane")
		case run.anyoneInside && !owner.inScene:
			run.drop(item, "owner_not_confirmed_in_current_input")
		case owner.query == nil:
			run.drop(item, owner.absent)
		case !owner.query.matches(item):
			run.drop(item, "subjective_memory_irrelevant_to_current_request")
		default:
			eligible = append(eligible, candidate)
		}
	}
	return eligible
}

func prepareTurnNonPlayerRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "npc", "supporting_character", "supporting-character":
		return true
	}
	return false
}

func (run *prepareTurnEntityRecollectionRun) drop(item *store.ProtagonistEntityMemory, reason string) {
	run.result.Dropped = append(run.result.Dropped, prepareTurnDroppedRecollection{item.ID, reason})
}
