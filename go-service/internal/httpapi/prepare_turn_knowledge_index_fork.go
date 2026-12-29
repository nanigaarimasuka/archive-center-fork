package httpapi

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// prepareTurnKnowledgeRow is a stored row, with the refs that name the facts it
// is about.
type prepareTurnKnowledgeRow struct {
	session string
	refs    []string
}

// knowledgeRecord is something that can be linked to a fact: a row, or an item
// in the summary of a memory.
type knowledgeRecord struct {
	key, session string
	payload      map[string]any
	refs         []string // what it refers to
	boundaries   []*prepareTurnKnowledgeBoundaryRecord
	memory       string // the memory an item is in
}

// knowledgeRecordOf returns nothing for a payload that can neither be linked
// nor link others, which is true for most.
func knowledgeRecordOf(key, session string, payload map[string]any, boundaries []map[string]any) *knowledgeRecord {
	refs := prepareTurnKnowledgeRefs(payload)
	if len(refs) == 0 && len(boundaries) == 0 && payload["secret_id"] == nil {
		return nil
	}
	record := &knowledgeRecord{key: key, session: session, payload: payload, refs: refs}
	for _, boundary := range boundaries {
		if stringFromMap(boundary, "protected_fact_ref") == "" {
			boundary["protected_fact_ref"] = key
		}
		record.boundaries = append(record.boundaries, newPrepareTurnKnowledgeBoundaryRecord(boundary))
	}
	return record
}

// aliases are the names of the record itself. Only these export acquired scope.
// Source references are incoming edges, not aliases for unrelated facts in
// their parent.
func (record *knowledgeRecord) aliases() []string {
	own := map[string]any{}
	for _, name := range []string{"fact_ref", "fact_id", "canonical_fact_id", "lifecycle_key", "pending_thread_key", "thread_key"} {
		own[name] = record.payload[name]
	}
	names := appendUniqueStringValues([]string{record.key}, prepareTurnKnowledgeRefs(own)...)
	return appendUniqueStringValues(names, prepareTurnKnowledgeRefValues(record.payload["secret_id"])...)
}

// buildPrepareTurnKnowledgeIndex links what is known about who may know a fact
// to every record about that fact.
func buildPrepareTurnKnowledgeIndex(input prepareTurnAssemblyInput) *prepareTurnKnowledgeIndex {
	b := &knowledgeIndexBuilder{
		byRef: map[string][]*prepareTurnKnowledgeBoundaryRecord{}, linked: map[string]map[string]bool{},
		rows: make(map[string]prepareTurnKnowledgeRow, len(input.Memories)+len(input.Evidence)+len(input.CharacterStates)),
	}
	b.readMemories(input.Memories)
	b.readRows(input)
	b.readSummaries(input.ResumePack)
	for _, record := range b.records {
		if len(record.boundaries) == 0 {
			continue
		}
		b.link(record.session, record.aliases(), record.boundaries)
		if record.memory != "" {
			// An explicit source_memory_id can read original scoped facts. Never
			// export a child's acquired scope through the aggregate memory row.
			b.link(record.session, []string{record.memory}, record.boundaries)
		}
	}
	b.linkOriginalFacts()
	b.followRefs()
	return &prepareTurnKnowledgeIndex{byRef: b.byRef, rows: b.rows}
}

type knowledgeIndexBuilder struct {
	records []*knowledgeRecord
	rows    map[string]prepareTurnKnowledgeRow
	byRef   map[string][]*prepareTurnKnowledgeBoundaryRecord
	linked  map[string]map[string]bool // the encoded boundaries of every ref
}

// link adds the boundaries to the refs, and tells whether one was new.
func (b *knowledgeIndexBuilder) link(session string, refs []string, boundaries []*prepareTurnKnowledgeBoundaryRecord) bool {
	if len(boundaries) == 0 {
		return false
	}
	changed := false
	for _, ref := range refs {
		key := session + "\x1f" + ref
		if b.linked[key] == nil {
			b.linked[key] = map[string]bool{}
		}
		for _, boundary := range boundaries {
			if !b.linked[key][boundary.encoded] {
				b.linked[key][boundary.encoded] = true
				b.byRef[key] = append(b.byRef[key], boundary)
				changed = true
			}
		}
	}
	return changed
}

// readMemories reads the items of the memories' summaries. The memory itself
// only tells where they are from; it is not another name for each of them.
func (b *knowledgeIndexBuilder) readMemories(memories []store.Memory) {
	rows := make([]prepareTurnKnowledgeRow, len(memories))
	items := make([][]*knowledgeRecord, len(memories))
	prepareTurnParallelFor(len(memories), func(i int) {
		memory := &memories[i]
		summary := parseJSONMapShared(memory.SummaryJSON)
		rows[i] = prepareTurnKnowledgeRow{memory.ChatSessionID, prepareTurnKnowledgeRefs(summary)}
		for _, field := range slices.Sorted(maps.Keys(summary)) {
			for ordinal, raw := range sliceFromAny(summary[field]) {
				item := mapFromAny(raw)
				key := fmt.Sprintf("memories:%d/%s/%d", memory.ID, field, ordinal)
				if record := knowledgeRecordOf(key, memory.ChatSessionID, item, knowledgeBoundariesOfItem(field, item)); record != nil {
					record.memory = prepareTurnPriorityStoredOccurrence("memories", memory.ID, "")
					items[i] = append(items[i], record)
				}
			}
		}
	})
	for i := range memories {
		b.rows[prepareTurnPriorityStoredOccurrence("memories", memories[i].ID, "")] = rows[i]
		b.records = append(b.records, items[i]...)
	}
}

func knowledgeBoundariesOfItem(field string, item map[string]any) []map[string]any {
	var guarded bool
	switch field {
	case "protected_secrets":
		guarded = protectedSecretRequiresGuard(item, "disclosure_policy")
	case "character_identity_accuracy":
		guarded = protectedSecretRequiresGuard(item, "reveal_policy")
	case "belief_updates", "subjective_entity_memories", "user_interaction_profile", "body_events":
		guarded = true // Existing scoped extraction buckets.
	default:
		// Reuse the existing scope owner for supplied unknown/suspected/
		// misinformed metadata, even without a separate visibility flag.
		guarded = publicMemoryProjectionHasScopedMaterial(item) || len(prepareTurnOwnKnowledgeBoundary(item)) > 0
	}
	if !guarded {
		item = map[string]any{"knowledge_boundaries": item["knowledge_boundaries"]}
	}
	boundaries := prepareTurnOwnKnowledgeBoundary(item, guarded)
	for _, boundary := range boundaries {
		if stringFromMap(boundary, "fact_type") == "" {
			boundary["fact_type"] = field
		}
	}
	return boundaries
}

// addRows reads count rows of a table.
func (b *knowledgeIndexBuilder) addRows(table string, count int, read func(i int) (id int64, session string, payload map[string]any)) {
	keys, rows, records := make([]string, count), make([]prepareTurnKnowledgeRow, count), make([]*knowledgeRecord, count)
	prepareTurnParallelFor(count, func(i int) {
		id, session, payload := read(i)
		keys[i] = prepareTurnPriorityStoredOccurrence(table, id, "")
		if table == "character_states" { // like a memory, about many things
			rows[i].session = session
			return
		}
		records[i] = knowledgeRecordOf(keys[i], session, payload, prepareTurnOwnKnowledgeBoundary(payload))
		rows[i] = prepareTurnKnowledgeRow{session: session}
		if records[i] != nil {
			rows[i].refs = records[i].refs
		}
	})
	for i, record := range records {
		b.rows[keys[i]] = rows[i]
		if record != nil {
			b.records = append(b.records, record)
		}
	}
}

func (b *knowledgeIndexBuilder) readRows(input prepareTurnAssemblyInput) {
	// joined returns the fields of both, those of the first if both have one.
	joined := func(first, second string) map[string]any {
		payload := maps.Clone(parseJSONMapShared(second))
		maps.Copy(payload, parseJSONMapShared(first))
		return payload
	}
	b.addRows("pending_threads", len(input.PendingThreads), func(i int) (int64, string, map[string]any) {
		row := &input.PendingThreads[i]
		payload := joined(row.HookMetadataJSON, row.DetailsJSON)
		payload["thread_key"], payload["description"] = row.ThreadKey, row.Description
		return row.ID, row.ChatSessionID, payload
	})
	b.addRows("storylines", len(input.Storylines), func(i int) (int64, string, map[string]any) {
		row := &input.Storylines[i]
		payload := joined(row.KeyPointsJSON, row.OngoingTensionsJSON)
		payload["source_refs"], payload["description"] = refsInJSON(row.KeyPointsJSON, row.OngoingTensionsJSON), row.CurrentContext
		return row.ID, row.ChatSessionID, payload
	})
	b.addRows("episode_summaries", len(input.EpisodeSummaries), func(i int) (int64, string, map[string]any) {
		row := &input.EpisodeSummaries[i]
		payload := maps.Clone(parseJSONMapShared(row.OpenLoopsJSON))
		payload["source_refs"], payload["summary"] = refsInJSON(row.OpenLoopsJSON, row.KeyEvents, row.RelationshipChangesJSON), row.SummaryText
		return row.ID, row.ChatSessionID, payload
	})
	b.addRows("direct_evidence_records", len(input.Evidence), func(i int) (int64, string, map[string]any) {
		row := &input.Evidence[i]
		payload := maps.Clone(parseJSONMapShared(row.LineageJSON))
		payload["source_refs"], payload["text"] = prepareTurnKnowledgeJSONRefs(row.LineageJSON), row.EvidenceText
		return row.ID, row.ChatSessionID, payload
	})
	b.addRows("character_states", len(input.CharacterStates), func(i int) (int64, string, map[string]any) {
		return input.CharacterStates[i].ID, input.CharacterStates[i].ChatSessionID, nil
	})
	b.addRows("world_rules", len(input.WorldRules), func(i int) (int64, string, map[string]any) {
		row := &input.WorldRules[i]
		return row.ID, row.ChatSessionID, parseJSONMapShared(row.ValueJSON)
	})
	b.addRows("canonical_state_layers", len(input.CanonicalLayers), func(i int) (int64, string, map[string]any) {
		row := &input.CanonicalLayers[i]
		return row.ID, row.ChatSessionID, parseJSONMapShared(row.Content)
	})
	b.addRows("protagonist_entity_memories", len(input.CharacterPrivateMemories), func(i int) (int64, string, map[string]any) {
		row := &input.CharacterPrivateMemories[i]
		return row.ID, row.SourceChatSessionID, map[string]any{"source_refs": prepareTurnKnowledgeJSONRefs(row.TagsJSON)}
	})
}

// refsInJSON returns the refs of several JSON fields together.
func refsInJSON(fields ...string) []string {
	refs := []string{}
	for _, field := range fields {
		refs = appendUniqueStringValues(refs, prepareTurnKnowledgeJSONRefs(field)...)
	}
	return refs
}

func (b *knowledgeIndexBuilder) readSummaries(pack *store.ResumePack) {
	if pack == nil {
		return
	}
	add := func(table string, id int64, session string, fields ...string) {
		b.addRows(table, 1, func(int) (int64, string, map[string]any) {
			return id, session, map[string]any{"source_refs": refsInJSON(fields...)}
		})
	}
	if row := pack.Chapter; row != nil {
		add("chapter_summaries", row.ID, row.ChatSessionID, row.OpenLoopsJSON, row.RelationshipChangesJSON, row.WorldChangesJSON, row.CallbackCandidatesJSON)
	}
	if row := pack.Arc; row != nil {
		add("arc_summaries", row.ID, row.ChatSessionID, row.KeyTurningPointsJSON, row.ActivePromisesJSON, row.UnresolvedDebtsJSON, row.ResolvedPayoffsJSON,
			row.CallbackCandidatesJSON, row.FuturePayoffCandidatesJSON, row.IrreversibleTurnsJSON, row.CallbackDebtsJSON, row.RelationshipPivotsJSON)
	}
	if row := pack.Saga; row != nil {
		add("saga_digests", row.ID, row.ChatSessionID, row.PersistentFactsJSON, row.NeverDropCandidatesJSON)
	}
}

// linkOriginalFacts keeps original same-fact and record-target bindings. A
// reference to a separately declared fact is incoming provenance, not an alias
// exporting this fact's own scope to that fact and its other descendants.
func (b *knowledgeIndexBuilder) linkOriginalFacts() {
	declared := map[string]bool{}
	for _, record := range b.records {
		for _, name := range []string{"fact_id", "canonical_fact_id", "fact_ref", "secret_id"} {
			for _, ref := range prepareTurnKnowledgeRefValues(record.payload[name]) {
				declared[record.session+"\x1f"+ref] = true
			}
		}
	}
	for _, record := range b.records {
		if record.memory == "" || len(record.boundaries) == 0 {
			continue
		}
		refs, item := record.refs, record.payload
		if extractionFirstNonEmpty(stringFromMap(item, "fact_id"), stringFromMap(item, "canonical_fact_id"), stringFromMap(item, "fact_ref"), stringFromMap(item, "secret_id")) != "" {
			own := record.aliases()
			refs = slices.DeleteFunc(slices.Clone(refs), func(ref string) bool {
				return declared[record.session+"\x1f"+ref] && !slices.Contains(own, ref)
			})
		}
		b.link(record.session, refs, record.boundaries)
	}
}

// followRefs follows explicit references through logical downstream records.
// Aggregate memory/character rows never become aliases for every co-turn fact.
func (b *knowledgeIndexBuilder) followRefs() {
	reached := b.reachedRecords()
	names := make([][]string, len(reached))
	for i, record := range reached {
		names[i] = record.aliases()
	}
	for changed := true; changed; {
		changed = false
		for i, record := range reached {
			for _, ref := range record.refs {
				changed = b.link(record.session, names[i], b.byRef[record.session+"\x1f"+ref]) || changed
			}
		}
	}
}

// reachedRecords returns the records that refer to something with a boundary,
// directly or through others, by key. There are few of them.
func (b *knowledgeIndexBuilder) reachedRecords() []*knowledgeRecord {
	names := map[string]bool{}
	for key := range b.byRef {
		names[key] = true
	}
	reached := make([]bool, len(b.records))
	found := []*knowledgeRecord{}
	for size := -1; size != len(names); {
		size = len(names)
		isNew := make([]bool, len(b.records))
		prepareTurnParallelFor(len(b.records), func(i int) {
			record := b.records[i]
			isNew[i] = !reached[i] && slices.ContainsFunc(record.refs, func(ref string) bool { return names[record.session+"\x1f"+ref] })
		})
		for i, record := range b.records {
			if isNew[i] {
				reached[i] = true
				found = append(found, record)
				for _, name := range record.aliases() {
					names[record.session+"\x1f"+name] = true
				}
			}
		}
	}
	slices.SortStableFunc(found, func(a, b *knowledgeRecord) int { return cmp.Compare(a.key, b.key) })
	return found
}
