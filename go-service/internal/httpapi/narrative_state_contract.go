package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

const (
	narrativeStateContractVersion   = "narrative_state.v1"
	narrativeStateStatusKey         = "narrative_state"
	narrativeStateMinimumConfidence = 0.7
)

type narrativeStateClaim struct {
	Subject          string
	SubjectType      string
	StateSlot        string
	LifecycleKey     string
	Value            string
	ClaimScope       string
	PerspectiveOwner string
	Transition       string
	Confidence       float64
	EvidenceExcerpt  string
	SourceKind       string
	SourceIndex      int
	PendingThread    *store.PendingThread
	LifecycleDetails map[string]any
	SourceFields     []string
	TemporalContext  map[string]any
}

func normalizeNarrativeStateClaims(extraction map[string]any) []narrativeStateClaim {
	out := []narrativeStateClaim{}
	resolvedLifecycleKeys, resolvedLegacySubjects := narrativeResolvedThreadIdentities(extraction)
	appendClaim := func(raw any, sourceKind string, index int) {
		item := mapFromAny(raw)
		if len(item) == 0 {
			return
		}
		claim := narrativeStateClaim{
			Subject:          strings.TrimSpace(extractionFirstNonEmpty(stringFromMap(item, "subject"), stringFromMap(item, "entity"), stringFromMap(item, "owner"))),
			SubjectType:      normalizeNarrativeSubjectType(stringFromMap(item, "subject_type")),
			StateSlot:        normalizeNarrativeStateSlot(extractionFirstNonEmpty(stringFromMap(item, "state_slot"), stringFromMap(item, "slot"), stringFromMap(item, "relation_dimension"))),
			LifecycleKey:     normalizeNarrativeLifecycleKey(stringFromMap(item, "lifecycle_key")),
			Value:            strings.TrimSpace(extractionFirstNonEmpty(stringFromMap(item, "value"), stringFromMap(item, "state_value"), stringFromMap(item, "belief"))),
			ClaimScope:       normalizeNarrativeClaimScope(extractionFirstNonEmpty(stringFromMap(item, "claim_scope"), sourceKind)),
			PerspectiveOwner: strings.TrimSpace(extractionFirstNonEmpty(stringFromMap(item, "perspective_owner"), stringFromMap(item, "believer"), stringFromMap(item, "knower"))),
			Transition:       normalizeNarrativeTransition(stringFromMap(item, "transition")),
			Confidence:       clampFloat(extractionFloatFromAny(item["confidence"], 0.8), 0, 1),
			EvidenceExcerpt:  strings.TrimSpace(extractionFirstNonEmpty(stringFromMap(item, "evidence_excerpt"), stringFromMap(item, "evidence"))),
			SourceKind:       sourceKind,
			SourceIndex:      index,
			LifecycleDetails: item,
			SourceFields:     stringsFromAny(item["source_fields"]),
			TemporalContext:  map[string]any{},
		}
		for _, key := range []string{"observed_at", "occurrence_time", "validity", "scene_scope", "temporal_context", "relative_expression", "relative"} {
			if value, exists := item[key]; exists {
				claim.TemporalContext[key] = value
			}
		}
		if claim.SubjectType == "" {
			claim.SubjectType = "entity"
		}
		if claim.Transition == "" {
			claim.Transition = "set"
		}
		if claim.Transition == "set" && ((claim.LifecycleKey != "" && resolvedLifecycleKeys[claim.LifecycleKey]) ||
			(claim.LifecycleKey == "" && resolvedLegacySubjects[normalizeArtifactDedupeText(claim.Subject)])) {
			claim.Transition = "resolve"
		}
		if claim.ClaimScope == "belief" && claim.PerspectiveOwner == "" {
			claim.PerspectiveOwner = claim.Subject
		}
		if claim.Subject == "" || claim.StateSlot == "" || claim.Value == "" || claim.EvidenceExcerpt == "" {
			return
		}
		out = append(out, claim)
	}
	for i, raw := range sliceFromAny(extraction["state_claims"]) {
		appendClaim(raw, "objective", i)
	}
	return out
}

func normalizeNarrativeLifecycleKey(raw string) string {
	return normalizeArtifactDedupeText(raw)
}

func narrativeLifecycleStorageKey(raw string) string {
	key := normalizeNarrativeLifecycleKey(raw)
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("narrative-lifecycle.v1\x1f" + key))
	return "thread_lifecycle_" + hex.EncodeToString(sum[:12])
}

func narrativeResolvedThreadIdentities(extraction map[string]any) (map[string]bool, map[string]bool) {
	lifecycleKeys := map[string]bool{}
	legacySubjects := map[string]bool{}
	appendItems := func(raw any) {
		for _, value := range sliceFromAny(raw) {
			item := mapFromAny(value)
			if len(item) == 0 {
				if subject := normalizeArtifactDedupeText(extractionStringFromAny(value)); subject != "" {
					legacySubjects[subject] = true
				}
				continue
			}
			if key := normalizeNarrativeLifecycleKey(stringFromMap(item, "lifecycle_key")); key != "" {
				lifecycleKeys[key] = true
			}
			if subject := normalizeArtifactDedupeText(extractionFirstNonEmpty(
				stringFromMap(item, "subject"), stringFromMap(item, "title"),
				stringFromMap(item, "description"),
			)); subject != "" {
				legacySubjects[subject] = true
			}
		}
	}
	appendItems(extraction["resolved_threads"])
	stateDeltas := mapFromAny(extraction["state_deltas"])
	appendItems(stateDeltas["resolved_threads"])
	appendItems(mapFromAny(stateDeltas["unresolved_threads"])["resolved"])
	return lifecycleKeys, legacySubjects
}

func appendNarrativeStateEvidenceExcerpts(extraction map[string]any) map[string]any {
	if extraction == nil {
		return extraction
	}
	excerpts := stringsFromAny(extraction["evidence_excerpts"])
	seen := map[string]bool{}
	for _, excerpt := range excerpts {
		seen[normalizeArtifactDedupeText(excerpt)] = true
	}
	for _, key := range []string{"narrative_events", "state_claims", "belief_updates"} {
		for _, raw := range sliceFromAny(extraction[key]) {
			item := mapFromAny(raw)
			excerpt := strings.TrimSpace(extractionFirstNonEmpty(stringFromMap(item, "evidence_excerpt"), stringFromMap(item, "evidence")))
			normalized := normalizeArtifactDedupeText(excerpt)
			if excerpt == "" || normalized == "" || seen[normalized] {
				continue
			}
			seen[normalized] = true
			excerpts = append(excerpts, excerpt)
		}
	}
	extraction["evidence_excerpts"] = excerpts
	return extraction
}

func normalizeNarrativeSubjectType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "character", "person", "npc":
		return "character"
	case "world", "setting":
		return "world"
	case "location", "place":
		return "location"
	case "faction", "organization", "group":
		return "faction"
	case "session", "scene":
		return "session"
	case "item", "object", "entity":
		return "entity"
	default:
		return ""
	}
}

func normalizeNarrativeClaimScope(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "objective", "fact", "canonical":
		return "objective"
	case "belief", "subjective", "perception":
		return "belief"
	case "rumor", "suspected":
		return "rumor"
	case "secret", "private":
		return "secret"
	default:
		return "objective"
	}
}

func normalizeNarrativeTransition(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "set", "reaffirm", "change", "reversal", "recovery", "correction", "reveal", "resolve", "uncertain", "clear",
		"defer", "abandon", "complete", "supersede", "reopen", "resume", "create", "progress", "partial", "cancel", "modify", "pause", "missed", "refused", "impossible":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func normalizeNarrativeStateSlot(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	var b strings.Builder
	lastUnderscore := false
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			b.WriteRune(r)
			lastUnderscore = false
			continue
		}
		if !lastUnderscore {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func narrativeStateOwnerID(claim narrativeStateClaim) string {
	parts := []string{
		strings.ToLower(strings.TrimSpace(claim.SubjectType)),
		strings.ToLower(strings.TrimSpace(claim.Subject)),
		strings.ToLower(strings.TrimSpace(claim.StateSlot)),
		strings.ToLower(strings.TrimSpace(claim.ClaimScope)),
		strings.ToLower(strings.TrimSpace(claim.PerspectiveOwner)),
	}
	if claim.LifecycleKey != "" {
		parts = []string{
			"lifecycle",
			normalizeNarrativeLifecycleKey(claim.LifecycleKey),
			strings.ToLower(strings.TrimSpace(claim.ClaimScope)),
			strings.ToLower(strings.TrimSpace(claim.PerspectiveOwner)),
		}
	}
	key := strings.Join(parts, "|")
	sum := sha256.Sum256([]byte(key))
	return "state:" + hex.EncodeToString(sum[:12])
}

func narrativeStateOwnerScope(claim narrativeStateClaim) string {
	// One generic registry owns the lane. The semantic subject/perspective scope
	// remains in ValueJSON, while OwnerID identifies the exact current slot.
	return "entity"
}

func narrativeStateOwnerLabel(claim narrativeStateClaim) string {
	if claim.PerspectiveOwner != "" {
		return claim.PerspectiveOwner + " -> " + claim.Subject + " / " + claim.StateSlot
	}
	return claim.Subject + " / " + claim.StateSlot
}

func narrativeStateValuePayload(claim narrativeStateClaim, previousValue string, turnIndex int) map[string]any {
	payload := map[string]any{
		"contract_version":  narrativeStateContractVersion,
		"subject":           claim.Subject,
		"subject_type":      claim.SubjectType,
		"state_slot":        claim.StateSlot,
		"lifecycle_key":     claim.LifecycleKey,
		"value":             claim.Value,
		"claim_scope":       claim.ClaimScope,
		"perspective_owner": claim.PerspectiveOwner,
		"transition":        claim.Transition,
		"confidence":        claim.Confidence,
		"previous_value":    strings.TrimSpace(previousValue),
		"source_turn":       turnIndex,
	}
	if claim.PendingThread != nil {
		payload["pending_thread"] = claim.PendingThread
	}
	if len(claim.LifecycleDetails) > 0 && narrativeClaimIsLifecycle(claim) {
		payload["lifecycle_details"] = claim.LifecycleDetails
	}
	if len(claim.SourceFields) > 0 {
		payload["source_fields"] = claim.SourceFields
	}
	for key, value := range claim.TemporalContext {
		payload[key] = value
	}
	return payload
}

func narrativeStateEvidencePayload(claim narrativeStateClaim, evidenceIDs []int64, turnIndex int, sourceRevision string) map[string]any {
	payload := map[string]any{
		"contract_version":    narrativeStateContractVersion,
		"source":              "critic." + claim.SourceKind,
		"source_index":        claim.SourceIndex,
		"source_turn":         turnIndex,
		"evidence_excerpt":    claim.EvidenceExcerpt,
		"direct_evidence_ids": evidenceIDs,
		"current_projection":  true,
	}
	if sourceRevision = strings.TrimSpace(sourceRevision); sourceRevision != "" {
		payload["source_revision"] = sourceRevision
	}
	return payload
}

// Match only typography in a single contiguous source span. Keep byte offsets
// through normalization so persisted evidence is always the original text.
// Other evidence consumers retain sanitizeEvidenceExcerptForTurn unchanged.
func narrativeStateEvidenceExcerpt(excerpt, content string, wholeMessage bool) string {
	normalize := func(text string) (string, []int, []int) {
		var out strings.Builder
		starts, ends := []int{}, []int{}
		space := false
		for offset, r := range text {
			end := offset + len(string(r))
			if unicode.IsSpace(r) {
				if space {
					ends[len(ends)-1] = end
					continue
				}
				r, space = ' ', true
			} else {
				space = false
				switch r {
				case '\'', '“', '”', '„', '«', '»', '「', '」', '『', '』', '‘', '’', '‚':
					r = '"'
				}
			}
			out.WriteRune(r)
			for range len(string(r)) {
				starts, ends = append(starts, offset), append(ends, end)
			}
		}
		return out.String(), starts, ends
	}
	text := strings.TrimSpace(excerpt)
	if len([]rune(text)) > 500 {
		text = string([]rune(text)[:500])
	}
	source, starts, ends := normalize(content)
	match := func(quote string) string {
		quote, _, _ = normalize(strings.TrimSpace(quote))
		if quote == "" || (!wholeMessage && quote == strings.TrimSpace(source)) {
			return ""
		}
		if at := strings.Index(source, quote); at >= 0 {
			return content[starts[at]:ends[at+len(quote)-1]]
		}
		return ""
	}
	if found := match(text); found != "" {
		return found
	}
	return match(strings.Trim(text, " \t\r\n\"'“”‘’„‚«»『』「」()[]{}（）［］｛｝【】〈〉《》"))
}

func (s *Server) narrativePreviousCriticSources(ctx context.Context, sid, revision string, turn int) []string {
	reader, ok := s.Store.(store.SourceRevisionStore)
	if !ok || revision == "" || turn <= 1 {
		return nil
	}
	source, err := reader.GetSourceRevision(ctx, sid, revision)
	if err != nil || source == nil {
		return nil
	}
	var snapshot completeTurnCriticInputSnapshot
	if json.Unmarshal([]byte(source.CriticInputSnapshotJSON), &snapshot) != nil {
		return nil
	}
	var texts []string
	for _, message := range snapshot.ContextMessages {
		if stringFromMap(message, "source") == "previous_canonical_turn" && intFromAny(message["turn_index"], 0) == turn-1 {
			texts = append(texts, stringFromMap(message, "content"))
		}
	}
	return texts
}

// A legacy pending description does not replace an explicit lifecycle value.
// Copy just its description; retain the last value, phase, obligations and time.
func narrativePendingDescriptionUpdate(claim narrativeStateClaim, previous map[string]any, explicitClaim *narrativeStateClaim, history []store.StatusChangeEvent, turn int, now time.Time) map[string]any {
	if claim.SourceKind != "pending_threads" || claim.Transition != "set" || stringFromMap(previous, "value") == "" {
		return nil
	}
	if value, explicit := claim.LifecycleDetails["value"]; explicit && normalizeArtifactDedupeText(extractionStringFromAny(value)) != normalizeArtifactDedupeText(stringFromMap(previous, "value")) {
		return nil
	}
	payload := parseJSONMap(mustCompactJSON(previous))
	thread := narrativePendingSnapshot(payload)
	if thread == nil || claim.PendingThread == nil {
		return nil
	}
	description := claim.PendingThread.Description
	if normalizeArtifactDedupeText(thread.Description) == normalizeArtifactDedupeText(description) {
		return nil
	}
	// Repeating an already recorded description is not new detail. Use the
	// history this owner already read, rather than interpreting prose or adding
	// a search. Explicit corrections/transitions keep their existing path.
	ownerID := narrativeStateOwnerID(claim)
	for _, event := range history {
		if event.OwnerID == ownerID && event.EventState == "recorded" {
			if prior := narrativePendingSnapshot(parseJSONMap(event.NewValueJSON)); prior != nil && normalizeArtifactDedupeText(prior.Description) == normalizeArtifactDedupeText(description) {
				return nil
			}
		}
	}
	// A description used as the legacy value is still a value replacement,
	// unless an accompanying explicit claim separates the state from detail.
	// An explicit reaffirmation owns its repeated text. Only an actual appended
	// description outside that text is a separate descriptive update.
	if explicitClaim != nil && explicitClaim.Transition == "reaffirm" {
		value, detail := normalizeArtifactDedupeText(explicitClaim.Value), normalizeArtifactDedupeText(description)
		if value == "" || !strings.HasPrefix(detail, value) || strings.TrimSpace(strings.TrimPrefix(detail, value)) == "" {
			return nil
		}
	} else if explicitClaim == nil && normalizeArtifactDedupeText(stringFromMap(previous, "value")) == normalizeArtifactDedupeText(thread.Description) {
		return nil
	}
	thread.Description = description
	thread.SourceTurn, thread.LastSeenTurn, thread.UpdatedAt = turn, turn, now
	metadata, details := parseJSONMap(thread.HookMetadataJSON), parseJSONMap(thread.DetailsJSON)
	metadata["description"], details["description"] = description, description
	lifecycle := mapFromAny(payload["lifecycle_details"])
	if lifecycle == nil {
		lifecycle = map[string]any{}
	}
	lifecycle["description"] = description
	metadata["lifecycle_details"] = lifecycle
	thread.HookMetadataJSON, thread.DetailsJSON = mustCompactJSON(metadata), mustCompactJSON(details)
	payload["pending_thread"], payload["lifecycle_details"] = thread, lifecycle
	return payload
}

// Compare attributed scopes independently of their observation receipts. The
// stored boundaries keep full provenance; refreshing it alone is not a change
// to the current goal or the knowledge holders of an identified fact.
func narrativeKnowledgeBoundaryScopes(value any) string {
	boundaries := []string{}
	for _, raw := range sliceFromAny(value) {
		boundary := cloneMapAny(mapFromAny(raw))
		delete(boundary, "knowledge_source")
		// An explicit fact identity survives a new extraction revision. Without
		// one, keep the original source path so different origins stay distinct.
		if extractionFirstNonEmpty(stringFromMap(boundary, "fact_ref"), stringFromMap(boundary, "fact_id"), stringFromMap(boundary, "canonical_fact_id"), stringFromMap(boundary, "secret_id")) != "" {
			delete(boundary, "protected_fact_ref")
		}
		// Stored JSON arrays and freshly normalized string slices must compare
		// as the same scope before deduplicating repeated observation receipts.
		boundaries = appendUniqueStringValues(boundaries, mustCompactJSON(normalizePreciseMemoryValue(parseJSONMap(mustCompactJSON(boundary)))))
	}
	sort.Strings(boundaries)
	return mustCompactJSON(boundaries)
}

func narrativeClaimIsLifecycle(claim narrativeStateClaim) bool {
	return claim.ClaimScope == "objective" && (claim.LifecycleKey != "" ||
		(claim.SubjectType == "entity" && claim.StateSlot == "goal_status"))
}

func narrativeLifecycleProjectionStatus(transition string) string {
	switch transition {
	case "defer", "pause":
		return "paused"
	case "abandon", "cancel", "complete", "supersede", "resolve", "clear":
		return "resolved"
	default:
		return "open"
	}
}

func narrativePendingSnapshot(payload map[string]any) *store.PendingThread {
	raw := mapFromAny(payload["pending_thread"])
	if len(raw) == 0 {
		return nil
	}
	var thread store.PendingThread
	if json.Unmarshal([]byte(mustCompactJSON(raw)), &thread) != nil || thread.ThreadKey == "" {
		return nil
	}
	return &thread
}

func narrativePendingClaim(thread store.PendingThread, sourceKind string, index int) narrativeStateClaim {
	metadata := parseJSONMap(thread.HookMetadataJSON)
	subject := strings.TrimSpace(extractionFirstNonEmpty(thread.Title, stringFromMap(metadata, "title"), thread.Description))
	transition := normalizeNarrativeTransition(stringFromMap(metadata, "transition"))
	if transition == "" {
		// Pending entries may carry the Critic's decision as a status alone.
		// Keep that decision instead of treating every entry as open.
		switch strings.ToLower(strings.TrimSpace(stringFromMap(metadata, "status"))) {
		case "resolved":
			transition = "resolve"
		case "paused":
			transition = "pause"
		default:
			transition = "set"
		}
	}
	return narrativeStateClaim{
		Subject: subject, SubjectType: "entity", StateSlot: "goal_status",
		LifecycleKey: normalizeNarrativeLifecycleKey(stringFromMap(metadata, "lifecycle_key")),
		Value:        extractionFirstNonEmpty(stringFromMap(metadata, "value"), thread.Description, subject),
		ClaimScope:   "objective", Transition: transition, Confidence: thread.Confidence,
		EvidenceExcerpt: extractionFirstNonEmpty(stringFromMap(metadata, "evidence_excerpt"), stringFromMap(metadata, "evidence")),
		SourceKind:      sourceKind, SourceIndex: index, PendingThread: &thread, LifecycleDetails: metadata,
	}
}

func narrativePendingThreadForExtraction(sid string, turnIndex int, raw map[string]any, now time.Time) store.PendingThread {
	title := strings.TrimSpace(extractionFirstNonEmpty(stringFromMap(raw, "title"), stringFromMap(raw, "description"), stringFromMap(raw, "thread_type")))
	key := stableKey("thread", title)
	if lifecycleKey := narrativeLifecycleStorageKey(stringFromMap(raw, "lifecycle_key")); lifecycleKey != "" {
		key = lifecycleKey
	}
	return store.PendingThread{
		ChatSessionID: sid, ThreadKey: key, Title: title,
		Description: extractionFirstNonEmpty(stringFromMap(raw, "details"), stringFromMap(raw, "description"), title), Status: "open",
		CreatedTurn: turnIndex, SourceTurn: turnIndex, Priority: intFromAny(raw["priority"], 0),
		HookType: stringFromMap(raw, "thread_type"), ThreadType: stringFromMap(raw, "thread_type"),
		HookMetadataJSON: mustCompactJSON(raw), DetailsJSON: mustCompactJSON(raw),
		Owner: sanitizeParticipantActorName(stringFromMap(raw, "owner")), Target: sanitizeParticipantActorName(stringFromMap(raw, "target")),
		LastSeenTurn: turnIndex, Confidence: clampFloat(extractionFloatFromAny(raw["confidence"], 0), 0, 1), CreatedAt: now, UpdatedAt: now,
	}
}

// Legacy pending/resolution inputs already carry a Critic decision. Normalize
// them into the same state owner without requiring a redundant state_claim.
func narrativeLifecycleClaims(claims []narrativeStateClaim, extraction map[string]any, currents []store.StatusCurrentValue, threads []store.PendingThread, sid string, turnIndex int, now time.Time) []narrativeStateClaim {
	byOwner := map[string]int{}
	for i := range claims {
		byOwner[narrativeStateOwnerID(claims[i])] = i
	}
	threadByKey := map[string]store.PendingThread{}
	for _, thread := range threads {
		if _, exists := threadByKey[thread.ThreadKey]; !exists {
			threadByKey[thread.ThreadKey] = thread
		}
	}
	for _, current := range currents {
		if snapshot := narrativePendingSnapshot(parseJSONMap(current.ValueJSON)); snapshot != nil {
			if _, found := threadByKey[snapshot.ThreadKey]; !found {
				threadByKey[snapshot.ThreadKey] = *snapshot
			}
		}
	}
	for i, raw := range sliceFromAny(extraction["pending_threads"]) {
		thread := narrativePendingThreadForExtraction(sid, turnIndex, mapFromAny(raw), now)
		if thread.Title == "" {
			continue
		}
		if previous, ok := threadByKey[thread.ThreadKey]; ok {
			thread.ID, thread.CreatedTurn, thread.CreatedAt = previous.ID, previous.CreatedTurn, previous.CreatedAt
		}
		threadByKey[thread.ThreadKey] = thread
		claim := narrativePendingClaim(thread, "pending_threads", i)
		ownerID := narrativeStateOwnerID(claim)
		if index, exists := byOwner[ownerID]; exists {
			claims[index].PendingThread = &thread
			// Preserve the independently accepted legacy pending input. A valid
			// explicit transition is processed first; the existing current-state
			// rules make its accompanying pending mention a reaffirmation.
			claims = append(claims, claim)
		} else {
			byOwner[ownerID] = len(claims)
			claims = append(claims, claim)
		}
	}
	resolved := []any{}
	resolved = append(resolved, sliceFromAny(extraction["resolved_threads"])...)
	deltas := mapFromAny(extraction["state_deltas"])
	resolved = append(resolved, sliceFromAny(deltas["resolved_threads"])...)
	resolved = append(resolved, sliceFromAny(mapFromAny(deltas["unresolved_threads"])["resolved"])...)
	threadReadings := []narrativeThreadReading{}
	if len(resolved) > 0 {
		threadReadings = readNarrativeThreads(threadByKey)
	}
	for i, raw := range resolved {
		item := mapFromAny(raw)
		key := normalizeNarrativeLifecycleKey(stringFromMap(item, "lifecycle_key"))
		subject := extractionFirstNonEmpty(stringFromMap(item, "subject"), stringFromMap(item, "title"), stringFromMap(item, "description"))
		if len(item) == 0 {
			subject = extractionStringFromAny(raw)
		}
		matches := []store.PendingThread{}
		for _, reading := range threadReadings {
			if reading.resolvedBy(key, subject) {
				matches = append(matches, reading.thread)
			}
		}
		if len(matches) == 0 && (key != "" || subject != "") {
			if subject == "" {
				for _, current := range currents {
					payload := parseJSONMap(current.ValueJSON)
					if normalizeNarrativeLifecycleKey(stringFromMap(payload, "lifecycle_key")) == key {
						subject = stringFromMap(payload, "subject")
						break
					}
				}
			}
			metadata := map[string]any{"title": subject, "lifecycle_key": key}
			unknownOrigin := narrativePendingThreadForExtraction(sid, turnIndex, metadata, now)
			unknownOrigin.CreatedTurn = 0
			matches = append(matches, unknownOrigin)
		}
		for _, thread := range matches {
			claim := narrativePendingClaim(thread, "resolved_threads", i)
			claim.Transition = "resolve"
			claim.Value = extractionFirstNonEmpty(stringFromMap(item, "value"), stringFromMap(item, "resolution_note"), "resolved")
			claim.EvidenceExcerpt = extractionFirstNonEmpty(stringFromMap(item, "evidence_excerpt"), stringFromMap(item, "evidence"))
			claim.LifecycleDetails = item
			if thread.CreatedTurn == 0 && thread.ID == 0 {
				claim.PendingThread = nil
			}
			ownerID := narrativeStateOwnerID(claim)
			if index, exists := byOwner[ownerID]; exists {
				if narrativeLifecycleProjectionStatus(claims[index].Transition) != "open" {
					claims[index].PendingThread = claim.PendingThread
					claims = append(claims, claim)
					continue
				}
				claims[index] = claim
			} else {
				byOwner[ownerID] = len(claims)
				claims = append(claims, claim)
			}
		}
	}
	for i := range claims {
		if !narrativeClaimIsLifecycle(claims[i]) || claims[i].PendingThread != nil {
			continue
		}
		key := narrativeLifecycleStorageKey(claims[i].LifecycleKey)
		if key == "" {
			key = stableKey("thread", claims[i].Subject)
		}
		if thread, ok := threadByKey[key]; ok {
			claims[i].PendingThread = &thread
		}
	}
	sort.SliceStable(claims, func(i, j int) bool {
		return claims[i].SourceKind != "pending_threads" && claims[j].SourceKind == "pending_threads"
	})
	return claims
}

func (s *Server) ensureNarrativeStateDefinition(ctx context.Context, sid string, now time.Time, result *artifactSaveResult) (store.StatusSchemaDefinition, bool) {
	registry, ok := s.Store.(store.StatusSchemaRegistryStore)
	if !ok {
		result.addSkipReason("narrative_state", "status_schema_registry_unavailable", nil)
		return store.StatusSchemaDefinition{}, false
	}
	definition, err := registry.GetStatusSchemaDefinitionByKey(ctx, sid, narrativeStateStatusKey, "entity")
	if err == nil {
		return definition, true
	}
	if !errors.Is(err, store.ErrNotFound) {
		result.addSkipReason("narrative_state", "status_schema_lookup_failed", err.Error())
		return store.StatusSchemaDefinition{}, false
	}
	result.Attempted++
	definitions, err := registry.SaveStatusSchemaDefinitions(ctx, []store.StatusSchemaDefinition{{
		ChatSessionID: sid,
		SchemaName:    "narrative_state",
		StatusKey:     narrativeStateStatusKey,
		Label:         "Narrative current state",
		OwnerScope:    "entity",
		ValueKind:     "note",
		OptionsJSON: mustCompactJSON(map[string]any{
			"contract_version":         narrativeStateContractVersion,
			"generic_state_lane":       true,
			"current_value_key":        "lifecycle_key_or_subject+state_slot+claim_scope+perspective_owner",
			"turn_is_audit_order_only": true,
		}),
		RegistryState: "active",
		CreatedAt:     now,
		UpdatedAt:     now,
	}})
	if err != nil || len(definitions) == 0 {
		if err != nil {
			result.Errors++
			result.ErrorDetails = append(result.ErrorDetails, "SaveStatusSchemaDefinitions(narrative_state): "+err.Error())
			result.addSkipReason("narrative_state", "status_schema_create_failed", err.Error())
		}
		return store.StatusSchemaDefinition{}, false
	}
	result.StatusSchemaDefinitions++
	return definitions[0], true
}

func (s *Server) saveNarrativeStateFromExtraction(ctx context.Context, sid string, turnIndex int, extraction map[string]any, content string, evidence []store.DirectEvidence, now time.Time, result *artifactSaveResult) {
	if s == nil || s.Store == nil || result == nil {
		return
	}
	claims := normalizeNarrativeStateClaims(extraction)
	events := sliceFromAny(extraction["narrative_events"])
	resolvedKeys, resolvedSubjects := narrativeResolvedThreadIdentities(extraction)
	if len(claims) == 0 && len(events) == 0 && len(sliceFromAny(extraction["pending_threads"])) == 0 && len(resolvedKeys) == 0 && len(resolvedSubjects) == 0 {
		return
	}
	sourceRevision := ""
	sourceContract := ""
	if sourceContext, ok := ctx.Value(entityIdentitySourceContextKey{}).(entityIdentitySourceContext); ok {
		sourceRevision = strings.TrimSpace(sourceContext.Revision)
		sourceContract = sourceContext.ContractVersion
	}
	currentStore, currentOK := s.Store.(store.StatusCurrentValueStore)
	lifecycle, lifecycleOK := s.Store.(store.StatusLifecycleStore)
	if !currentOK || !lifecycleOK {
		result.addSkipReason("narrative_state", "status_current_or_lifecycle_store_unavailable", map[string]any{"claims": len(claims), "events": len(events)})
		return
	}
	definition, ok := s.ensureNarrativeStateDefinition(ctx, sid, now, result)
	if !ok {
		return
	}
	currentValues, err := currentStore.ListStatusCurrentValues(ctx, sid, "entity", "", narrativeStateStatusKey, -1)
	if err != nil {
		result.addSkipReason("narrative_state", "current_state_read_failed", err.Error())
		return
	}
	currentByOwner := map[string]store.StatusCurrentValue{}
	for _, item := range currentValues {
		currentByOwner[item.OwnerID] = item
	}
	threads, threadErr := s.Store.ListPendingThreads(ctx, sid, "all")
	if threadErr != nil {
		result.addSkipReason("narrative_state", "pending_projection_read_failed", threadErr.Error())
	}
	claims = narrativeLifecycleClaims(claims, extraction, currentValues, threads, sid, turnIndex, now)
	run := &narrativeStateSave{
		s: s, ctx: ctx, sid: sid, turnIndex: turnIndex, extraction: extraction, content: content, evidence: evidence, now: now, result: result,
		sourceRevision: sourceRevision, sourceContract: sourceContract, currentStore: currentStore, lifecycle: lifecycle, definition: definition,
		currentByOwner: currentByOwner, threads: threads, explicitClaims: map[string]narrativeStateClaim{}, acceptedTransitions: map[string]bool{},
	}
	run.existingEvents, _ = lifecycle.ListStatusChangeEvents(ctx, sid, "", "", narrativeStateStatusKey, 1000)
	run.observationContext = reversibleObservationContext(ctx, s.Store, sid)
	run.previousSources = s.narrativePreviousCriticSources(ctx, sid, sourceRevision, turnIndex)
	for _, claim := range claims {
		if claim.SourceKind == "objective" {
			run.explicitClaims[narrativeStateOwnerID(claim)] = claim
		}
	}
	for _, claim := range claims {
		run.saveClaim(claim)
	}
	for index, raw := range events {
		run.saveEvent(index, raw)
	}
}

func narrativeStateMatchingEvidenceIDs(evidence []store.DirectEvidence, turnIndex int, excerpt string) []int64 {
	needle := normalizeArtifactDedupeText(excerpt)
	ids := []int64{}
	for _, item := range evidence {
		if item.ID <= 0 || needle == "" {
			continue
		}
		anchor := item.TurnAnchor
		if anchor == 0 {
			anchor = item.SourceTurnStart
		}
		if turnIndex > 0 && anchor > 0 && anchor != turnIndex {
			continue
		}
		candidate := normalizeArtifactDedupeText(item.EvidenceText)
		if candidate == needle || strings.Contains(candidate, needle) || strings.Contains(needle, candidate) {
			ids = append(ids, item.ID)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

type narrativeManualTrustSnapshot struct {
	Storylines []store.Storyline
	Pending    []store.PendingThread
	WorldRules []store.WorldRule
}

func captureNarrativeManualTrust(ctx context.Context, st store.Store, sid string) (narrativeManualTrustSnapshot, error) {
	var snapshot narrativeManualTrustSnapshot
	var err error
	snapshot.Storylines, err = st.ListStorylines(ctx, sid)
	if err != nil && !errors.Is(err, store.ErrNotEnabled) {
		return snapshot, err
	}
	snapshot.Pending, err = st.ListPendingThreads(ctx, sid, "all")
	if err != nil && !errors.Is(err, store.ErrNotEnabled) {
		return snapshot, err
	}
	snapshot.WorldRules, err = st.ListWorldRules(store.WithRowOutline(ctx), sid)
	if err != nil && !errors.Is(err, store.ErrNotEnabled) {
		return snapshot, err
	}
	return snapshot, nil
}

// Reapply only trust metadata to identities that survived rollback. The content
// and existence of each item remain governed by the surviving source history.
func restoreNarrativeManualTrust(ctx context.Context, st store.Store, sid string, before narrativeManualTrustSnapshot) error {
	if patcher, ok := st.(interface {
		PatchPendingThreadTrust(context.Context, int64, map[string]any) ([]string, error)
	}); ok {
		items, err := st.ListPendingThreads(ctx, sid, "all")
		if err != nil {
			return err
		}
		prior := map[string]store.PendingThread{}
		for _, item := range before.Pending {
			if item.ThreadKey != "" {
				prior[item.ThreadKey] = item
			}
		}
		for _, item := range items {
			old, exists := prior[item.ThreadKey]
			if exists && (old.Pinned != item.Pinned || old.Suppressed != item.Suppressed || old.UserCorrected != item.UserCorrected) {
				if _, err := patcher.PatchPendingThreadTrust(ctx, item.ID, map[string]any{"pinned": old.Pinned, "suppressed": old.Suppressed, "user_corrected": old.UserCorrected}); err != nil {
					return err
				}
			}
		}
	}
	if patcher, ok := st.(interface {
		PatchWorldRuleTrust(context.Context, int64, map[string]any) ([]string, error)
	}); ok {
		items, err := st.ListWorldRules(store.WithRowOutline(ctx), sid)
		if err != nil {
			return err
		}
		prior := map[[3]string]store.WorldRule{}
		for _, item := range before.WorldRules {
			prior[[3]string{item.Scope, item.ScopeName, item.Key}] = item
		}
		for _, item := range items {
			old, exists := prior[[3]string{item.Scope, item.ScopeName, item.Key}]
			if exists && (old.Pinned != item.Pinned || old.Suppressed != item.Suppressed || old.UserCorrected != item.UserCorrected) {
				if _, err := patcher.PatchWorldRuleTrust(ctx, item.ID, map[string]any{"pinned": old.Pinned, "suppressed": old.Suppressed, "user_corrected": old.UserCorrected}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// listUnsourcedNarrativeEvents lists at least the narrative events that name no
// source revision.
func listUnsourcedNarrativeEvents(ctx context.Context, st store.Store, lifecycle store.StatusLifecycleStore, sid string) ([]store.StatusChangeEvent, error) {
	if lister, ok := st.(store.UnsourcedStatusEventLister); ok {
		return lister.ListUnsourcedStatusChangeEvents(ctx, sid, narrativeStateStatusKey)
	}
	return lifecycle.ListStatusChangeEvents(ctx, sid, "", "", narrativeStateStatusKey, -1)
}

func restoreNarrativeCurrentStatesAfterRollback(ctx context.Context, st store.Store, sid string, maxSourceTurn int, priorTrust ...narrativeManualTrustSnapshot) (int, error) {
	var before narrativeManualTrustSnapshot
	if len(priorTrust) > 0 {
		before = priorTrust[0]
	}
	currentStore, currentOK := st.(store.StatusCurrentValueStore)
	lifecycle, lifecycleOK := st.(store.StatusLifecycleStore)
	if !currentOK || !lifecycleOK || maxSourceTurn < 0 {
		return 0, nil
	}
	var events []store.StatusChangeEvent
	var err error
	if reversible, ok := st.(store.ReversibleStatusTransitionStore); ok {
		events, err = reversible.ListLatestReversibleCurrentProjectionEvents(ctx, sid, []string{narrativeStateStatusKey})
		if err == nil {
			legacyEvents, legacyErr := listUnsourcedNarrativeEvents(ctx, st, lifecycle, sid)
			if legacyErr != nil {
				return 0, legacyErr
			}
			for _, event := range legacyEvents {
				if stringFromMap(parseJSONMap(event.EvidenceJSON), "source_revision") == "" {
					events = append(events, event)
				}
			}
		}
	} else {
		events, err = lifecycle.ListStatusChangeEvents(ctx, sid, "", "", narrativeStateStatusKey, -1)
	}
	if err != nil {
		return 0, err
	}
	latest := map[string]store.StatusChangeEvent{}
	seenEvents := map[int64]bool{}
	for _, event := range events {
		if event.ID > 0 && seenEvents[event.ID] {
			continue
		}
		seenEvents[event.ID] = event.ID > 0
		evidence := parseJSONMap(event.EvidenceJSON)
		unknownRepairSource := event.SourceTurn == 0 && stringFromMap(evidence, "source_contract") == store.StateRepairContract
		if event.StatusKey != narrativeStateStatusKey || event.EventKind == "event_observed" || strings.TrimSpace(event.NewValueJSON) == "" || (event.SourceTurn <= 0 && !unknownRepairSource) || event.SourceTurn > maxSourceTurn {
			continue
		}
		current, exists := latest[event.OwnerID]
		observedTurn, previousObservedTurn := store.StatusChangeEventObservationTurn(event), store.StatusChangeEventObservationTurn(current)
		if !exists || observedTurn > previousObservedTurn || (observedTurn == previousObservedTurn && event.ID > current.ID) {
			latest[event.OwnerID] = event
		}
	}
	restored, err := saveNarrativeRestoredStates(ctx, st, currentStore, sid, latest, before)
	if err != nil {
		return restored, err
	}
	if len(priorTrust) > 0 {
		if err := restoreNarrativeManualTrust(ctx, st, sid, before); err != nil {
			return restored, err
		}
	}
	return restored, nil
}

type narrativeCurrentStateView struct {
	Value       store.StatusCurrentValue
	Payload     map[string]any
	Subject     string
	Slot        string
	Current     string
	Previous    string
	Scope       string
	Perspective string
}

func narrativeCurrentStateViews(values []store.StatusCurrentValue) []narrativeCurrentStateView {
	type reading struct {
		view narrativeCurrentStateView
		turn int
		ok   bool
	}
	readings := make([]reading, len(values))
	prepareTurnParallelFor(len(values), func(i int) {
		value := values[i]
		if value.StatusKey != narrativeStateStatusKey || value.WriteState != "current" {
			return
		}
		payload, _ := readMemoryRelationDocument("value_json", value.ValueJSON).Value.(map[string]any)
		view := narrativeCurrentStateView{Value: value, Payload: payload, Subject: strings.TrimSpace(extractionStringFromAny(payload["subject"])), Slot: strings.TrimSpace(extractionStringFromAny(payload["state_slot"])), Current: strings.TrimSpace(extractionStringFromAny(payload["value"])), Previous: strings.TrimSpace(extractionStringFromAny(payload["previous_value"])), Scope: normalizeNarrativeClaimScope(extractionStringFromAny(payload["claim_scope"])), Perspective: strings.TrimSpace(extractionStringFromAny(payload["perspective_owner"]))}
		if (view.Subject == "" && normalizeNarrativeLifecycleKey(stringFromMap(payload, "lifecycle_key")) == "") || view.Slot == "" || view.Current == "" {
			return
		}
		readings[i] = reading{view, store.StatusCurrentObservationTurn(value), true}
	})
	out := []narrativeCurrentStateView{}
	turns := []int{}
	for _, item := range readings {
		if item.ok {
			out = append(out, item.view)
			turns = append(turns, item.turn)
		}
	}
	// Read each row's observation turn once (it parses evidence JSON), then
	// apply the same stable newest-first order.
	sort.Stable(narrativeCurrentStateViewsByTurn{out, turns})
	return out
}

func filterNarrativeCurrentStateViews(views []narrativeCurrentStateView, rawUserInput string, chatLogs []store.ChatLog, activeStates []store.ActiveState) (facts, perceptions []narrativeCurrentStateView, dropped int) {
	context := buildPrepareTurnRecollectionContext(rawUserInput, nil, activeStates, nil, nil)
	relevanceText := context.relevanceText()
	for _, view := range views {
		subjectType := strings.TrimSpace(extractionStringFromAny(view.Payload["subject_type"]))
		global := subjectType == "world" || subjectType == "session"
		relevantSubject := prepareTurnAnyOwnerTokenMatches(prepareTurnOwnerTokens(view.Subject, view.Subject), relevanceText)
		relevantPerspective := view.Perspective != "" && prepareTurnAnyOwnerTokenMatches(prepareTurnOwnerTokens(view.Perspective, view.Perspective), relevanceText)
		if !global && !relevantSubject && !relevantPerspective {
			dropped++
			continue
		}
		switch view.Scope {
		case "belief", "rumor", "secret":
			// Legacy generic narrative-state rows do not have the stable
			// holder/speaker/listener boundary required by perspective_memory.v1.
			// Keep them persisted for audit/reprocessing, but never let them
			// bypass the precise per-holder prepare-turn path.
			dropped++
			continue
		default:
			facts = append(facts, view)
		}
	}
	return facts, perceptions, dropped
}

// haystack is already normalized by normalizeArtifactDedupeText.
func narrativeCorrectionContainsValue(haystack, value string) bool {
	needle := normalizeArtifactDedupeText(value)
	if len([]rune(needle)) < 3 {
		return false
	}
	return strings.Contains(haystack, needle)
}

func narrativeCorrectionMemoryText(selection prepareTurnMemoryLaneSelection) string {
	seen := map[int64]bool{}
	parts := []string{}
	appendItems := func(items []store.Memory) {
		for _, item := range items {
			if item.ID > 0 && seen[item.ID] {
				continue
			}
			if item.ID > 0 {
				seen[item.ID] = true
			}
			if summary := strings.TrimSpace(prepareTurnMemorySummary(item)); summary != "" {
				parts = append(parts, summary)
			}
		}
	}
	appendItems(selection.VectorRelevant)
	appendItems(selection.Relevant)
	appendItems(selection.Recent)
	appendItems(selection.Deep)
	return strings.Join(parts, "\n")
}

func narrativeCorrectionTransitionNeedsCarry(payload map[string]any) bool {
	switch normalizeNarrativeTransition(extractionStringFromAny(payload["transition"])) {
	case "change", "reversal", "recovery", "correction", "reveal", "resolve", "clear":
		return true
	case "defer", "abandon", "complete", "supersede", "reopen", "resume", "progress", "partial", "cancel", "modify", "pause", "missed", "refused", "impossible":
		return normalizeNarrativeLifecycleKey(extractionStringFromAny(payload["lifecycle_key"])) != "" ||
			(normalizeNarrativeSubjectType(extractionStringFromAny(payload["subject_type"])) == "entity" &&
				normalizeNarrativeStateSlot(extractionStringFromAny(payload["state_slot"])) == "goal_status" &&
				normalizeNarrativeClaimScope(extractionStringFromAny(payload["claim_scope"])) == "objective")
	default:
		return false
	}
}

func buildNarrativeContinuityCorrection(views []narrativeCurrentStateView, rawUserInput string, chatLogs []store.ChatLog, activeStates []store.ActiveState, selection prepareTurnMemoryLaneSelection, limit int) (string, map[string]any) {
	limit = prepareTurnRecallLimit(limit)
	ctx := buildPrepareTurnRecollectionContext(rawUserInput, nil, activeStates, nil, nil)
	recentText := normalizeArtifactDedupeText(ctx.relevanceText())
	memoryText := normalizeArtifactDedupeText(narrativeCorrectionMemoryText(selection))
	facts, perceptions, irrelevantDropped := filterNarrativeCurrentStateViews(views, rawUserInput, chatLogs, activeStates)
	lines := []string{
		"Use these corrections only to prevent contradictions or restore omitted continuity. Do not expand them into new events.",
	}
	selected := 0
	conflictCount := 0
	omissionCount := 0
	redundantDropped := 0
	notNeededDropped := 0

	appendView := func(view narrativeCurrentStateView, perspective bool) {
		if selected >= limit {
			return
		}
		currentInRecent := narrativeCorrectionContainsValue(recentText, view.Current)
		if currentInRecent {
			redundantDropped++
			return
		}
		currentInMemory := narrativeCorrectionContainsValue(memoryText, view.Current)
		previousInRecent := view.Previous != "" && narrativeCorrectionContainsValue(recentText, view.Previous)
		previousInMemory := view.Previous != "" && narrativeCorrectionContainsValue(memoryText, view.Previous)
		conflict := previousInRecent || previousInMemory
		explicitSubject := prepareTurnAnyOwnerTokenMatches(prepareTurnOwnerTokens(view.Subject, view.Subject), ctx.rawUserInput)
		explicitPerspective := view.Perspective != "" && prepareTurnAnyOwnerTokenMatches(prepareTurnOwnerTokens(view.Perspective, view.Perspective), ctx.rawUserInput)
		omission := !currentInMemory && (explicitSubject || explicitPerspective) && (view.Previous != "" || narrativeCorrectionTransitionNeedsCarry(view.Payload))
		if !conflict && !omission {
			notNeededDropped++
			return
		}
		reason := "missing current continuity"
		if conflict {
			reason = "supersedes conflicting older state"
			conflictCount++
		} else {
			omissionCount++
		}
		if perspective {
			owner := view.Perspective
			if owner == "" {
				owner = view.Subject
			}
			lines = append(lines, fmt.Sprintf("- Perspective only: %s currently believes about %s / %s: %s (%s).", owner, view.Subject, view.Slot, compactPrepareTurnLine(view.Current, 0), reason))
		} else {
			lines = append(lines, fmt.Sprintf("- Current continuity: %s / %s: %s (%s).", view.Subject, view.Slot, compactPrepareTurnLine(view.Current, 0), reason))
		}
		selected++
	}
	for _, view := range facts {
		appendView(view, false)
	}
	for _, view := range perceptions {
		appendView(view, true)
	}

	text := ""
	if selected > 0 {
		text = makePrepareTurnSection("[Continuity Correction]", lines)
	}
	trace := map[string]any{
		"policy_version":             "continuity_correction.v1",
		"mode":                       "conditional_postscript",
		"selected_count":             selected,
		"conflict_count":             conflictCount,
		"omission_count":             omissionCount,
		"already_present_dropped":    redundantDropped,
		"not_needed_dropped":         notNeededDropped,
		"irrelevant_state_dropped":   irrelevantDropped,
		"memory_candidates_compared": len(selection.VectorRelevant) + len(selection.Relevant) + len(selection.Recent) + len(selection.Deep),
		"injection_rule":             "append_only_when_retrieved_or_recent_context_conflicts_with_or_omits_a_relevant_changed_current_state",
	}
	return text, trace
}

func prepareTurnOpenGoalArtifact(raw any) string {
	payload := mapFromAny(raw)
	if len(payload) == 0 {
		return ""
	}
	subject := strings.TrimSpace(stringFromMap(payload, "subject"))
	title := strings.TrimSpace(stringFromMap(payload, "title"))
	if subject != "" && title != "" &&
		normalizeArtifactDedupeText(subject) != normalizeArtifactDedupeText(title) {
		return ""
	}
	identity := strings.TrimSpace(extractionFirstNonEmpty(subject, title))
	stateSlot := normalizeNarrativeStateSlot(stringFromMap(payload, "state_slot"))
	lifecycleKey := normalizeNarrativeLifecycleKey(stringFromMap(payload, "lifecycle_key"))
	if lifecycleKey != "" {
		return mustCompactJSON(map[string]any{
			"lifecycle_key": lifecycleKey,
			"subject":       identity,
			"state_slot":    stateSlot,
		})
	}
	if identity == "" || stateSlot != "goal_status" {
		return ""
	}
	return mustCompactJSON(map[string]any{
		"subject":    identity,
		"state_slot": stateSlot,
	})
}

func prepareTurnOpenGoalArtifactForTitle(raw any, title string) string {
	artifact := prepareTurnOpenGoalArtifact(raw)
	if artifact == "" {
		return ""
	}
	payload := parseJSONMap(artifact)
	if normalizeArtifactDedupeText(extractionStringFromAny(payload["subject"])) != normalizeArtifactDedupeText(title) {
		return ""
	}
	return artifact
}

func filterPrepareTurnOpenGoalContentViews(raw string, sourceTurn int, closed []narrativeClosedGoal) (string, bool) {
	payload := parseJSONMap(raw)
	if len(payload) == 0 {
		return raw, false
	}
	changed := false
	var pruneOpened func(map[string]any)
	pruneOpened = func(node map[string]any) {
		for key, value := range node {
			child := mapFromAny(value)
			if key == "unresolved_threads" && len(child) > 0 {
				opened := sliceFromAny(child["opened"])
				if len(opened) > 0 {
					kept := make([]any, 0, len(opened))
					for _, item := range opened {
						artifact := prepareTurnOpenGoalArtifact(item)
						if artifact != "" && narrativeClosedGoalsSupersedeArtifact(closed, sourceTurn, artifact) {
							changed = true
							continue
						}
						kept = append(kept, item)
					}
					if len(kept) == 0 {
						delete(child, "opened")
					} else {
						child["opened"] = kept
					}
				}
				if len(child) == 0 {
					delete(node, key)
					continue
				}
			}
			if len(child) > 0 {
				pruneOpened(child)
				if len(child) == 0 {
					delete(node, key)
				}
			}
		}
	}
	pruneOpened(payload)
	if !changed {
		return raw, false
	}
	if !hasMeaningfulPayload(payload) {
		return "", true
	}
	return mustCompactJSON(payload), true
}

func prepareTurnOpenLifecycleStatus(raw string, allowEmpty bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "active", "open", "ongoing", "pending":
		return true
	case "":
		return allowEmpty
	default:
		return false
	}
}

func filterPrepareTurnSupersededOpenGoals(
	values []store.StatusCurrentValue,
	storylines []store.Storyline,
	pendingThreads []store.PendingThread,
	activeStates []store.ActiveState,
	canonicalLayers []store.CanonicalStateLayer,
) ([]store.Storyline, []store.PendingThread, []store.ActiveState, []store.CanonicalStateLayer, map[string]any) {
	trace := map[string]any{
		"policy_version":             "prepare_turn.superseded_open_goals.v1",
		"storylines_dropped":         0,
		"pending_threads_dropped":    0,
		"active_states_dropped":      0,
		"canonical_layers_dropped":   0,
		"user_owned_items_preserved": 0,
	}
	// Every artifact below is checked against the same closed goals.
	closed := narrativeClosedGoals(narrativeCurrentStateViews(values))

	filteredStorylines := make([]store.Storyline, 0, len(storylines))
	for _, item := range storylines {
		if item.Pinned || item.UserCorrected {
			trace["user_owned_items_preserved"] = intFromAny(trace["user_owned_items_preserved"], 0) + 1
			filteredStorylines = append(filteredStorylines, item)
			continue
		}
		sourceTurn := item.LastEvidenceTurn
		if sourceTurn <= 0 {
			sourceTurn = item.LastTurn
		}
		if sourceTurn <= 0 {
			sourceTurn = item.FirstTurn
		}
		artifact := prepareTurnOpenGoalArtifactForTitle(parseJSONMap(item.OngoingTensionsJSON), item.Name)
		if prepareTurnOpenLifecycleStatus(item.Status, false) &&
			artifact != "" &&
			narrativeClosedGoalsSupersedeArtifact(closed, sourceTurn, artifact) {
			trace["storylines_dropped"] = intFromAny(trace["storylines_dropped"], 0) + 1
			continue
		}
		filteredStorylines = append(filteredStorylines, item)
	}

	filteredPendingThreads := make([]store.PendingThread, 0, len(pendingThreads))
	for _, item := range pendingThreads {
		if item.Pinned || item.UserCorrected {
			trace["user_owned_items_preserved"] = intFromAny(trace["user_owned_items_preserved"], 0) + 1
			filteredPendingThreads = append(filteredPendingThreads, item)
			continue
		}
		sourceTurn := item.SourceTurn
		if sourceTurn <= 0 {
			sourceTurn = item.CreatedTurn
		}
		metadata := parseJSONMap(item.HookMetadataJSON)
		if len(metadata) == 0 {
			metadata = parseJSONMap(item.DetailsJSON)
		}
		artifact := prepareTurnOpenGoalArtifactForTitle(metadata, item.Title)
		if prepareTurnOpenLifecycleStatus(item.Status, true) &&
			artifact != "" &&
			narrativeClosedGoalsSupersedeArtifact(closed, sourceTurn, artifact) {
			trace["pending_threads_dropped"] = intFromAny(trace["pending_threads_dropped"], 0) + 1
			continue
		}
		filteredPendingThreads = append(filteredPendingThreads, item)
	}

	filteredActiveStates := make([]store.ActiveState, 0, len(activeStates))
	for _, item := range activeStates {
		if item.StateType == "unresolved_threads" &&
			narrativeClosedGoalsSupersedeArtifact(closed, item.TurnIndex, prepareTurnOpenGoalArtifact(parseJSONMap(item.Content))) {
			trace["active_states_dropped"] = intFromAny(trace["active_states_dropped"], 0) + 1
			continue
		}
		if content, changed := filterPrepareTurnOpenGoalContentViews(item.Content, item.TurnIndex, closed); changed {
			item.Content = content
			if strings.TrimSpace(item.Content) == "" {
				trace["active_states_dropped"] = intFromAny(trace["active_states_dropped"], 0) + 1
				continue
			}
		}
		filteredActiveStates = append(filteredActiveStates, item)
	}

	filteredCanonicalLayers := make([]store.CanonicalStateLayer, 0, len(canonicalLayers))
	for _, item := range canonicalLayers {
		sourceTurn := item.SourceTurn
		if sourceTurn <= 0 {
			sourceTurn = item.TurnIndex
		}
		if item.LayerType == "unresolved_threads" &&
			narrativeClosedGoalsSupersedeArtifact(closed, sourceTurn, prepareTurnOpenGoalArtifact(parseJSONMap(item.Content))) {
			trace["canonical_layers_dropped"] = intFromAny(trace["canonical_layers_dropped"], 0) + 1
			continue
		}
		if content, changed := filterPrepareTurnOpenGoalContentViews(item.Content, sourceTurn, closed); changed {
			item.Content = content
			if strings.TrimSpace(item.Content) == "" {
				trace["canonical_layers_dropped"] = intFromAny(trace["canonical_layers_dropped"], 0) + 1
				continue
			}
		}
		filteredCanonicalLayers = append(filteredCanonicalLayers, item)
	}

	return filteredStorylines, filteredPendingThreads, filteredActiveStates, filteredCanonicalLayers, trace
}
