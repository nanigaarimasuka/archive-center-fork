package httpapi

import (
	"fmt"
	"strings"
)

const referenceCoverageApplicationContractVersion = "coverage_apply.v3"

type referenceInjectionItem struct {
	BindingID        string   `json:"binding_id"`
	WorkID           string   `json:"work_id"`
	WorkTitle        string   `json:"work_title"`
	ContinuityID     string   `json:"continuity_id"`
	ReferenceKind    string   `json:"reference_kind"`
	SourceID         string   `json:"source_id"`
	ReferenceMode    string   `json:"reference_mode"`
	Text             string   `json:"text"`
	SourceExcerpt    string   `json:"source_excerpt,omitempty"`
	SourceDocumentID string   `json:"source_document_id,omitempty"`
	SourceChunkIndex *int     `json:"source_chunk_index,omitempty"`
	SourceVerified   bool     `json:"source_verified"`
	ContentMode      string   `json:"content_mode"`
	KnowledgeScope   string   `json:"knowledge_scope,omitempty"`
	CoverageStatus   string   `json:"coverage_status"`
	MissingFields    []string `json:"missing_fields"`
	NeededBy         []string `json:"needed_by"`
	SelectionSource  string   `json:"selection_source"`
	ChromaRank       *int     `json:"chroma_rank,omitempty"`
	Distance         *float64 `json:"distance,omitempty"`
	CosineSimilarity *float64 `json:"cosine_similarity,omitempty"`
}

type referenceCoverageApplicationSummary struct {
	ContractVersion      string         `json:"contract_version"`
	Mode                 string         `json:"mode"`
	RawCandidateCount    int            `json:"raw_candidate_count"`
	NeededSourceCount    int            `json:"needed_source_count"`
	AppliedCount         int            `json:"applied_count"`
	ChromaAppliedCount   int            `json:"chroma_applied_count"`
	RelationAppliedCount int            `json:"relation_applied_count"`
	FieldIndexApplied    int            `json:"field_index_applied_count"`
	SkippedStatusCounts  map[string]int `json:"skipped_status_counts"`
	SkippedNoSceneNeed   int            `json:"skipped_no_scene_need_count"`
	SkippedUnknownMode   int            `json:"skipped_unknown_mode_count"`
	SkippedEmptyContent  int            `json:"skipped_empty_content_count"`
	ModeCounts           map[string]int `json:"mode_counts"`
	TruncatedByItemLimit int            `json:"truncated_by_item_limit_count"`
}

func newReferenceCoverageApplicationSummary() referenceCoverageApplicationSummary {
	return referenceCoverageApplicationSummary{
		ContractVersion:     referenceCoverageApplicationContractVersion,
		Mode:                "applied",
		SkippedStatusCounts: map[string]int{},
		ModeCounts:          map[string]int{},
	}
}

func referenceCoverageStatusInjectable(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "partial", "missing":
		return true
	default:
		return false
	}
}

func referenceCoverageSourceKey(bindingID, kind, sourceID string) string {
	return strings.TrimSpace(bindingID) + "|" + strings.ToLower(strings.TrimSpace(kind)) + "|" + strings.TrimSpace(sourceID)
}

func referenceCoverageRemainingInjectableCount(items []referenceCoverageNeededSource, applied map[string]bool) int {
	count := 0
	for _, item := range items {
		key := referenceCoverageSourceKey(item.BindingID, item.ReferenceKind, item.SourceID)
		if !applied[key] && item.Eligible && referenceCoverageStatusInjectable(item.CoverageStatus) {
			count++
		}
	}
	return count
}

func referenceCoverageMissingFieldText(scope referenceRecallScope, needed referenceCoverageNeededSource) string {
	switch strings.ToLower(strings.TrimSpace(needed.ReferenceKind)) {
	case "entity":
		entity, ok := scope.entities[needed.SourceID]
		if !ok {
			return ""
		}
		name := strings.TrimSpace(entity.CanonicalName)
		description := strings.TrimSpace(entity.DescriptionText)
		missingIdentity := referenceCoverageStringSliceContains(needed.MissingFields, "identity_name")
		missingDescription := referenceCoverageStringSliceContains(needed.MissingFields, "description_text")
		switch {
		case missingIdentity && missingDescription && description != "":
			return strings.TrimSpace(name + ": " + description)
		case missingDescription && description != "":
			return fmt.Sprintf("%s: missing profile detail: %s", name, description)
		case missingIdentity:
			return "Canonical identity: " + name
		default:
			return ""
		}
	case "claim":
		claim, ok := scope.claims[needed.SourceID]
		if !ok || !referenceCoverageStringSliceContains(needed.MissingFields, "claim_text") {
			return ""
		}
		return strings.TrimSpace(claim.ClaimText)
	case "timeline":
		node, ok := scope.nodes[needed.SourceID]
		if !ok {
			return ""
		}
		if !referenceCoverageStringSliceContains(needed.MissingFields, "label") && !referenceCoverageStringSliceContains(needed.MissingFields, "node_key") {
			return ""
		}
		return strings.TrimSpace(node.Label)
	default:
		return ""
	}
}

func referenceCoverageAttachSourceExcerpt(item referenceInjectionItem, scope referenceRecallScope, needed referenceCoverageNeededSource) referenceInjectionItem {
	excerpt, documentID, chunkIndex := referenceCoverageGroundedSource(scope, needed.ReferenceKind, needed.SourceID)
	item.SourceExcerpt = excerpt
	item.SourceDocumentID = documentID
	item.SourceChunkIndex = chunkIndex
	item.SourceVerified = excerpt != ""
	item.ContentMode = "structured_only"
	if excerpt != "" {
		item.ContentMode = "structured_plus_source"
		if referenceCoverageNormalize(excerpt) == referenceCoverageNormalize(item.Text) {
			item.ContentMode = "structured_matches_source"
		}
	}
	return item
}

func referenceCoverageStringSliceContains(values []string, target string) bool {
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), target) {
			return true
		}
	}
	return false
}
