package httpapi

import (
	"context"
	"slices"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// saveReferenceExtractionCandidates saves what the model found in one part of a
// document, for review. A record that is there already is used again.
func saveReferenceExtractionCandidates(ctx context.Context, ref store.ReferenceLibraryStore, doc *store.ReferenceDocument, parsed map[string]any, sourceChunk string, chunkIndex int) (map[string]int, []string, error) {
	saver := referenceExtractionSaver{
		ref: ref, doc: doc, source: sourceChunk, chunk: chunkIndex,
		counts:   map[string]int{"timeline": 0, "entities": 0, "claims": 0},
		warnings: append([]string{}, stringSliceFromAny(parsed["warnings"])...),
		nodes:    map[string]store.ReferenceTimelineNode{}, entities: map[string]store.ReferenceEntity{}, claims: map[string]store.ReferenceClaim{},
	}
	err := saver.load(ctx)
	if err == nil {
		err = saver.saveTimeline(ctx, sliceFromAny(parsed["timeline"]))
	}
	if err == nil {
		err = saver.saveEntities(ctx, sliceFromAny(parsed["entities"]))
	}
	if err == nil {
		err = saver.saveClaims(ctx, sliceFromAny(parsed["claims"]))
	}
	return saver.counts, saver.warnings, err
}

type referenceExtractionSaver struct {
	ref      store.ReferenceLibraryStore
	doc      *store.ReferenceDocument
	source   string
	chunk    int
	counts   map[string]int
	warnings []string
	nodes    map[string]store.ReferenceTimelineNode // by branch and key
	entities map[string]store.ReferenceEntity       // by name and by alias
	claims   map[string]store.ReferenceClaim        // by type and text
}

func (s *referenceExtractionSaver) load(ctx context.Context) error {
	nodes, err := s.ref.ListReferenceTimelineNodes(ctx, s.doc.WorkID, s.doc.ContinuityID, "")
	if err != nil {
		return err
	}
	for _, node := range nodes {
		s.nodes[referenceNodeKey(node.BranchKey, node.NodeKey)] = node
	}
	entities, err := s.ref.ListReferenceEntities(ctx, s.doc.WorkID, s.doc.ContinuityID, "")
	if err != nil {
		return err
	}
	aliasesOf, err := referenceEntityAliasReader(ctx, s.ref, s.doc.WorkID, s.doc.ContinuityID)
	if err != nil {
		return err
	}
	for _, entity := range entities {
		s.entities[normalizeReferenceText(entity.CanonicalName)] = entity
	}
	for _, entity := range entities {
		aliases, err := aliasesOf(entity.EntityID)
		if err != nil {
			return err
		}
		for _, alias := range aliases {
			s.knownAs(alias.AliasText, entity)
		}
	}
	claims, err := s.ref.ListReferenceClaims(ctx, s.doc.WorkID, s.doc.ContinuityID, "", "")
	if err != nil {
		return err
	}
	for _, claim := range claims {
		s.claims[referenceClaimKey(claim.ClaimType, claim.ClaimText)] = claim
	}
	return nil
}

func referenceNodeKey(branch, key string) string {
	return strings.ToLower(defaultReferenceString(branch, "main")) + "\x00" + strings.ToLower(strings.TrimSpace(key))
}

func referenceClaimKey(claimType, text string) string {
	return strings.ToLower(strings.TrimSpace(claimType)) + "\x00" + normalizeReferenceText(text)
}

// knownAs adds a further name. A name that is taken stays with its owner.
func (s *referenceExtractionSaver) knownAs(alias string, entity store.ReferenceEntity) {
	key := normalizeReferenceText(alias)
	if _, taken := s.entities[key]; !taken && key != "" {
		s.entities[key] = entity
	}
}

// nodeID finds the event that a branch means by a key: its own one, or else the
// one of the main branch.
func (s *referenceExtractionSaver) nodeID(branch, key string) string {
	if strings.TrimSpace(key) == "" {
		return ""
	}
	if node, found := s.nodes[referenceNodeKey(branch, key)]; found {
		return node.NodeID
	}
	return s.nodes[referenceNodeKey("main", key)].NodeID
}

func (s *referenceExtractionSaver) warn(text, about string) {
	s.warnings = append(s.warnings, text+": "+truncateRunes(about, 100))
}

// evidence is the excerpt as the source has it, "" if it is not there.
func (s *referenceExtractionSaver) evidence(kind, name string, item map[string]any) string {
	excerpt := stringFromMap(item, "evidence_excerpt")
	evidence := referenceGroundedSourceExcerpt(s.source, excerpt)
	if strings.TrimSpace(excerpt) != "" && evidence == "" {
		s.warn(kind+" evidence excerpt was not found in source", name)
	}
	return evidence
}

func (s *referenceExtractionSaver) saveTimeline(ctx context.Context, found []any) error {
	waiting := []store.ReferenceTimelineNode{}
	parents := map[string]string{} // the key of the parent by the id of the event
	for _, raw := range found {
		item := mapFromAny(raw)
		key, label := strings.TrimSpace(stringFromMap(item, "node_key")), strings.TrimSpace(stringFromMap(item, "label"))
		if key == "" || label == "" {
			continue
		}
		branch := defaultReferenceString(stringFromMap(item, "branch_key"), "main")
		old, known := s.nodes[referenceNodeKey(branch, key)]
		node := store.ReferenceTimelineNode{
			NodeID: old.NodeID, WorkID: s.doc.WorkID, ContinuityID: s.doc.ContinuityID, NodeKey: key, Label: label,
			Ordinal: int64(intFromAny(item["ordinal"], 0)), ParentNodeID: old.ParentNodeID, BranchKey: branch,
			NodeKind: defaultReferenceString(stringFromMap(item, "node_kind"), "event"), MetadataJSON: old.MetadataJSON, ReviewStatus: "pending",
		}
		if !known {
			node.NodeID = referenceStableID("timeline", s.doc.WorkID, s.doc.ContinuityID, branch, key)
		}
		if evidence := s.evidence("timeline", key, item); evidence != "" || old.MetadataJSON == "" {
			node.MetadataJSON = referenceCandidateMetadata(s.doc.DocumentID, s.chunk, evidence)
		}
		s.nodes[referenceNodeKey(branch, key)] = node
		parents[node.NodeID] = stringFromMap(item, "parent_node_key")
		waiting = append(waiting, node)
	}
	unsaved := map[string]bool{}
	for i, node := range waiting {
		unsaved[node.NodeID] = true
		if parent := s.nodeID(node.BranchKey, parents[node.NodeID]); parent != "" && parent != node.NodeID {
			waiting[i].ParentNodeID = parent
		}
	}
	// The database takes an event only after its parent.
	for len(waiting) > 0 {
		later := []store.ReferenceTimelineNode{}
		for _, node := range waiting {
			if unsaved[node.ParentNodeID] && node.ParentNodeID != node.NodeID {
				later = append(later, node)
				continue
			}
			if err := s.ref.UpsertReferenceTimelineNode(ctx, &node); err != nil {
				return err
			}
			delete(unsaved, node.NodeID)
			s.counts["timeline"]++
		}
		if len(later) == len(waiting) {
			at := referenceNodeInCircle(later)
			s.warn("timeline events are parents of each other", later[at].NodeKey)
			later[at].ParentNodeID = ""
		}
		waiting = later
	}
	return nil
}

// referenceNodeInCircle finds an event of a circle when every event waits for
// its parent: whoever goes up often enough walks in the circle.
func referenceNodeInCircle(nodes []store.ReferenceTimelineNode) int {
	at := 0
	for range nodes {
		at = slices.IndexFunc(nodes, func(node store.ReferenceTimelineNode) bool { return node.NodeID == nodes[at].ParentNodeID })
	}
	return at
}

func (s *referenceExtractionSaver) saveEntities(ctx context.Context, found []any) error {
	for _, raw := range found {
		item := mapFromAny(raw)
		name := strings.TrimSpace(stringFromMap(item, "canonical_name"))
		if name == "" {
			continue
		}
		nameKey := normalizeReferenceText(name)
		old, known := s.entities[nameKey]
		entity := store.ReferenceEntity{
			EntityID: old.EntityID, WorkID: s.doc.WorkID, ContinuityID: s.doc.ContinuityID, EntityType: defaultReferenceString(stringFromMap(item, "entity_type"), "character"),
			CanonicalName: name, DescriptionText: defaultReferenceString(stringFromMap(item, "description"), old.DescriptionText), MetadataJSON: old.MetadataJSON, ReviewStatus: "pending",
		}
		if !known {
			entity.EntityID = referenceStableID("entity", s.doc.WorkID, s.doc.ContinuityID, nameKey)
		} else if normalizeReferenceText(old.CanonicalName) != nameKey {
			entity.CanonicalName = old.CanonicalName // found by an alias
		}
		if evidence := s.evidence("entity", name, item); evidence != "" || old.MetadataJSON == "" {
			entity.MetadataJSON = referenceCandidateMetadata(s.doc.DocumentID, s.chunk, evidence)
		}
		if err := s.ref.UpsertReferenceEntity(ctx, &entity); err != nil {
			return err
		}
		s.entities[nameKey] = entity
		for _, alias := range stringSliceFromAny(item["aliases"]) {
			if err := s.ref.UpsertReferenceEntityAlias(ctx, &store.ReferenceEntityAlias{WorkID: s.doc.WorkID, ContinuityID: s.doc.ContinuityID, EntityID: entity.EntityID, AliasText: alias, NormalizedAlias: strings.ToLower(alias)}); err != nil {
				s.warn("alias not saved ("+err.Error()+")", alias)
				continue
			}
			s.knownAs(alias, entity)
		}
		s.counts["entities"]++
	}
	return nil
}

func (s *referenceExtractionSaver) saveClaims(ctx context.Context, found []any) error {
	for _, raw := range found {
		item := mapFromAny(raw)
		text := strings.TrimSpace(stringFromMap(item, "claim_text"))
		if text == "" {
			continue
		}
		subject := normalizeReferenceText(stringFromMap(item, "subject"))
		claimType := defaultReferenceString(stringFromMap(item, "claim_type"), "event")
		branch := defaultReferenceString(stringFromMap(item, "branch_key"), "main")
		old, known := s.claims[referenceClaimKey(claimType, text)]
		claim := store.ReferenceClaim{
			ClaimID: old.ClaimID, WorkID: s.doc.WorkID, ContinuityID: s.doc.ContinuityID, DocumentID: s.doc.DocumentID, ClaimType: claimType,
			SubjectEntityID: s.entities[subject].EntityID, ClaimText: text, TemporalScope: defaultReferenceString(stringFromMap(item, "temporal_scope"), "bounded"),
			ValidFromNodeID: s.nodeID(branch, stringFromMap(item, "valid_from_node_key")), ValidToNodeID: s.nodeID(branch, stringFromMap(item, "valid_to_node_key")),
			RevealFromNodeID: s.nodeID(branch, stringFromMap(item, "reveal_from_node_key")), BranchKey: branch,
			KnowledgeScope: defaultReferenceString(stringFromMap(item, "knowledge_scope"), "public_world"), Confidence: floatFromAny(item["confidence"]), ReviewStatus: "pending",
		}
		if !known {
			claim.ClaimID = referenceStableID("claim", s.doc.WorkID, s.doc.ContinuityID, claimType, subject, normalizeReferenceText(text))
		}
		claim.EvidenceExcerpt = s.evidence("claim", text, item)
		claim.MetadataJSON = referenceCandidateMetadataWithFactKey(s.doc.DocumentID, s.chunk, stringFromMap(item, "fact_key"), claim.EvidenceExcerpt != "")
		if claim.EvidenceExcerpt == "" && old.EvidenceExcerpt != "" {
			claim.EvidenceExcerpt, claim.MetadataJSON = old.EvidenceExcerpt, old.MetadataJSON
		}
		if claim.TemporalScope != "timeless" && claim.ValidFromNodeID == "" {
			s.warn("claim chronology unresolved", text)
		}
		if err := s.ref.UpsertReferenceClaim(ctx, &claim); err != nil {
			return err
		}
		s.claims[referenceClaimKey(claimType, text)] = claim
		knowers := []string{}
		for _, name := range stringSliceFromAny(item["knowers"]) {
			if id := s.entities[normalizeReferenceText(name)].EntityID; id != "" {
				knowers = append(knowers, id)
			} else if strings.TrimSpace(name) != "" {
				s.warn("claim knower is unknown", name)
			}
		}
		if err := s.ref.ReplaceReferenceClaimKnowers(ctx, claim.ClaimID, knowers); err != nil {
			return err
		}
		s.counts["claims"]++
	}
	return nil
}
