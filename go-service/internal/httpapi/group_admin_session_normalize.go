package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

type adminSessionNormalizeRequest struct {
	StateRepairs               []adminStateRepairEntry        `json:"state_repairs,omitempty"`
	CharacterProvenanceRepairs []string                       `json:"character_provenance_repairs,omitempty"`
	CharacterProvenanceUndo    []adminCharacterProvenanceUndo `json:"character_provenance_undo,omitempty"`

	ChatSessionID  string                          `json:"chat_session_id"`
	MaxItems       int                             `json:"max_items"`
	BatchSize      int                             `json:"batch_size"`
	TurnIndices    []int                           `json:"turn_indices"`
	ClientMeta     map[string]any                  `json:"client_meta"`
	RepairEntries  []dto.ChatLogRepairEntryRequest `json:"repair_entries"`
	Entries        []dto.ChatLogRepairEntryRequest `json:"entries"`
	DryRun         bool                            `json:"dry_run"`
	SkipRepair     bool                            `json:"skip_repair"`
	SkipRescan     bool                            `json:"skip_rescan"`
	SkipReindex    bool                            `json:"skip_reindex"`
	ForceReindex   *bool                           `json:"force_reindex"`
	ResumeExisting *bool                           `json:"resume_existing"`
	// ApplyTurnEdits lists past turns whose raw text RisuAI changed and the
	// user agreed to take over; see applyNormalizeTurnEdits.
	ApplyTurnEdits []int `json:"apply_turn_edits,omitempty"`
	// RebuildHierarchy remakes the stored summaries hierarchyRebuildTargets
	// lists, which the plugin showed the user first.
	RebuildHierarchy bool `json:"rebuild_hierarchy,omitempty"`
	// ReplayFromTurn derives this turn and every later one again; see
	// clearDerivedForReplay.
	ReplayFromTurn int `json:"replay_from_turn,omitempty"`
	// FromTurn and ToTurn keep the repair to those turns; RedoTurns derives
	// them again; VectorOnly repairs only the vectors. See scoped.
	FromTurn   int  `json:"from_turn,omitempty"`
	ToTurn     int  `json:"to_turn,omitempty"`
	RedoTurns  bool `json:"redo_turns,omitempty"`
	VectorOnly bool `json:"vector_only,omitempty"`
}

func (s *Server) handleAdminSessionNormalize(w http.ResponseWriter, r *http.Request) {
	if !s.usesShadowWriteStore() {
		writeShadowGuard(w, "POST /admin/session-normalize")
		return
	}
	var req adminSessionNormalizeRequest
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBadRequest(w, err.Error())
		return
	}
	sid := strings.TrimSpace(req.ChatSessionID)
	if sid == "" {
		writeBadRequest(w, "chat_session_id is required")
		return
	}
	if problem := req.scopeError(); problem != "" {
		writeBadRequest(w, problem)
		return
	}
	req = req.scoped()
	if s.AdminJobs == nil {
		s.AdminJobs = newAdminJobManager()
	}

	entries := adminSessionNormalizeRepairEntries(req)
	jobRequest := adminSessionNormalizeJobRequest(sid, req, entries)
	job := s.AdminJobs.start("session_normalize", sid, jobRequest, s.withdrawVectorWorkOnCancel(func(ctx context.Context, progress adminJobProgressFunc) (map[string]any, error) {
		return s.runAdminSessionNormalize(ctx, sid, req, progress)
	}))
	job["status"] = "accepted"
	job["job_status"] = "queued"
	job["poll_route"] = "/admin/jobs/" + fmt.Sprint(job["job_id"])
	job["note"] = "session normalize is running in the background; poll the job route for progress"
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) runAdminSessionNormalize(ctx context.Context, sid string, req adminSessionNormalizeRequest, progress adminJobProgressFunc) (map[string]any, error) {
	if req.StateRepairs != nil || req.CharacterProvenanceRepairs != nil || req.CharacterProvenanceUndo != nil {
		return s.runAdminStateRepair(ctx, sid, req, progress)
	}
	if problem := req.scopeError(); problem != "" {
		return nil, errors.New(problem)
	}
	req = req.scoped()
	run := &sessionNormalizeRun{s: s, ctx: ctx, sid: sid, req: req, progress: progress}
	run.inspect()
	if err := run.repairRawLines(); err != nil {
		return nil, err
	}
	if err := run.applyTurnEdits(); err != nil {
		return nil, err
	}
	if err := run.chooseRescanTurns(); err != nil {
		return nil, err
	}
	if err := run.rescan(); err != nil {
		return nil, err
	}
	run.rebuildSummaries()
	if err := run.reindex(); err != nil {
		return nil, err
	}
	run.concludeNormalize()
	run.buildNormalizeResult()
	run.recordNormalize()
	return run.result, nil
}

func (s *Server) repairMissingCharacterIdentities(ctx context.Context, sid string, dryRun bool) map[string]any {
	result := map[string]any{
		"status": "ok", "chat_session_id": sid, "dry_run": dryRun,
		"candidates": 0, "created_identities": 0, "created_surfaces": 0,
		"would_create": 0, "skipped": 0, "failed": 0, "skipped_items": []any{}, "errors": []any{},
		"character_candidates": 0, "character_created_identities": 0, "character_created_surfaces": 0,
		"item_candidates": 0, "item_created_identities": 0, "item_created_surfaces": 0,
	}
	writer, writerOK := s.Store.(store.EntityIdentityWriter)
	catalogReader, catalogOK := s.Store.(store.EntityIdentityCatalogReader)
	history, historyOK := s.Store.(store.SourceRevisionHistoryLister)
	if !writerOK || !catalogOK || !historyOK {
		result["status"] = "skipped"
		result["reason"] = "entity_identity_repair_not_supported"
		return result
	}
	if availability, ok := s.Store.(store.EntityIdentityWriteAvailability); ok && !availability.EntityIdentityWritesEnabled() {
		result["status"] = "skipped"
		result["reason"] = "entity_identity_writes_disabled"
		return result
	}
	unreadable := func(stage string, err error) map[string]any {
		result["status"] = "partial_error"
		result["failed"] = 1
		result["errors"] = []any{map[string]any{"stage": stage, "detail": err.Error()}}
		return result
	}
	states, err := s.Store.ListCharacterStates(ctx, sid)
	if err != nil {
		return unreadable("list_character_states", err)
	}
	identities, err := catalogReader.ListActiveEntityIdentities(ctx, sid)
	if err != nil {
		return unreadable("list_entity_identities", err)
	}
	surfaces, err := catalogReader.ListActiveEntityIdentitySurfaces(ctx, sid)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return unreadable("list_entity_surfaces", err)
	}
	sources, err := history.ListSourceRevisions(store.WithRowOutline(ctx), sid, 0, 0)
	if err != nil {
		return unreadable("list_source_revisions", err)
	}

	repair := &missingIdentityRepair{
		ctx: ctx, writer: writer, sid: sid, dryRun: dryRun, result: result,
		identities: identities, surfaces: surfaces, sourcesByTurn: map[int][]store.MemorySourceRevision{},
		errors: []any{}, skipped: []any{},
	}
	for _, source := range sources {
		if source.ChatSessionID == sid && strings.EqualFold(strings.TrimSpace(source.LifecycleState), "active") {
			repair.sourcesByTurn[source.TurnIndex] = append(repair.sourcesByTurn[source.TurnIndex], source)
		}
	}
	characters := make([]nameMention, 0, len(states))
	for _, state := range states {
		if state.ChatSessionID == sid {
			characters = append(characters, nameMention{state.CharacterName, state.TurnIndex, state.ID})
		}
	}
	repair.run(missingCharacterIdentities, characters)

	triples, err := s.Store.ListKGTriples(ctx, sid)
	if err != nil {
		repair.fail(map[string]any{"stage": "list_item_kg_triples", "detail": err.Error()})
	} else {
		items := []nameMention{}
		for _, triple := range triples {
			if triple.ChatSessionID == sid && durableItemIdentityPredicate(triple.Predicate) {
				items = append(items, nameMention{triple.Object, triple.SourceTurn, triple.ID})
			}
		}
		repair.run(missingItemIdentities, items)
	}
	result["skipped_items"] = repair.skipped
	result["errors"] = repair.errors
	if intFromAny(result["failed"], 0) > 0 {
		result["status"] = "partial_error"
	}
	return result
}

// nameMention is a stored row that names a character or an item.
type nameMention struct {
	name string
	turn int
	id   int64
}

// missingIdentityKind is what differs between repairing characters and items.
type missingIdentityKind struct {
	entityKind, namespace, occurrence string
	keyPrefix                         string
	nameField                         string
	severalReason                     string
	identityStage, surfaceStage       string
}

var (
	missingCharacterIdentities = missingIdentityKind{
		entityKind: "character", namespace: "session_npc", occurrence: "derived_character_state",
		keyPrefix: "session_normalize_character", nameField: "character_name",
		severalReason: "multiple_existing_character_identities",
		identityStage: "save_identity", surfaceStage: "save_surface",
	}
	missingItemIdentities = missingIdentityKind{
		entityKind: "item", namespace: "session_item", occurrence: "derived_kg_item",
		keyPrefix: "session_normalize_item", nameField: "item_name",
		severalReason: "multiple_existing_item_identities",
		identityStage: "save_item_identity", surfaceStage: "save_item_surface",
	}
)

// missingIdentityRepair gives an identity to every stored name that has none.
type missingIdentityRepair struct {
	ctx           context.Context
	writer        store.EntityIdentityWriter
	sid           string
	dryRun        bool
	result        map[string]any
	identities    []store.EntityIdentity
	surfaces      []store.EntityIdentitySurface
	sourcesByTurn map[int][]store.MemorySourceRevision
	errors        []any
	skipped       []any
}

// count adds one to a number of the result.
func (r *missingIdentityRepair) count(key string) {
	r.result[key] = intFromAny(r.result[key], 0) + 1
}

func (r *missingIdentityRepair) fail(detail map[string]any) {
	r.count("failed")
	r.errors = append(r.errors, detail)
}

// known lists the identities that a name has, and the names already written down.
func (r *missingIdentityRepair) known(kind missingIdentityKind) (idsByName map[string][]string, named map[string]bool) {
	active := map[string]bool{}
	idsByName = map[string][]string{}
	for _, identity := range r.identities {
		id := strings.TrimSpace(identity.StableEntityID)
		if identity.ChatSessionID != r.sid || identity.EntityKind != kind.entityKind || id == "" {
			continue
		}
		active[id] = true
		if key := comparableEntityKey(identity.CanonicalLabel); key != "" {
			idsByName[key] = appendUniqueString(idsByName[key], id)
		}
	}
	named = map[string]bool{}
	for _, surface := range r.surfaces {
		if surface.ChatSessionID != r.sid || !active[strings.TrimSpace(surface.StableEntityID)] {
			continue
		}
		if key := comparableEntityKey(surface.SurfaceText); key != "" {
			named[key] = true
		}
	}
	return idsByName, named
}

// run repairs the names of one kind, oldest mention first.
func (r *missingIdentityRepair) run(kind missingIdentityKind, mentions []nameMention) {
	idsByName, named := r.known(kind)
	mentionsByName := map[string][]nameMention{}
	order := []string{}
	for _, mention := range mentions {
		mention.name = strings.TrimSpace(mention.name)
		key := comparableEntityKey(mention.name)
		if key == "" || named[key] {
			continue
		}
		if _, seen := mentionsByName[key]; !seen {
			order = append(order, key)
		}
		mentionsByName[key] = append(mentionsByName[key], mention)
	}
	sort.Strings(order)
	for _, key := range order {
		mentions := mentionsByName[key]
		sort.SliceStable(mentions, func(i, j int) bool {
			if mentions[i].turn != mentions[j].turn {
				return mentions[i].turn < mentions[j].turn
			}
			return mentions[i].id < mentions[j].id
		})
		r.repairName(kind, key, mentions, uniqueNonEmptyStrings(idsByName[key]))
	}
}

// repairName writes the identity of one name, taken from the first mention
// whose turn has exactly one active source.
func (r *missingIdentityRepair) repairName(kind missingIdentityKind, key string, mentions []nameMention, ids []string) {
	r.count("candidates")
	r.count(kind.entityKind + "_candidates")
	name := mentions[0].name
	skip := func(reason string) {
		r.count("skipped")
		r.skipped = append(r.skipped, map[string]any{kind.nameField: name, "reason": reason})
	}
	if len(ids) > 1 {
		skip(kind.severalReason)
		return
	}
	first := slices.IndexFunc(mentions, func(mention nameMention) bool { return len(r.sourcesByTurn[mention.turn]) == 1 })
	if first < 0 {
		skip("unique_active_source_revision_not_found")
		return
	}
	r.count("would_create")
	if r.dryRun {
		return
	}
	turn := mentions[first].turn
	source := r.sourcesByTurn[turn][0]
	now := time.Now().UTC()
	stableID := ""
	if len(ids) == 1 {
		stableID = ids[0]
	} else {
		idempotencyKey := entityIdentityIdempotencyKey(kind.keyPrefix, source.SourceRevision, key)
		stableID = entityIdentityStableID("entity", r.sid, idempotencyKey)
		identity := store.EntityIdentity{
			StableEntityID: stableID, ChatSessionID: r.sid, IdentityNamespace: kind.namespace, EntityKind: kind.entityKind,
			CanonicalLabel: name, LifecycleState: "active", ReviewState: store.EntityIdentityReviewStateSourceObserved,
			PresenceAuthority: "observed", OccurrenceAuthority: kind.occurrence,
			SourceContract: completeTurnSourceAcceptanceContract, SourceRevision: source.SourceRevision,
			SourceLogicalTurnID: source.LogicalTurnID, SourceMessageID: source.SourceMessageID,
			SourceGenerationID: source.SourceGenerationID, SourceContentHash: source.CombinedContentHash,
			SourceTurn: turn, IdempotencyKey: idempotencyKey, MappingRevision: 1,
			FirstSeenTurn: turn, LastSeenTurn: turn, CreatedAt: now, UpdatedAt: now,
		}
		if err := r.writer.SaveEntityIdentity(r.ctx, &identity); err != nil {
			r.fail(map[string]any{kind.nameField: name, "stage": kind.identityStage, "detail": err.Error()})
			return
		}
		r.count("created_identities")
		r.count(kind.entityKind + "_created_identities")
	}
	surfaceKey := entityIdentityIdempotencyKey(kind.keyPrefix+"_surface", stableID, key, source.SourceRevision)
	surface := store.EntityIdentitySurface{
		SurfaceID: entityIdentityStableID("surface", r.sid, surfaceKey), StableEntityID: stableID,
		ChatSessionID: r.sid, IdentityNamespace: kind.namespace, SurfaceKind: "display_name",
		SurfaceText: name, NormalizedSurface: key, Scope: store.EntityIdentitySurfaceScopeCurrent,
		ValidFromTurn: turn, SourceContract: completeTurnSourceAcceptanceContract, SourceRevision: source.SourceRevision,
		SourceTurn: turn, SourceSpanStart: -1, SourceSpanEnd: -1,
		ReviewState: store.EntityIdentityReviewStateSourceObserved, IdempotencyKey: surfaceKey,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := r.writer.SaveEntityIdentitySurface(r.ctx, &surface); err != nil {
		r.fail(map[string]any{kind.nameField: name, "stage": kind.surfaceStage, "detail": err.Error()})
		return
	}
	r.count("created_surfaces")
	r.count(kind.entityKind + "_created_surfaces")
}

func adminSessionNormalizeProgressAdapter(progress adminJobProgressFunc, stage string, base, span int) adminJobProgressFunc {
	if progress == nil {
		return nil
	}
	return func(sub map[string]any) {
		out := cloneMapAny(sub)
		if out == nil {
			out = map[string]any{}
		}
		out["stage"] = stage
		out["subprogress"] = cloneMapAny(sub)
		// An update without a percent (as "now on turn N") keeps the bar
		// where it is.
		if _, ok := sub["progress_percent"]; ok {
			subPct := intFromAny(out["progress_percent"], 0)
			out["progress_percent"] = base + (subPct*span)/100
			if out["progress_percent"].(int) > base+span {
				out["progress_percent"] = base + span
			}
		}
		// Which turns a stage is on is its own: one that does not say clears
		// the last stage's.
		for _, key := range []string{"current_turn", "running_turns", "waiting_turns", "current_summary"} {
			if _, ok := out[key]; !ok {
				out[key] = nil
			}
		}
		progress(out)
	}
}

func adminSessionNormalizeRepairEntries(req adminSessionNormalizeRequest) []dto.ChatLogRepairEntryRequest {
	combined := append([]dto.ChatLogRepairEntryRequest{}, req.RepairEntries...)
	combined = append(combined, req.Entries...)
	byTurn := map[int]dto.ChatLogRepairEntryRequest{}
	for _, item := range combined {
		if item.TurnIndex < 0 {
			continue
		}
		user := ""
		if item.UserContent != nil {
			user = strings.TrimSpace(*item.UserContent)
		}
		assistant := ""
		if item.AssistantContent != nil {
			assistant = strings.TrimSpace(*item.AssistantContent)
		}
		if user == "" && assistant == "" {
			continue
		}
		current := byTurn[item.TurnIndex]
		current.TurnIndex = item.TurnIndex
		if current.UserContent == nil || strings.TrimSpace(*current.UserContent) == "" {
			current.UserContent = item.UserContent
		}
		if current.AssistantContent == nil || strings.TrimSpace(*current.AssistantContent) == "" {
			current.AssistantContent = item.AssistantContent
		}
		if current.CreatedAt == nil || strings.TrimSpace(*current.CreatedAt) == "" {
			current.CreatedAt = item.CreatedAt
		}
		if current.Source == nil || strings.TrimSpace(*current.Source) == "" {
			current.Source = item.Source
		}
		if current.AssistantMessageID == nil || strings.TrimSpace(*current.AssistantMessageID) == "" {
			current.AssistantMessageID = item.AssistantMessageID
		}
		if current.AssistantGenerationID == nil || strings.TrimSpace(*current.AssistantGenerationID) == "" {
			current.AssistantGenerationID = item.AssistantGenerationID
		}
		if current.AssistantContentHash == nil || strings.TrimSpace(*current.AssistantContentHash) == "" {
			current.AssistantContentHash = item.AssistantContentHash
		}
		if current.InputMode == nil || strings.TrimSpace(*current.InputMode) == "" {
			current.InputMode = item.InputMode
		}
		if current.UserInputState == nil || strings.TrimSpace(*current.UserInputState) == "" {
			current.UserInputState = item.UserInputState
		}
		byTurn[item.TurnIndex] = current
	}
	turns := make([]int, 0, len(byTurn))
	for turn := range byTurn {
		turns = append(turns, turn)
	}
	sort.Ints(turns)
	out := make([]dto.ChatLogRepairEntryRequest, 0, len(turns))
	for _, turn := range turns {
		out = append(out, byTurn[turn])
	}
	return out
}

func adminSessionNormalizeSourceObservations(entries []dto.ChatLogRepairEntryRequest) map[int]adminRescanSourceObservation {
	out := map[int]adminRescanSourceObservation{}
	for _, entry := range entries {
		if entry.TurnIndex <= 0 {
			continue
		}
		out[entry.TurnIndex] = adminRescanSourceObservation{
			AssistantMessageID:    stringFromOptional(entry.AssistantMessageID),
			AssistantGenerationID: stringFromOptional(entry.AssistantGenerationID),
			AssistantContentHash:  stringFromOptional(entry.AssistantContentHash),
			InputMode:             stringFromOptional(entry.InputMode),
			UserInputState:        stringFromOptional(entry.UserInputState),
		}
	}
	return out
}

func stringFromOptional(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func adminSessionNormalizeClientMeta(raw map[string]any) map[string]any {
	meta := cloneMapAny(raw)
	if meta == nil {
		meta = map[string]any{}
	}
	meta["source"] = "session_normalize"
	meta["background"] = true
	meta["resume_existing_artifacts"] = true
	meta["full_session_backfill"] = true
	meta["session_normalize_full_session_backfill"] = true
	return meta
}

func adminSessionNormalizeForceReindex(req adminSessionNormalizeRequest) bool {
	if adminSessionNormalizeResumeExisting(req) {
		return false
	}
	if req.ForceReindex == nil {
		return false
	}
	return *req.ForceReindex
}

func adminSessionNormalizeResumeExisting(req adminSessionNormalizeRequest) bool {
	if req.ResumeExisting == nil {
		return true
	}
	return *req.ResumeExisting
}

func adminSessionNormalizeJobRequest(sid string, req adminSessionNormalizeRequest, entries []dto.ChatLogRepairEntryRequest) map[string]any {
	if req.StateRepairs != nil || req.CharacterProvenanceRepairs != nil || req.CharacterProvenanceUndo != nil {
		return map[string]any{
			"chat_session_id": sid, "contract_version": store.StateRepairContract,
			"dry_run": req.DryRun, "background": true, "content_redacted": true,
			"state_repair_count":                len(req.StateRepairs),
			"character_provenance_repair_count": len(req.CharacterProvenanceRepairs),
			"character_provenance_undo_count":   len(req.CharacterProvenanceUndo),
			"skip_rescan":                       true, "skip_reindex": true,
		}
	}
	out := map[string]any{
		"chat_session_id":       sid,
		"max_items":             req.MaxItems,
		"batch_size":            req.BatchSize,
		"turn_indices":          uniqueSortedNonNegativeInts(req.TurnIndices),
		"repair_entry_count":    len(entries),
		"repair_turn_preview":   adminSessionNormalizeEntryTurns(entries, 20),
		"dry_run":               req.DryRun,
		"skip_repair":           req.SkipRepair,
		"skip_rescan":           req.SkipRescan,
		"skip_reindex":          req.SkipReindex,
		"force_reindex":         adminSessionNormalizeForceReindex(req),
		"resume_existing":       adminSessionNormalizeResumeExisting(req),
		"client_meta_keys":      adminSessionNormalizeMetaKeys(req.ClientMeta),
		"content_redacted":      true,
		"background":            true,
		"contract_version":      "session-normalize.v1",
		"destructive":           false,
		"rollback_delete_scope": "never",
	}
	req.addScope(out)
	return out
}

func adminSessionNormalizeEntryTurns(entries []dto.ChatLogRepairEntryRequest, limit int) []int {
	turns := make([]int, 0, len(entries))
	for _, entry := range entries {
		if entry.TurnIndex > 0 {
			turns = append(turns, entry.TurnIndex)
		}
	}
	turns = uniqueSortedNonNegativeInts(turns)
	if limit > 0 && len(turns) > limit {
		return turns[:limit]
	}
	return turns
}

func adminSessionNormalizeMetaKeys(meta map[string]any) []string {
	keys := make([]string, 0, len(meta))
	for key := range meta {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "key") || strings.Contains(lower, "secret") || strings.Contains(lower, "password") || strings.Contains(lower, "token") {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (s *Server) adminSessionNormalizeSnapshot(ctx context.Context, sid string) (map[string]any, []string) {
	counts := map[string]any{
		"chat_log_rows":               0,
		"raw_turns":                   0,
		"raw_complete_turns":          0,
		"raw_partial_turns":           0,
		"raw_assistant_only_turns":    0,
		"raw_user_only_turns":         0,
		"raw_processable_turns":       0,
		"starter_turn_present":        false,
		"memories":                    0,
		"direct_evidence":             0,
		"kg_triples":                  0,
		"world_rules":                 0,
		"episode_summaries":           0,
		"chapter_summaries":           0,
		"arc_summaries":               0,
		"saga_digests":                0,
		"min_turn":                    0,
		"max_turn":                    0,
		"partial_turn_preview":        []int{},
		"assistant_only_turn_preview": []int{},
		"user_only_turn_preview":      []int{},
	}
	warnings := []string{}
	logs, err := s.Store.ListChatLogs(store.WithRowOutline(ctx), sid, 0, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		warnings = append(warnings, "list_chat_logs_failed: "+err.Error())
	} else {
		roleByTurn := map[int]map[string]bool{}
		minTurn, maxTurn := 0, 0
		hasTurn := false
		for _, log := range logs {
			if log.ChatSessionID != sid || log.TurnIndex < 0 {
				continue
			}
			if !hasTurn || log.TurnIndex < minTurn {
				minTurn = log.TurnIndex
			}
			if !hasTurn || log.TurnIndex > maxTurn {
				maxTurn = log.TurnIndex
			}
			hasTurn = true
			role := strings.ToLower(strings.TrimSpace(log.Role))
			if role != "user" && role != "assistant" {
				continue
			}
			if roleByTurn[log.TurnIndex] == nil {
				roleByTurn[log.TurnIndex] = map[string]bool{}
			}
			roleByTurn[log.TurnIndex][role] = true
		}
		partialTurns := []int{}
		assistantOnlyTurns := []int{}
		userOnlyTurns := []int{}
		completeTurns := 0
		dialogueTurns := 0
		starterTurnPresent := false
		for turn, roles := range roleByTurn {
			if turn == 0 {
				starterTurnPresent = roles["assistant"]
				if !starterTurnPresent {
					partialTurns = append(partialTurns, turn)
				}
				continue
			}
			dialogueTurns++
			if roles["user"] && roles["assistant"] {
				completeTurns++
			} else {
				partialTurns = append(partialTurns, turn)
				if roles["assistant"] {
					assistantOnlyTurns = append(assistantOnlyTurns, turn)
				} else if roles["user"] {
					userOnlyTurns = append(userOnlyTurns, turn)
				}
			}
		}
		counts["chat_log_rows"] = len(logs)
		counts["raw_turns"] = dialogueTurns
		counts["raw_complete_turns"] = completeTurns
		counts["raw_partial_turns"] = len(partialTurns)
		counts["raw_assistant_only_turns"] = len(assistantOnlyTurns)
		counts["raw_user_only_turns"] = len(userOnlyTurns)
		counts["raw_processable_turns"] = completeTurns + len(assistantOnlyTurns)
		counts["starter_turn_present"] = starterTurnPresent
		counts["min_turn"] = minTurn
		counts["max_turn"] = maxTurn
		counts["partial_turn_preview"] = uniqueSortedNonNegativeInts(partialTurns)
		counts["assistant_only_turn_preview"] = uniqueSortedNonNegativeInts(assistantOnlyTurns)
		counts["user_only_turn_preview"] = uniqueSortedNonNegativeInts(userOnlyTurns)
	}
	if memories, err := s.Store.ListMemories(store.WithRowOutline(ctx), sid, 0, 0); err == nil {
		counts["memories"] = len(memories)
	} else if !errors.Is(err, store.ErrNotFound) {
		warnings = append(warnings, "list_memories_failed: "+err.Error())
	}
	if evidence, err := s.Store.ListEvidence(store.WithRowOutline(ctx), sid); err == nil {
		counts["direct_evidence"] = len(evidence)
	} else if !errors.Is(err, store.ErrNotFound) {
		warnings = append(warnings, "list_evidence_failed: "+err.Error())
	}
	if kg, err := s.Store.ListKGTriples(store.WithRowOutline(ctx), sid); err == nil {
		counts["kg_triples"] = len(kg)
	} else if !errors.Is(err, store.ErrNotFound) {
		warnings = append(warnings, "list_kg_failed: "+err.Error())
	}
	if rules, err := s.Store.ListWorldRules(ctx, sid); err == nil {
		counts["world_rules"] = len(rules)
	} else if !errors.Is(err, store.ErrNotFound) {
		warnings = append(warnings, "list_world_rules_failed: "+err.Error())
	}
	if episodes, err := s.Store.ListEpisodeSummaries(store.WithRowOutline(ctx), sid, 0, 0, 0); err == nil {
		counts["episode_summaries"] = len(episodes)
	} else if !errors.Is(err, store.ErrNotFound) {
		warnings = append(warnings, "list_episode_summaries_failed: "+err.Error())
	}
	if chapterStore, ok := s.Store.(store.ChapterSummaryStore); ok {
		if chapters, err := chapterStore.SearchChapterSummaries(ctx, sid, "", 0, 0, 0); err == nil {
			counts["chapter_summaries"] = len(chapters)
		} else if !errors.Is(err, store.ErrNotFound) {
			warnings = append(warnings, "list_chapter_summaries_failed: "+err.Error())
		}
	}
	if arcStore, ok := s.Store.(store.ArcSummaryStore); ok {
		if arcs, err := arcStore.ListArcSummaries(ctx, sid, "", 0); err == nil {
			counts["arc_summaries"] = len(arcs)
		} else if !errors.Is(err, store.ErrNotFound) {
			warnings = append(warnings, "list_arc_summaries_failed: "+err.Error())
		}
	}
	if sagaStore, ok := s.Store.(store.SagaDigestStore); ok {
		if sagas, err := sagaStore.ListSagaDigests(ctx, sid, 0); err == nil {
			counts["saga_digests"] = len(sagas)
		} else if !errors.Is(err, store.ErrNotFound) {
			warnings = append(warnings, "list_saga_digests_failed: "+err.Error())
		}
	}
	return counts, warnings
}

func adminSessionNormalizePlan(req adminSessionNormalizeRequest, entries []dto.ChatLogRepairEntryRequest, before map[string]any) map[string]any {
	rawTurns := intFromAny(before["raw_turns"], 0)
	memories := intFromAny(before["memories"], 0)
	worldRules := intFromAny(before["world_rules"], 0)
	episodes := intFromAny(before["episode_summaries"], 0)
	return map[string]any{
		"raw_import_candidates":          len(entries),
		"raw_partial_review_candidates":  intFromAny(before["raw_partial_turns"], 0),
		"critic_rescan_max_items":        req.MaxItems,
		"critic_rescan_turn_indices":     uniqueSortedNonNegativeInts(req.TurnIndices),
		"critic_rescan_force_backfills":  false,
		"critic_rescan_resume_existing":  true,
		"world_rule_review_needed":       rawTurns > 0 && worldRules == 0,
		"episode_review_needed":          rawTurns >= normalizedEpisodeInterval(intFromAny(req.ClientMeta["episode_interval_turns"], 0)) && episodes == 0,
		"vector_reindex_max_items":       req.MaxItems,
		"vector_reindex_force":           adminSessionNormalizeForceReindex(req),
		"resume_existing":                adminSessionNormalizeResumeExisting(req),
		"safe_to_repeat":                 true,
		"destructive":                    false,
		"raw_turns_before":               rawTurns,
		"memory_rows_before":             memories,
		"advanced_tools_consolidated":    []string{"active_chat_dry_run", "repair_replay", "admin_rescan", "hierarchy_backfill", "admin_reindex"},
		"character_identity_repair":      "missing_exact_character_names_only",
		"item_identity_repair":           "missing_exact_kg_item_names_only",
		"visible_trim_delete_protection": "enabled",
	}
}

func adminSessionNormalizeConflictTurns(snapshot map[string]any) []int {
	return uniqueSortedInts(intSliceFromAny(snapshot["user_only_turn_preview"]))
}

func intSliceFromAny(v any) []int {
	switch items := v.(type) {
	case []int:
		return append([]int{}, items...)
	case []any:
		out := []int{}
		for _, item := range items {
			if value := intFromAny(item, 0); value > 0 {
				out = append(out, value)
			}
		}
		return out
	default:
		return []int{}
	}
}

func adminSessionNormalizeSkipReason(skipped bool, count int, fallback string) string {
	if skipped {
		return "skip_repair_requested"
	}
	if count == 0 {
		return fallback
	}
	return "not_run"
}

func adminSessionNormalizeStatus(repairResult, rescanResult, identityRepairResult, reindexResult map[string]any, warnings []string) string {
	deferred := false
	rescanPendingRetryOnly := false
	rescanFailedCount := intFromAny(rescanResult["failed"], 0)
	if rescanFailedCount > 0 && intFromAny(rescanResult["queued"], 0) > 0 {
		failedTurns := adminSessionNormalizeMapItems(rescanResult["failed_turns"])
		rescanPendingRetryOnly = len(failedTurns) == rescanFailedCount
		for _, item := range failedTurns {
			if !strings.EqualFold(strings.TrimSpace(stringFromAny(item["state"])), "retryable") {
				rescanPendingRetryOnly = false
				break
			}
		}
		for _, warning := range stringsFromAny(rescanResult["warnings"]) {
			if strings.Contains(strings.ToLower(warning), "reprocessing_enqueue_failed") {
				rescanPendingRetryOnly = false
				break
			}
		}
	}
	for index, result := range []map[string]any{repairResult, rescanResult, identityRepairResult, reindexResult} {
		status := strings.ToLower(strings.TrimSpace(stringFromMap(result, "status")))
		if index == 1 && rescanPendingRetryOnly {
			deferred = true
			continue
		}
		if status == "failed" || status == "error" {
			return "failed"
		}
		if status == "blocked" {
			return "blocked"
		}
		if status == "deferred" {
			deferred = true
		}
		if intFromAny(result["failed"], 0) > 0 || len(sliceFromAny(result["failed_turns"])) > 0 || len(sliceFromAny(result["errors"])) > 0 {
			return "partial_error"
		}
	}
	if deferred {
		return "partial_deferred"
	}
	if len(warnings) > 0 {
		return "partial_warning"
	}
	return "ok"
}

func adminSessionNormalizeMapItems(value any) []map[string]any {
	switch items := value.(type) {
	case []map[string]any:
		return append([]map[string]any{}, items...)
	case []any:
		out := make([]map[string]any, 0, len(items))
		for _, item := range items {
			if mapped, ok := item.(map[string]any); ok {
				out = append(out, mapped)
			}
		}
		return out
	default:
		return []map[string]any{}
	}
}

func adminSessionNormalizeReindexDeferredReasons(rescanResult map[string]any) []string {
	reasons := []string{}
	for label, result := range map[string]map[string]any{
		"rescan": rescanResult,
	} {
		status := strings.ToLower(strings.TrimSpace(stringFromMap(result, "status")))
		switch status {
		case "failed", "error", "blocked", "cancelled", "partial_error", "deferred":
			reasons = append(reasons, label+":"+status)
		}
		if intFromAny(result["failed"], 0) > 0 || len(sliceFromAny(result["failed_turns"])) > 0 {
			reasons = append(reasons, label+":failed_items")
		}
		if intFromAny(result["deferred"], 0) > 0 || intFromAny(result["queued"], 0) > 0 {
			reasons = append(reasons, label+":pending_reprocessing")
		}
	}
	return uniqueStrings(reasons)
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
