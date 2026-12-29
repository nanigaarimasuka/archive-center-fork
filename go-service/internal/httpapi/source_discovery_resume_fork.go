package httpapi

// sourceDiscoveryResumeFailure tells that an analysis failed, and keeps how far
// the earlier ones came: the next one goes on there instead of paying for the
// same sections again, and the plugin still offers it.
func sourceDiscoveryResumeFailure(err error, earlier map[string]any, sections []any, offset int) map[string]any {
	failure := sourceCandidateExtractionFailure(err)
	for key, value := range map[string]any{
		"processed_sections": offset, "attempted_sections": offset, "discovered_sections": len(sections),
		"remaining_sections": len(sections) - offset, "processing_incomplete": true, "aggregate": true,
		"llm_call_count":           int64FromMap(earlier, "llm_call_count", 0),
		"processed_document_count": discoverySectionDocumentCount(sections[:offset]),
		"remaining_document_count": discoverySectionDocumentCount(sections[offset:]),
	} {
		failure[key] = value
	}
	for _, key := range []string{"accepted_candidates", "deferred_incomplete_sections", "exhaustively_processed_sections"} {
		if value, ok := earlier[key]; ok && offset > 0 {
			failure[key] = value
		}
	}
	return failure
}
