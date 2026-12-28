package httpapi

import (
	"net/http"
)

// registerMemoryRoutes mounts search, retrieval, explorer, and chroma-shadow.
func (s *Server) registerMemoryRoutes(mux *http.ServeMux) {
	// R1 read-only
	mux.HandleFunc("POST /search", s.handleSearch)

	// Chroma shadow: probes

	// Chroma shadow: R1 read/audit

	// Chroma shadow: R2 write

	// EM-1d: session-level reembed schedule (shadow/dry-run contract)

	// R2 write

	// Explorer: R1 read
	mux.HandleFunc("GET /explorer/chat_logs", s.handleExplorerChatLogs)
	mux.HandleFunc("GET /explorer/memories", s.handleExplorerMemories)
	mux.HandleFunc("GET /explorer/direct-evidence", s.handleExplorerDirectEvidence)
	mux.HandleFunc("GET /explorer/kg_triples", s.handleExplorerKGTriples)
	mux.HandleFunc("GET /explorer/chapter_summaries", s.handleExplorerChapterSummaries)
	mux.HandleFunc("GET /explorer/arc_summaries", s.handleExplorerArcSummaries)
	mux.HandleFunc("GET /explorer/saga_digests", s.handleExplorerSagaDigests)

	// Explorer: fake-id 404 parity
	mux.HandleFunc("GET /explorer/{sid}", s.handleExplorerGet404)

	// Explorer: R2 write
	mux.HandleFunc("PATCH /explorer/memories/{memory_id}", s.handlePatchMemory)
	mux.HandleFunc("PATCH /explorer/kg_triples/{triple_id}", s.handlePatchKGTriple)
	mux.HandleFunc("PATCH /explorer/direct-evidence/{record_id}", s.handlePatchEvidenceEdit)
	mux.HandleFunc("PATCH /explorer/direct-evidence/{record_id}/review", s.handlePatchEvidenceReview)
	mux.HandleFunc("PATCH /explorer/direct-evidence/{record_id}/revalidate", s.handlePatchEvidenceRevalidate)
	mux.HandleFunc("PATCH /explorer/direct-evidence/{record_id}/tombstone", s.handlePatchEvidenceTombstone)
	mux.HandleFunc("PATCH /explorer/direct-evidence/{record_id}/supersede", s.handlePatchEvidenceSupersede)
	mux.HandleFunc("POST /explorer/memories/regenerate", s.handleRegenerateMemory)
	mux.HandleFunc("DELETE /explorer/memories/{memory_id}", s.handleDeleteMemory)
	mux.HandleFunc("POST /explorer/memories/{memory_id}/delete", s.handleDeleteMemoryPost)
	mux.HandleFunc("DELETE /explorer/direct-evidence/{record_id}", s.handleDeleteDirectEvidence)
	mux.HandleFunc("POST /explorer/direct-evidence/{record_id}/delete", s.handleDeleteDirectEvidencePost)
	mux.HandleFunc("DELETE /explorer/kg_triples/{triple_id}", s.handleDeleteKGTriple)
	mux.HandleFunc("POST /explorer/kg_triples/{triple_id}/delete", s.handleDeleteKGTriplePost)
}

// R1 read-only: Store/Vector-backed
