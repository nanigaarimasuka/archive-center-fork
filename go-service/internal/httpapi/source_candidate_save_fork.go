package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// persistSourceDiscoveryCandidates saves what the sources say about a work:
// its entities with their aliases, its events, and everything else as claims.
// It returns how many of each were saved, also when it stops at an error.
func persistSourceDiscoveryCandidates(ctx context.Context, ref store.ReferenceLibraryStore, jobID, workID, continuityID string, candidates []map[string]any, approve bool, retainedDocumentIDs map[string]string) (map[string]int, error) {
	if err := validateSourceDiscoveryReferenceScope(ctx, ref, workID, continuityID); err != nil {
		return nil, err
	}
	saver := sourceCandidateSaver{
		ref: ref, jobID: jobID, workID: workID, continuityID: continuityID, approve: approve,
		retained: retainedDocumentIDs, documents: map[string]*store.ReferenceDocument{}, entityIDs: map[string]string{},
		counts: map[string]int{"documents": 0, "entities": 0, "aliases": 0, "claims": 0, "timeline": 0},
	}
	for _, candidate := range candidates {
		if !sourceCandidateIsEntityLike(candidate) {
			continue
		}
		if name := normalizeSourceCandidateValue(firstSourceCandidateValue(candidate, "canonical_name", "name")); name != "" {
			saver.entityIDs[name] = saver.id("entity", name)
		}
	}
	for _, candidate := range candidates {
		if err := saver.save(ctx, candidate); err != nil {
			return saver.counts, err
		}
	}
	return saver.counts, nil
}

// sourceCandidateSaver saves the candidates of one job.
type sourceCandidateSaver struct {
	ref                         store.ReferenceLibraryStore
	jobID, workID, continuityID string
	approve                     bool
	retained                    map[string]string                   // saved documents by the hash of their text
	documents                   map[string]*store.ReferenceDocument // the documents looked up so far
	entityIDs                   map[string]string                   // by normalized name
	counts                      map[string]int
}

// id makes the id of something in this work, the same one every time.
func (s *sourceCandidateSaver) id(kind string, parts ...string) string {
	return referenceStableID("source-discovery-"+kind, append([]string{s.workID, s.continuityID}, parts...)...)
}

func (s *sourceCandidateSaver) save(ctx context.Context, candidate map[string]any) error {
	evidenceSet := sliceMapFromAny(candidate["evidence_set"])
	if len(evidenceSet) == 0 {
		return nil
	}
	evidence := evidenceSet[0]
	if stringFromMap(evidence, "document_sha256") == "" || stringFromMap(evidence, "source_url") == "" {
		return nil
	}
	kind := strings.ToLower(stringFromMap(candidate, "kind"))
	documentID, metadata, err := s.saveDocument(ctx, candidate, kind, evidenceSet)
	if err != nil {
		return err
	}
	switch kind {
	case "event":
		return s.saveEvent(ctx, candidate, metadata)
	case "entity", "character", "location", "item", "faction":
		return s.saveEntity(ctx, candidate, kind, metadata)
	default:
		return s.saveClaim(ctx, candidate, kind, documentID, stringFromMap(evidence, "evidence_excerpt"), metadata)
	}
}

// saveDocument saves the document a candidate was first found in, unless it is
// there already, and describes where the candidate comes from.
func (s *sourceCandidateSaver) saveDocument(ctx context.Context, candidate map[string]any, kind string, evidenceSet []map[string]any) (string, map[string]any, error) {
	hash := stringFromMap(evidenceSet[0], "document_sha256")
	sourceURL := stringFromMap(evidenceSet[0], "source_url")
	documentID, rawRetention := strings.TrimSpace(s.retained[hash]), "full"
	if documentID == "" {
		documentID, rawRetention = s.id("document", hash), "none"
	}
	document := s.documents[documentID]
	if document == nil {
		found, err := s.ref.GetReferenceDocument(ctx, documentID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return "", nil, err
		}
		if err == nil {
			document = found
		}
	}
	if document != nil && strings.TrimSpace(document.RawRetention) != "" {
		rawRetention = document.RawRetention
	}
	metadata := map[string]any{"origin_kind": "source_discovery", "job_id": s.jobID, "source_url": sourceURL, "evidence_set": evidenceSet, "raw_retention": rawRetention, "uncertain": int64FromMap(candidate, "independent_source_count", 1) < 2}
	if provenance := firstSourceCandidateValue(candidate, "structural_provenance", "provenance"); strings.HasPrefix(provenance, "deterministic_structural_roster.") {
		metadata["structural_provenance"] = provenance
	}
	if kind == "relation" {
		subject := strings.TrimSpace(stringFromMap(candidate, "subject"))
		target := strings.TrimSpace(firstSourceCandidateValue(candidate, "target", "object"))
		metadata["relation"] = map[string]any{
			"subject": subject, "predicate": firstSourceCandidateValue(candidate, "relation", "predicate"), "target": target,
			"subject_entity_id": s.entityIDs[normalizeSourceCandidateValue(subject)], "target_entity_id": s.entityIDs[normalizeSourceCandidateValue(target)],
		}
	}
	if document == nil {
		importStatus := "pending"
		if s.approve {
			importStatus = "approved"
		}
		document = &store.ReferenceDocument{
			DocumentID: documentID, WorkID: s.workID, ContinuityID: s.continuityID,
			SourceType: defaultReferenceString(stringFromMap(evidenceSet[0], "source_type"), "community_wiki"), SourceURI: sourceURL,
			ContentHash: hash, RawRetention: "none", ImportStatus: importStatus, ProvenanceJSON: sourceMetadataJSON(metadata),
		}
		if err := s.ref.SaveReferenceDocument(ctx, document); err != nil {
			return "", nil, err
		}
		s.counts["documents"]++
	}
	s.documents[documentID] = document
	return documentID, metadata, nil
}

func sourceMetadataJSON(metadata map[string]any) string {
	encoded, _ := json.Marshal(metadata)
	return string(encoded)
}

func (s *sourceCandidateSaver) saveEvent(ctx context.Context, candidate, metadata map[string]any) error {
	label := firstSourceCandidateValue(candidate, "statement", "claim_text", "value", "label", "name")
	if label == "" {
		return nil
	}
	branch := defaultReferenceString(stringFromMap(candidate, "branch"), "main")
	nodeKey := firstSourceCandidateValue(candidate, "timeline_key", "node_key")
	ordinal := int64FromMap(candidate, "timeline_ordinal", int64FromMap(candidate, "ordinal", 0))
	metadata["chronology_status"] = "explicit"
	if nodeKey == "" || ordinal == 0 {
		metadata["chronology_status"] = "unknown"
	}
	if nodeKey == "" {
		nodeKey = s.id("timeline-key", branch, normalizeSourceCandidateValue(label))
	}
	node := &store.ReferenceTimelineNode{
		NodeID: s.id("timeline", branch, normalizeSourceCandidateValue(label)), WorkID: s.workID, ContinuityID: s.continuityID, NodeKey: nodeKey,
		Label: label, Ordinal: ordinal, BranchKey: branch, NodeKind: "event",
		MetadataJSON: sourceMetadataJSON(metadata), ReviewStatus: "pending",
	}
	if err := s.ref.UpsertReferenceTimelineNode(ctx, node); err != nil {
		return err
	}
	return s.saved(ctx, "timeline", "timeline", node.NodeID)
}

func (s *sourceCandidateSaver) saveEntity(ctx context.Context, candidate map[string]any, kind string, metadata map[string]any) error {
	name := firstSourceCandidateValue(candidate, "canonical_name", "name", "label", "subject")
	if name == "" {
		return nil
	}
	if kind == "entity" {
		switch kind = strings.ToLower(firstSourceCandidateValue(candidate, "entity_type", "type")); kind {
		case "character", "location", "item", "faction":
		default:
			kind = "other"
		}
	}
	entity := &store.ReferenceEntity{
		EntityID: s.id("entity", normalizeSourceCandidateValue(name)), WorkID: s.workID, ContinuityID: s.continuityID,
		EntityType: kind, CanonicalName: name, DescriptionText: firstSourceCandidateValue(candidate, "description", "statement"),
		MetadataJSON: sourceMetadataJSON(metadata), ReviewStatus: "pending",
	}
	if err := s.ref.UpsertReferenceEntity(ctx, entity); err != nil {
		return err
	}
	for _, alias := range stringsFromAny(candidate["aliases"]) {
		alias = strings.TrimSpace(alias)
		if alias == "" || normalizeSourceCandidateValue(alias) == normalizeSourceCandidateValue(name) {
			continue
		}
		if err := s.ref.UpsertReferenceEntityAlias(ctx, &store.ReferenceEntityAlias{
			WorkID: s.workID, ContinuityID: s.continuityID, EntityID: entity.EntityID,
			AliasText: alias, NormalizedAlias: normalizeSourceCandidateValue(alias), LanguageCode: stringFromMap(candidate, "language"),
		}); err != nil {
			return err
		}
		s.counts["aliases"]++
	}
	return s.saved(ctx, "entities", "entity", entity.EntityID)
}

func (s *sourceCandidateSaver) saveClaim(ctx context.Context, candidate map[string]any, kind, documentID, excerpt string, metadata map[string]any) error {
	text := firstSourceCandidateValue(candidate, "statement", "claim_text", "value")
	if text == "" {
		return nil
	}
	claimType := defaultReferenceString(kind, "claim")
	if kind == "setting" {
		claimType = "world_rule"
	}
	claim := &store.ReferenceClaim{
		ClaimID: s.id("claim", kind, normalizeSourceCandidateValue(text)), WorkID: s.workID, ContinuityID: s.continuityID, DocumentID: documentID,
		ClaimType: claimType, ClaimText: text, EvidenceExcerpt: excerpt,
		TemporalScope: defaultReferenceString(stringFromMap(candidate, "time_scope"), "bounded"),
		BranchKey:     defaultReferenceString(stringFromMap(candidate, "branch"), "main"), KnowledgeScope: "public_world",
		ReviewStatus: "pending", MetadataJSON: sourceMetadataJSON(metadata),
	}
	if err := s.ref.UpsertReferenceClaim(ctx, claim); err != nil {
		return err
	}
	return s.saved(ctx, "claims", "claim", claim.ClaimID)
}

// saved counts a saved candidate, and approves it if the job says so.
func (s *sourceCandidateSaver) saved(ctx context.Context, counter, kind, id string) error {
	if s.approve {
		if err := s.ref.UpdateReferenceCandidateReview(ctx, s.workID, kind, id, "approved", "evidence_validated_batch", "independent evidence passed Source Discovery reconciliation"); err != nil {
			return err
		}
	}
	s.counts[counter]++
	return nil
}
