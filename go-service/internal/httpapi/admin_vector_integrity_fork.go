package httpapi

import (
	"context"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// adminReindexIntegrityReport compares the vectors of a session with the rows
// that should have one, and says whether to index or embed again.
func (s *Server) adminReindexIntegrityReport(ctx context.Context, sid string, memories []store.Memory, evidence []store.DirectEvidence, worldRules []store.WorldRule, expectedEmbeddingModel string) map[string]any {
	c := &vectorIntegrityCheck{
		server: s, ctx: ctx, sid: sid, expectedModel: strings.TrimSpace(expectedEmbeddingModel),
		vectorStatus: "not_configured", vectorHealth: map[string]any{"status": "not_configured"},
	}
	c.checkMemories(memories)
	c.countRows(evidence, worldRules)
	c.vectorConfigured = s != nil && s.Vector != nil && strings.TrimSpace(s.Cfg.ChromaEndpoint) != ""
	if c.vectorConfigured {
		c.readHealth()
		c.countVectors()
	}
	c.compare()
	c.judge()
	return c.report()
}

type vectorIntegrityCheck struct {
	server        *Server
	ctx           context.Context
	sid           string
	expectedModel string

	// The rows that should have a vector.
	missingEmbeddingIDs, modelMismatchIDs                []int64
	observedModels                                       map[string]int
	memoryCount, evidenceCount, preciseCount, worldRules int
	candidates                                           int // all of them
	inventoryRead                                        bool
	inventoryError                                       string
	rowIDs                                               map[string]bool
	rowCounts                                            map[string]int

	// The vectors there are. The managed ones are those we make; an orphan is
	// a managed one without its row.
	vectorConfigured bool
	vectorStatus     string
	vectorHealth     map[string]any
	vectorCount      int
	vectorCounted    bool
	vectorCountError string
	managedCount     int
	managedCounted   bool
	managedError     string
	matched, orphans int

	// compared is the number of vectors to hold against the candidates.
	compared       int
	comparable     bool
	missing, extra int

	reasons, reembedReasons []string
}

// checkMemories lists the memories without an embedding and those embedded
// with another model.
func (c *vectorIntegrityCheck) checkMemories(memories []store.Memory) {
	c.missingEmbeddingIDs, c.modelMismatchIDs, c.observedModels = []int64{}, []int64{}, map[string]int{}
	for _, memory := range memories {
		if !memoryHasDocumentText(c.ctx, memory) {
			continue
		}
		c.memoryCount++
		model := strings.TrimSpace(memory.EmbeddingModel)
		if model != "" {
			c.observedModels[model]++
		}
		switch {
		case memory.ID <= 0:
		case !hasEmbeddingValues(memory.Embedding):
			c.missingEmbeddingIDs = append(c.missingEmbeddingIDs, memory.ID)
		case c.expectedModel != "" && !sameEmbeddingModel(model, c.expectedModel):
			c.modelMismatchIDs = append(c.modelMismatchIDs, memory.ID)
		}
	}
}

// countRows counts the rows that should have a vector: from the store, or if
// that fails, from the rows at hand.
func (c *vectorIntegrityCheck) countRows(evidence []store.DirectEvidence, worldRules []store.WorldRule) {
	c.rowIDs, c.rowCounts = map[string]bool{}, map[string]int{}
	if c.server != nil && c.server.Store != nil {
		var err error
		c.rowIDs, c.rowCounts, err = c.server.adminCanonicalVectorReferences(c.ctx, c.sid)
		if err == nil {
			c.inventoryRead = true
			c.memoryCount = c.rowCounts["memories"]
			c.evidenceCount = c.rowCounts["direct_evidence_records"]
			c.preciseCount = c.rowCounts["precise_memory_units"]
			c.worldRules = c.rowCounts["world_rules"]
			for _, count := range c.rowCounts {
				c.candidates += count
			}
			return
		}
		c.inventoryError = err.Error()
	}
	for _, item := range evidence {
		if adminEvidenceVectorEligible(item) {
			c.evidenceCount++
		}
	}
	for _, item := range worldRules {
		if adminWorldRuleVectorEligible(item) {
			c.worldRules++
		}
	}
	c.candidates = c.memoryCount + c.evidenceCount + c.worldRules
}

func (c *vectorIntegrityCheck) readHealth() {
	health, err := c.server.Vector.Health(c.ctx)
	if err != nil {
		c.vectorStatus = "health_error"
		c.vectorHealth = map[string]any{"status": "error", "error": err.Error()}
		return
	}
	c.vectorStatus = "configured"
	if status := strings.TrimSpace(health.Status); status != "" {
		c.vectorStatus = status
	}
	c.vectorHealth = map[string]any{
		"status":           strings.TrimSpace(health.Status),
		"collection":       strings.TrimSpace(health.Collection),
		"persist_dir":      strings.TrimSpace(health.PersistDir),
		"total_count":      health.TotalCount,
		"project_model":    strings.TrimSpace(health.ProjectModel),
		"model_ready":      health.ModelReady,
		"preflight_issues": append([]string(nil), health.PreflightIssues...),
	}
}

// countVectors counts the session's vectors, and if the rows are known, looks
// for the row of every managed one.
func (c *vectorIntegrityCheck) countVectors() {
	count, err := c.server.Vector.Count(c.ctx, c.sid)
	if err != nil {
		c.vectorCountError = err.Error()
	} else {
		c.vectorCount, c.vectorCounted = count, true
	}
	lister, ok := c.server.Vector.(vector.DocumentLister)
	if !ok || !c.inventoryRead {
		return
	}
	docs, err := listSessionVectorOutline(c.ctx, lister, c.sid)
	if err != nil {
		c.managedError = err.Error()
		return
	}
	c.managedCounted = true
	for _, doc := range docs {
		if adminManagedVectorTier(doc) == "" {
			continue
		}
		c.managedCount++
		if c.rowIDs[strings.TrimSpace(doc.ID)] {
			c.matched++
		} else {
			c.orphans++
		}
	}
}

// compare estimates how many vectors are missing and how many are too many.
func (c *vectorIntegrityCheck) compare() {
	c.compared, c.comparable = c.vectorCount, c.vectorCounted
	if c.managedCounted {
		c.compared, c.comparable = c.matched, true
		c.extra = c.orphans
	}
	if c.comparable {
		c.missing = max(c.candidates-c.compared, 0)
		c.extra += max(c.compared-c.candidates, 0)
	}
}

func (c *vectorIntegrityCheck) judge() {
	c.reasons, c.reembedReasons = []string{}, []string{}
	note := func(when bool, reason string) {
		if when {
			c.reasons = append(c.reasons, reason)
		}
	}
	noteReembed := func(when bool, reason string) {
		note(when, reason)
		if when {
			c.reembedReasons = append(c.reembedReasons, reason)
		}
	}
	note(!c.vectorConfigured, "vector_not_configured")
	note(c.vectorCountError != "", "vector_count_error")
	note(c.inventoryError != "", "canonical_vector_inventory_error")
	note(c.managedError != "", "managed_vector_listing_error")
	note(c.managedError == "" && c.vectorConfigured && c.inventoryRead && !c.managedCounted, "managed_vector_listing_unavailable")
	note(c.comparable && c.compared < c.memoryCount, "vector_count_below_canonical_memory_count")
	note(c.comparable && c.compared < c.candidates, "vector_count_below_canonical_vector_candidate_count")
	note(c.orphans > 0, "managed_vector_orphans_present")
	note(c.orphans == 0 && c.comparable && c.compared > c.candidates, "vector_count_above_canonical_vector_candidate_count")
	noteReembed(len(c.missingEmbeddingIDs) > 0, "memory_rows_missing_embedding")
	noteReembed(len(c.modelMismatchIDs) > 0, "embedding_model_mismatch")
	projectModel := strings.TrimSpace(stringFromAny(c.vectorHealth["project_model"]))
	noteReembed(c.expectedModel != "" && projectModel != "" && !sameEmbeddingModel(projectModel, c.expectedModel), "vector_project_model_mismatch")
}

func (c *vectorIntegrityCheck) report() map[string]any {
	status := "usable"
	if !c.vectorConfigured {
		status = "vector_not_configured"
	} else if len(c.reasons) > 0 {
		status = "reindex_recommended"
	}
	current := c.vectorConfigured && c.managedCounted && c.compared == c.candidates && c.extra == 0 && len(c.reasons) == 0
	return map[string]any{
		"policy_version":                        adminReindexIntegrityPolicyVersion,
		"status":                                status,
		"chat_session_id":                       c.sid,
		"canonical_memory_count":                c.memoryCount,
		"canonical_evidence_vector_count":       c.evidenceCount,
		"canonical_precise_memory_vector_count": c.preciseCount,
		"canonical_world_rule_vector_count":     c.worldRules,
		"canonical_vector_candidate_count":      c.candidates,
		"vector_configured":                     c.vectorConfigured,
		"vector_status":                         c.vectorStatus,
		"vector_health":                         c.vectorHealth,
		"vector_count":                          c.vectorCount,
		"vector_count_known":                    c.vectorCounted,
		"vector_count_error":                    nilIfEmpty(c.vectorCountError),
		"canonical_inventory_available":         c.inventoryRead,
		"canonical_inventory_error":             nilIfEmpty(c.inventoryError),
		"canonical_counts":                      c.rowCounts,
		"managed_vector_count":                  c.managedCount,
		"managed_vector_count_known":            c.managedCounted,
		"managed_vector_listing_error":          nilIfEmpty(c.managedError),
		"matched_canonical_vector_count":        c.matched,
		"managed_orphan_count":                  c.orphans,
		"vector_count_matches_canonical":        current,
		"vector_index_current":                  current,
		"missing_vector_count_estimate":         c.missing,
		"extra_vector_count_estimate":           c.extra,
		"missing_embedding_count":               len(c.missingEmbeddingIDs),
		"missing_embedding_ids":                 c.missingEmbeddingIDs,
		"expected_embedding_model":              c.expectedModel,
		"observed_embedding_models":             c.observedModels,
		"embedding_model_mismatch_count":        len(c.modelMismatchIDs),
		"embedding_model_mismatch_ids":          c.modelMismatchIDs,
		"reindex_recommended":                   len(c.reasons) > 0,
		"reindex_reasons":                       c.reasons,
		"reembed_recommended":                   len(c.reembedReasons) > 0,
		"reembed_reasons":                       c.reembedReasons,
		"index_usable_for_vector_first_read":    current && c.candidates > 0,
	}
}
