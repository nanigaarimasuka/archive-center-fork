package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

const memoryAdmissionIndexVersion = store.MemoryPublicProjectionIndex

type committedMemoryAdmissionResultContextKey struct{}

// resolveCommittedMemoryAdmissionExtraction makes crash recovery deterministic.
// Once the common writer has admitted one extraction for this source/version,
// every later foreground or worker pass must finish secondary projections from
// that exact extraction instead of a newly sampled critic response.
func (s *Server) resolveCommittedMemoryAdmissionExtraction(
	ctx context.Context,
	sid string,
	extraction map[string]any,
	result *artifactSaveResult,
) (map[string]any, string, bool) {
	if s == nil || s.Store == nil || result == nil {
		return extraction, "", true
	}
	lifecycle, lifecycleOK := s.Store.(store.MemoryDerivationLifecycleAvailability)
	if !lifecycleOK || !lifecycle.MemoryDerivationLifecycleEnabled() {
		return extraction, "", true
	}
	sourceContext, accepted := ctx.Value(entityIdentitySourceContextKey{}).(entityIdentitySourceContext)
	if !accepted ||
		sourceContext.ContractVersion != completeTurnSourceAcceptanceContract ||
		strings.TrimSpace(sourceContext.Revision) == "" {
		return extraction, "", true
	}
	sourceStore, ok := s.Store.(store.SourceRevisionStore)
	if !ok {
		result.Errors++
		result.ErrorDetails = append(result.ErrorDetails, "ResolveMemoryAdmission: source revision store is unavailable")
		return extraction, "", false
	}
	source, err := sourceStore.GetSourceRevision(ctx, sid, sourceContext.Revision)
	if err == store.ErrNotFound {
		return extraction, "", true
	}
	if err != nil {
		result.Errors++
		result.ErrorDetails = append(result.ErrorDetails, "ResolveMemoryAdmission: "+err.Error())
		return extraction, "", false
	}
	if source == nil ||
		source.DerivedAdmissionState != "committed" ||
		source.DerivedAdmissionVersion != store.MemoryAdmissionContract ||
		source.DerivedExtractorVersion != completeTurnCriticPipelineVersion ||
		source.DerivedIndexVersion != memoryAdmissionIndexVersion {
		return extraction, "", true
	}
	storedJSON := strings.TrimSpace(source.DerivedResultJSON)
	if storedJSON == "" {
		result.Errors++
		result.ErrorDetails = append(result.ErrorDetails, "ResolveMemoryAdmission: committed result JSON is missing")
		return extraction, "", false
	}
	var committed map[string]any
	if err := json.Unmarshal([]byte(storedJSON), &committed); err != nil || committed == nil {
		result.Errors++
		if err == nil {
			err = fmt.Errorf("committed result is not an object")
		}
		result.ErrorDetails = append(result.ErrorDetails, "ResolveMemoryAdmission: "+err.Error())
		return extraction, "", false
	}
	if memoryAdmissionCanonicalResultJSON(extraction) != storedJSON {
		result.Warnings = append(result.Warnings, "memory_admission_committed_result_reused")
	}
	return committed, storedJSON, true
}

// commitAcceptedMemoryAdmission cuts an accepted source revision over to the
// common MariaDB writer. The boolean result distinguishes a handled admission
// from legacy stores that do not advertise the derivation lifecycle.
func (s *Server) commitAcceptedMemoryAdmission(
	ctx context.Context,
	sid string,
	turnIndex int,
	extraction map[string]any,
	content string,
	summary string,
	embCfg completeTurnEmbeddingConfig,
	embedding string,
	embeddingModel string,
	embeddingVector []float32,
	languageContext map[string]any,
	existingEvidence []store.DirectEvidence,
	identityProjection *entityIdentityProjection,
	now time.Time,
	result *artifactSaveResult,
) (bool, []store.DirectEvidence, []*store.PreciseMemoryUnit) {
	if s == nil || s.Store == nil || result == nil {
		return false, existingEvidence, nil
	}
	// Negative turns are reserved for external auxiliary imports such as
	// HypaMemory. They are not observed RisuAI turn pairs and therefore cannot
	// honestly acquire an accepted source revision. Keep them on the existing
	// external-import writer while positive dialogue turns remain source-fenced.
	if turnIndex < 0 {
		return false, existingEvidence, nil
	}
	lifecycle, lifecycleOK := s.Store.(store.MemoryDerivationLifecycleAvailability)
	if !lifecycleOK || !lifecycle.MemoryDerivationLifecycleEnabled() {
		return false, existingEvidence, nil
	}
	source, accepted := ctx.Value(entityIdentitySourceContextKey{}).(entityIdentitySourceContext)
	if !accepted ||
		source.ContractVersion != completeTurnSourceAcceptanceContract ||
		strings.TrimSpace(source.Revision) == "" {
		result.Errors++
		result.ErrorDetails = append(result.ErrorDetails, "CommitMemoryAdmission: accepted current source is required")
		return true, existingEvidence, nil
	}
	writer, writerOK := s.Store.(store.MemoryAdmissionWriter)
	if !writerOK {
		result.Errors++
		result.ErrorDetails = append(result.ErrorDetails, "CommitMemoryAdmission: common writer is unavailable")
		return true, existingEvidence, nil
	}
	if availability, ok := s.Store.(store.MemoryAdmissionWriteAvailability); ok &&
		!availability.MemoryAdmissionWritesEnabled() {
		result.Errors++
		result.ErrorDetails = append(result.ErrorDetails, "CommitMemoryAdmission: common writer is disabled")
		return true, existingEvidence, nil
	}

	projection := buildPublicMemoryProjection(extraction, "", content)
	if !projection.Eligible {
		embedding, embeddingModel, embeddingVector = "[]", "", nil
		result.EmbeddingStatus = "skipped_no_public_projection"
		result.addSkipReason("memory_vector", "no_public_general_projection", map[string]any{
			"turn_index": turnIndex,
		})
	}
	a := &acceptedMemoryAdmission{
		s: s, ctx: ctx, sid: sid, turnIndex: turnIndex, extraction: extraction, content: content,
		source: source, projection: projection, embCfg: embCfg, now: now, result: result,
	}
	if summary != "" {
		a.memory = turnMemoryRow(sid, turnIndex, extraction, content, embedding, embeddingModel, now)
	}
	a.evidence = buildMemoryAdmissionEvidence(
		ctx, sid, turnIndex, extraction, content, languageContext, existingEvidence, now, result,
	)
	a.buildPreciseUnits(existingEvidence, identityProjection)
	a.buildVectors(embeddingVector)
	if usesVoyageContextualizedEmbedding(embCfg) {
		a.collectContextChunks()
		a.attachContextChunks()
		if embCfg.hasConfig() && len(a.chunks) > 0 {
			a.embedContextChunks()
		}
	}

	admission := a.admission()
	result.Attempted++
	commitStartedAt := time.Now()
	committed, err := writer.CommitMemoryAdmission(ctx, admission)
	result.addTiming("memory_admission_commit", commitStartedAt)
	if err != nil {
		result.Errors++
		result.ErrorDetails = append(result.ErrorDetails, "CommitMemoryAdmission: "+err.Error())
		return true, existingEvidence, nil
	}
	if committed.Idempotent {
		return true, a.replayedEvidence(committed, admission.ResultHash, existingEvidence), a.preciseUnits
	}
	if committed.MemoryInserted || committed.MemoryUpdated {
		result.Memories++
	}
	result.Evidence += committed.EvidenceInserted + committed.EvidenceReactivated
	result.PreciseMemoryUnits += committed.PreciseInserted + committed.PreciseReactivated
	if committed.VectorOperations > 0 {
		result.VectorStatus = "queued"
		s.wakeMemoryWorkers()
	}
	if len(a.preciseUnits) > 0 {
		result.Attempted += len(a.preciseUnits)
	}
	// SQL assigned global evidence IDs through the evidence pointers. The
	// pre-commit snapshot above is only for constructing admission candidates.
	return true, replaceCurrentCriticEvidence(existingEvidence, sid, turnIndex, a.evidence), a.preciseUnits
}

// acceptedMemoryAdmission is one accepted turn on its way into the common writer.
type acceptedMemoryAdmission struct {
	s          *Server
	ctx        context.Context
	sid        string
	turnIndex  int
	extraction map[string]any
	content    string
	source     entityIdentitySourceContext
	projection publicMemoryProjection
	embCfg     completeTurnEmbeddingConfig
	now        time.Time
	result     *artifactSaveResult

	memory       *store.Memory
	evidence     []*store.DirectEvidence
	preciseUnits []*store.PreciseMemoryUnit
	vectors      []store.MemoryAdmissionVector

	// The texts of the turn that are embedded together, and where in them each
	// row stands (-1: not among them).
	chunks           []string
	vectorPositions  []int
	precisePositions []int
	memoryPosition   int
}

// turnMemoryRow is the memory of a turn.
func turnMemoryRow(sid string, turnIndex int, extraction map[string]any, content, embedding, embeddingModel string, now time.Time) *store.Memory {
	archiveHint := mapFromAny(extraction["archive_hint"])
	emotionalIntensity := clampFloat(extractionFloatFromAny(extraction["emotional_intensity"], 0), 0, 1)
	narrativeSignificance := clampFloat(extractionFloatFromAny(extraction["narrative_significance"], 0), 0, 1)
	baseImportance := clampFloat(extractionFloatFromAny(extraction["importance_score"], 3), 1, 10)
	emotionalBoost := emotionalImportanceBoost(emotionalIntensity)
	finalImportance := clampFloat(baseImportance+emotionalBoost, 1, 10)
	return &store.Memory{
		ChatSessionID:         sid,
		TurnIndex:             turnIndex,
		SummaryJSON:           mustCompactJSON(extraction),
		Embedding:             embedding,
		EmbeddingModel:        embeddingModel,
		Importance:            finalImportance / 10.0,
		EmotionalBoost:        emotionalBoost,
		Evidence:              memoryAdmissionEvidenceJSON(extraction, content),
		EmotionalIntensity:    emotionalIntensity,
		NarrativeSignificance: narrativeSignificance,
		PlaceWing:             stringFromMap(archiveHint, "wing"),
		PlaceRoom:             stringFromMap(archiveHint, "room"),
		CreatedAt:             now,
	}
}

// buildPreciseUnits reads the precise facts of the turn.
func (a *acceptedMemoryAdmission) buildPreciseUnits(existingEvidence []store.DirectEvidence, identityProjection *entityIdentityProjection) {
	evidenceSnapshot := replaceCurrentCriticEvidence(existingEvidence, a.sid, a.turnIndex, a.evidence)
	a.preciseUnits = a.s.buildPreciseMemoryUnitsFromExtraction(
		a.ctx, a.sid, a.turnIndex, a.extraction, a.content, evidenceSnapshot,
		identityProjection, a.now, a.result,
	)
	for _, unit := range a.preciseUnits {
		if unit == nil {
			continue
		}
		unit.DerivationVersion = store.MemoryAdmissionContract
		unit.ExtractorVersion = completeTurnCriticPipelineVersion
		unit.IndexVersion = memoryAdmissionIndexVersion
	}
}

// buildVectors lists the rows of the turn that can be searched by meaning.
func (a *acceptedMemoryAdmission) buildVectors(embeddingVector []float32) {
	a.vectors = []store.MemoryAdmissionVector{}
	if strings.TrimSpace(a.s.Cfg.ChromaEndpoint) == "" {
		return
	}
	searchText := strings.TrimSpace(a.projection.SearchText.Text)
	if a.projection.Eligible && a.memory != nil && searchText != "" {
		languageMeta := memoryVectorLanguageMetadata(*a.memory)
		a.vectors = append(a.vectors, store.MemoryAdmissionVector{
			ArtifactType:          "memory",
			Embedding:             embeddingVector,
			Tier:                  "memory",
			SourceTable:           "memories",
			SchemaVersion:         "memory.v2",
			DocumentText:          searchText,
			SearchTextPolicy:      extractionFirstNonEmpty(languageMeta["search_text_policy"], languageMemorySearchPolicy),
			RawLanguage:           languageMeta["raw_language"],
			SummaryLanguage:       languageMeta["summary_language"],
			SessionOutputLanguage: languageMeta["session_output_language"],
			AliasCount:            a.projection.SearchText.AliasCount,
		})
	}
	for _, evidence := range a.evidence {
		if evidence == nil {
			continue
		}
		if evidence.EvidenceKind == "perspective_scoped_turn_excerpt" {
			a.result.addSkipReason("evidence_vector", "perspective_scoped_content_requires_typed_delivery", map[string]any{
				"turn_index": a.turnIndex,
			})
			continue
		}
		a.vectors = append(a.vectors, store.MemoryAdmissionVector{
			ArtifactType:     "evidence",
			EvidenceText:     evidence.EvidenceText,
			Tier:             "evidence",
			SourceTable:      "direct_evidence_records",
			SchemaVersion:    "direct_evidence.v1",
			DocumentText:     directEvidenceVectorDocumentText(*evidence),
			SearchTextPolicy: "derived_artifact_search_text.v1",
		})
	}
}

// collectContextChunks lists the texts that are embedded together.
func (a *acceptedMemoryAdmission) collectContextChunks() {
	a.chunks = make([]string, 0, len(a.vectors)+len(a.preciseUnits)+1)
	a.vectorPositions = make([]int, len(a.vectors))
	for i := range a.vectorPositions {
		a.vectorPositions[i] = -1
	}
	a.precisePositions = make([]int, len(a.preciseUnits))
	for i := range a.precisePositions {
		a.precisePositions[i] = -1
	}
	a.memoryPosition = -1
	for i := range a.vectors {
		text := strings.TrimSpace(a.vectors[i].DocumentText)
		if text == "" {
			continue
		}
		a.vectorPositions[i] = len(a.chunks)
		if a.vectors[i].ArtifactType == "memory" {
			a.memoryPosition = len(a.chunks)
		}
		a.chunks = append(a.chunks, text)
	}
	if a.memoryPosition < 0 && a.projection.Eligible && a.memory != nil {
		if text := strings.TrimSpace(a.projection.SearchText.Text); text != "" {
			a.memoryPosition = len(a.chunks)
			a.chunks = append(a.chunks, text)
		}
	}
	if len(a.vectors) == 0 {
		for _, evidence := range a.evidence {
			if evidence == nil || evidence.EvidenceKind == "perspective_scoped_turn_excerpt" {
				continue
			}
			if text := strings.TrimSpace(directEvidenceVectorDocumentText(*evidence)); text != "" {
				a.chunks = append(a.chunks, text)
			}
		}
	}
	for i, unit := range a.preciseUnits {
		if !store.PreciseMemoryGeneralVectorEligible(unit) {
			continue
		}
		text := store.PreciseMemorySemanticText(unit)
		if text == "" {
			continue
		}
		a.precisePositions[i] = len(a.chunks)
		a.chunks = append(a.chunks, text)
	}
}

// attachContextChunks leaves the texts with each row, so that a worker can
// embed them if the call below does not succeed.
func (a *acceptedMemoryAdmission) attachContextChunks() {
	for vectorIndex, position := range a.vectorPositions {
		if position < 0 {
			continue
		}
		a.vectors[vectorIndex].ContextChunks = append([]string(nil), a.chunks...)
		a.vectors[vectorIndex].ContextChunkIndex = position
		a.vectors[vectorIndex].EmbeddingModel = a.embCfg.Model
	}
	for preciseIndex, position := range a.precisePositions {
		if position < 0 {
			continue
		}
		a.preciseUnits[preciseIndex].VectorContextChunks = append([]string(nil), a.chunks...)
		a.preciseUnits[preciseIndex].VectorContextChunkIndex = position
		a.preciseUnits[preciseIndex].VectorEmbeddingModel = a.embCfg.Model
	}
}

// embedContextChunks embeds the texts and hands each row its vector.
func (a *acceptedMemoryAdmission) embedContextChunks() {
	embeddingStartedAt := time.Now()
	grouped, model, err := callDocumentEmbeddings(a.ctx, a.embCfg, a.chunks)
	a.result.addTiming("embedding", embeddingStartedAt)
	if err != nil {
		a.result.EmbeddingStatus = "error: " + err.Error()
		a.result.Warnings = append(a.result.Warnings, "contextualized_embedding_call_failed")
		return
	}
	for vectorIndex, position := range a.vectorPositions {
		if position < 0 {
			continue
		}
		vector := parseFloat32JSONList(grouped[position])
		a.vectors[vectorIndex].Embedding = vector
		a.vectors[vectorIndex].EmbeddingModel = model
		if len(vector) > 0 {
			a.vectors[vectorIndex].ContextChunks = nil
			a.vectors[vectorIndex].ContextChunkIndex = 0
		}
	}
	for preciseIndex, position := range a.precisePositions {
		if position < 0 {
			continue
		}
		vector := parseFloat32JSONList(grouped[position])
		a.preciseUnits[preciseIndex].VectorEmbedding = vector
		a.preciseUnits[preciseIndex].VectorEmbeddingModel = model
		if len(vector) > 0 {
			a.preciseUnits[preciseIndex].VectorContextChunks = nil
			a.preciseUnits[preciseIndex].VectorContextChunkIndex = 0
		}
	}
	if a.memory != nil && a.memoryPosition >= 0 {
		a.memory.Embedding = grouped[a.memoryPosition]
		a.memory.EmbeddingModel = model
	}
	a.result.EmbeddingStatus = "ok"
}

// admission is what the common writer stores.
func (a *acceptedMemoryAdmission) admission() *store.MemoryAdmission {
	resultJSON, _ := a.ctx.Value(committedMemoryAdmissionResultContextKey{}).(string)
	// Resolution already supplied the first committed canonical result.
	// Decoded arrays and current predecessor projections must not reauthor it.
	if resultJSON == "" {
		if store.MemoryAdmissionVectorReplayRequested(a.ctx) {
			// This is an already canonical, validated stored extraction. Decoding
			// changes []string into []any; normalizing again would sort arrays that
			// the original write preserved and conflict with its committed hash.
			resultJSON = mustCompactJSON(a.extraction)
		} else {
			resultJSON = memoryAdmissionCanonicalResultJSON(a.extraction)
		}
	}
	resultHash := memoryAdmissionResultHashFromCanonicalJSON(
		a.source.Revision, resultJSON, store.MemoryAdmissionContract,
		completeTurnCriticPipelineVersion, memoryAdmissionIndexVersion,
	)
	return &store.MemoryAdmission{
		ContractVersion:                store.MemoryAdmissionContract,
		ChatSessionID:                  a.sid,
		SourceRevision:                 a.source.Revision,
		TurnIndex:                      a.turnIndex,
		DerivationVersion:              store.MemoryAdmissionContract,
		ExtractorVersion:               completeTurnCriticPipelineVersion,
		IndexVersion:                   memoryAdmissionIndexVersion,
		ResultHash:                     resultHash,
		ResultJSON:                     resultJSON,
		Memory:                         a.memory,
		MemoryPublicProjectionExcluded: !a.projection.Eligible,
		Evidence:                       a.evidence,
		PreciseUnits:                   a.preciseUnits,
		Vectors:                        a.vectors,
		CreatedAt:                      a.now,
	}
}

// replayedEvidence answers a turn that was stored before: the evidence kept
// then, with the precise facts pointing to it.
func (a *acceptedMemoryAdmission) replayedEvidence(committed store.MemoryAdmissionResult, resultHash string, existingEvidence []store.DirectEvidence) []store.DirectEvidence {
	if committed.ExistingResultHash != "" && committed.ExistingResultHash != resultHash {
		a.result.Warnings = append(a.result.Warnings, "memory_admission_first_result_preserved")
	} else {
		a.result.addSkipReason("memory_admission", "idempotent_replay", map[string]any{
			"source_revision": a.source.Revision,
			"result_hash":     committed.CommittedResultHash,
		})
	}
	// An idempotent SQL commit does not rewrite provisional builder IDs.
	// Reuse the persisted evidence for this already accepted a.source instead.
	persisted, readErr := a.s.evidenceForTurnSave(a.ctx, a.sid, a.turnIndex)
	if readErr != nil {
		a.result.Warnings = append(a.result.Warnings, "memory_admission_evidence_reload_failed")
		persisted = existingEvidence
	}
	for _, unit := range a.preciseUnits {
		if unit == nil {
			continue
		}
		ids := storyClockMatchingEvidenceIDs(persisted, a.sid, a.turnIndex, unit.EvidenceExcerpt)
		unit.RootEvidenceID = 0
		if len(ids) > 0 {
			unit.RootEvidenceID = ids[0]
		}
		unit.DirectEvidenceIDsJSON = mustCompactJSON(ids)
	}
	return persisted
}

type memoryPerspectiveEvidenceScope struct {
	protected map[string]bool
	// Only source-occurrence decisions that differ from quote containment are
	// retained. Memory.Evidence carries them across a later source-free read.
	sourceQuotes map[string]bool
}

func memoryAdmissionPerspectiveEvidenceScope(extraction map[string]any, content ...string) (memoryPerspectiveEvidenceScope, bool) {
	protected := map[string]bool{}
	for _, key := range []string{
		"belief_updates",
		"protected_secrets",
		"character_identity_accuracy",
		"subjective_entity_memories",
		"user_interaction_profile",
		"body_events",
	} {
		for _, raw := range sliceFromAny(extraction[key]) {
			item := mapFromAny(raw)
			if key == "protected_secrets" && !protectedSecretRequiresGuard(item, "disclosure_policy") {
				continue
			}
			if key == "character_identity_accuracy" && !protectedSecretRequiresGuard(item, "reveal_policy") {
				continue
			}
			memoryAdmissionAddPerspectiveEvidenceScope(protected, item)
		}
	}
	for _, key := range []string{
		"interaction_events",
		"relationship_observations",
		"interaction_boundaries",
		"habit_observations",
		"character_profile_observations",
		"voice_observations",
		"rp_character_profile",
		"character_deltas",
		"pending_threads",
		"world_rules",
		"reversible_states",
		"physical_conditions",
		"entity_conditions",
		"narrative_events",
		"state_claims",
	} {
		for _, raw := range sliceFromAny(extraction[key]) {
			item := mapFromAny(raw)
			if !publicMemoryProjectionHasScopedMaterial(item) {
				continue
			}
			memoryAdmissionAddPerspectiveEvidenceScope(protected, item)
		}
	}
	scope := memoryPerspectiveEvidenceScope{protected: protected, sourceQuotes: map[string]bool{}}
	if len(content) == 0 || len(protected) == 0 {
		return scope, false
	}
	source := normalizeArtifactDedupeText(content[0])
	privateSpans := [][2]int{}
	unlocated := memoryPerspectiveEvidenceScope{protected: map[string]bool{}}
	for quote := range protected {
		spans := memoryEvidenceQuoteSpans(source, quote)
		if len(spans) == 0 {
			unlocated.protected[quote] = true
		}
		privateSpans = append(privateSpans, spans...)
	}
	// Both sets of offsets refer to the same normalized source. A quotation
	// crossing even one protected boundary remains scoped; an independently
	// public occurrence of the whole quotation remains available as public.
	var visit func(any)
	visit = func(value any) {
		switch item := value.(type) {
		case map[string]any:
			for _, nested := range item {
				visit(nested)
			}
		case []any:
			for _, nested := range item {
				visit(nested)
			}
		case []map[string]any:
			for _, nested := range item {
				visit(nested)
			}
		case []string:
			for _, nested := range item {
				visit(nested)
			}
		case string:
			key := normalizeArtifactDedupeText(item)
			spans := memoryEvidenceQuoteSpans(source, key)
			if len(spans) == 0 {
				return
			}
			private := true
			for _, span := range spans {
				overlaps := false
				for _, protected := range privateSpans {
					if span[0] < protected[1] && protected[0] < span[1] {
						overlaps = true
						break
					}
				}
				if !overlaps {
					private = false
					break
				}
			}
			// An absent full quotation supplies no source coordinates that
			// could disprove its existing typed scope.
			if !private && memoryAdmissionPerspectiveEvidenceContains(unlocated, item) {
				private = true
			}
			if private != memoryAdmissionPerspectiveEvidenceContains(memoryPerspectiveEvidenceScope{protected: protected}, item) {
				scope.sourceQuotes[key] = private
			}
		}
	}
	visit(extraction)
	// Direct evidence retains the existing sanitizer's output, which may be
	// shorter than the extraction quotation. Resolve that actual stored span
	// too, using the same source coordinates and no separate overlap policy.
	for _, excerpt := range stringsFromAny(extraction["evidence_excerpts"]) {
		visit(sanitizeEvidenceExcerptForTurn(excerpt, content[0]))
	}
	return scope, false
}

func memoryEvidenceQuoteSpans(source, quote string) [][2]int {
	spans := [][2]int{}
	if quote == "" {
		return spans
	}
	for from := 0; from < len(source); {
		index := strings.Index(source[from:], quote)
		if index < 0 {
			break
		}
		start := from + index
		spans = append(spans, [2]int{start, start + len(quote)})
		from = start + 1
	}
	return spans
}

func memoryAdmissionEvidenceJSON(extraction map[string]any, content string) string {
	evidence := map[string]any{"evidence_excerpts": stringsFromAny(extraction["evidence_excerpts"]), "relationship_memory": extraction["relationship_memory"]}
	scope, _ := memoryAdmissionPerspectiveEvidenceScope(extraction, content)
	if len(scope.sourceQuotes) > 0 {
		evidence["source_quote_scope"] = scope.sourceQuotes
	}
	return mustCompactJSON(evidence)
}

func memoryPerspectiveEvidenceScopeFromStored(extraction map[string]any, evidence string) memoryPerspectiveEvidenceScope {
	scope, _ := memoryAdmissionPerspectiveEvidenceScope(extraction)
	for text, value := range mapFromAny(parseJSONMap(evidence)["source_quote_scope"]) {
		if private, ok := value.(bool); ok {
			scope.sourceQuotes[text] = private
		}
	}
	return scope
}

func memoryAdmissionAddPerspectiveEvidenceScope(protected map[string]bool, item map[string]any) {
	excerpt := strings.TrimSpace(extractionFirstNonEmpty(
		stringFromMap(item, "evidence_excerpt"),
		stringFromMap(item, "evidence"),
		stringFromMap(item, "source_excerpt"),
	))
	if excerpt == "" {
		return
	}
	if normalized := normalizeArtifactDedupeText(excerpt); normalized != "" {
		protected[normalized] = true
	}
}

// Source occurrence decisions take precedence over context-free containment.
// Without the original source, retain the existing exact contiguous quote
// relationship; do not guess partial overlaps from coincidental shared words.
func memoryAdmissionPerspectiveEvidenceContains(scope memoryPerspectiveEvidenceScope, excerpt string) bool {
	if len(scope.sourceQuotes) == 0 && len(scope.protected) == 0 {
		return false // nothing private to match, whatever the excerpt
	}
	key := normalizeArtifactDedupeText(excerpt)
	if key == "" {
		return false
	}
	if private, exists := scope.sourceQuotes[key]; exists {
		return private
	}
	for source := range scope.protected {
		if source != "" && (strings.Contains(source, key) || strings.Contains(key, source)) {
			return true
		}
	}
	return false
}

func buildMemoryAdmissionEvidence(
	ctx context.Context,
	sid string,
	turnIndex int,
	extraction map[string]any,
	content string,
	languageContext map[string]any,
	existing []store.DirectEvidence,
	now time.Time,
	result *artifactSaveResult,
) []*store.DirectEvidence {
	out := []*store.DirectEvidence{}
	seen := map[string]bool{}
	perspectiveEvidenceKeys, _ := memoryAdmissionPerspectiveEvidenceScope(extraction, content)
	maxID := int64(0)
	for _, item := range existing {
		if item.ID > maxID {
			maxID = item.ID
		}
	}
	for excerptIndex, rawText := range stringsFromAny(extraction["evidence_excerpts"]) {
		text := sanitizeEvidenceExcerptForTurn(rawText, content)
		if text == "" {
			result.addSkipReason("direct_evidence", "not_grounded_in_current_turn", rawText)
			continue
		}
		key := strings.TrimSpace(text)
		if seen[key] {
			result.addSkipReason("direct_evidence", "duplicate_source_turn_excerpt", map[string]any{
				"turn_index": turnIndex, "text": text,
			})
			continue
		}
		seen[key] = true
		evidenceKind := "turn_excerpt"
		if memoryAdmissionPerspectiveEvidenceContains(perspectiveEvidenceKeys, text) {
			evidenceKind = "perspective_scoped_turn_excerpt"
		}
		evidence := &store.DirectEvidence{
			ID:                   maxID + int64(len(out)) + 1,
			ChatSessionID:        sid,
			EvidenceKind:         evidenceKind,
			EvidenceText:         text,
			SourceTurnStart:      turnIndex,
			SourceTurnEnd:        turnIndex,
			TurnAnchor:           turnIndex,
			ArchiveState:         "verified_direct",
			CaptureStage:         "critic_extract",
			CaptureVerification:  "verified",
			CommittedGate:        "auto_grounded_excerpt",
			LineageJSON:          mustCompactJSON(completeTurnEvidenceLineage("critic.evidence_excerpts", excerptIndex, languageContext, stringFromMap(extraction, "input_mode"))),
			SourceMessageIDsJSON: mustCompactJSON([]string{fmt.Sprintf("turn:%d", turnIndex)}),
			CreatedAt:            now,
		}
		for _, prior := range existing {
			if prior.ChatSessionID == sid &&
				prior.SourceTurnStart == turnIndex &&
				prior.SourceTurnEnd == turnIndex &&
				prior.CaptureStage == "critic_extract" &&
				strings.TrimSpace(prior.EvidenceText) == key {
				evidence.ID = prior.ID
				break
			}
		}
		baseImportance := clampFloat(extractionFloatFromAny(extraction["importance_score"], 3), 1, 10) / 10.0
		result.addConflictReport(ctx, *evidence, existing)
		result.RetentionDecisions = append(result.RetentionDecisions, applyRetentionPolicy(evidence, baseImportance, existing))
		out = append(out, evidence)
	}
	return out
}

func replaceCurrentCriticEvidence(
	existing []store.DirectEvidence,
	sid string,
	turnIndex int,
	desired []*store.DirectEvidence,
) []store.DirectEvidence {
	out := make([]store.DirectEvidence, 0, len(existing)+len(desired))
	for _, item := range existing {
		if item.ChatSessionID == sid &&
			item.SourceTurnStart == turnIndex &&
			item.SourceTurnEnd == turnIndex &&
			item.CaptureStage == "critic_extract" {
			continue
		}
		out = append(out, item)
	}
	for _, item := range desired {
		if item != nil {
			out = append(out, *item)
		}
	}
	return out
}

func memoryAdmissionCanonicalResultJSON(extraction map[string]any) string {
	return mustCompactJSON(normalizePreciseMemoryValue(extraction))
}

func memoryAdmissionResultHashFromCanonicalJSON(
	sourceRevision string,
	canonicalResultJSON string,
	derivationVersion string,
	extractorVersion string,
	indexVersion string,
) string {
	material := strings.Join([]string{
		strings.TrimSpace(sourceRevision),
		strings.TrimSpace(derivationVersion),
		strings.TrimSpace(extractorVersion),
		strings.TrimSpace(indexVersion),
		strings.TrimSpace(canonicalResultJSON),
	}, "\x1f")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(material)))
}
