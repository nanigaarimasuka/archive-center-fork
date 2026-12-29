package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/parallel"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// Find and replace over stored memory. The plugin applies the same pattern it
// used on the RisuAI chat to the text listed here, so a renamed name or a
// fixed spelling reads the same in the chat and in every memory. Nothing is
// derived again by a model: the changed rows are written as they are, each
// turn whose stored critic result changed is replayed from it, and the
// changed vectors are embedded again.

const memoryTextReplaceContract = "memory_text_replace.v1"

// memoryTextSkippedKeys are JSON keys whose values identify rather than
// describe: changing one would split records it joins.
var memoryTextSkippedKeys = map[string]bool{
	"id": true, "status": true, "transition": true, "state_slot": true, "claim_scope": true,
	"perspective_owner": true, "owner": true, "owner_entity_name": true, "name": true, "aliases": true,
	"character_name": true, "subject": true, "kind": true, "type": true, "role": true, "scope": true,
	"category": true, "visibility": true, "language": true, "mode": true, "truth_scope": true,
	"epistemic_mode": true, "memory_kind": true, "memory_subtype": true, "source": true,
	"source_fields": true, "hook_type": true, "gender": true, "species": true, "unit": true,
	"target_kind": true, "anchor": true, "calendar": true,
}

func memoryTextKeySkipped(key string) bool {
	if memoryTextSkippedKeys[key] {
		return true
	}
	for _, suffix := range []string{"_id", "_ids", "_key", "_keys", "_hash", "_ref", "_refs", "_version"} {
		if strings.HasSuffix(key, suffix) {
			return true
		}
	}
	return false
}

type memoryTextField struct {
	Ref    string `json:"ref"`
	Kind   string `json:"kind"`
	Table  string `json:"table"`
	ID     int64  `json:"id"`
	Turn   int    `json:"turn"`
	Column string `json:"column"`
	Path   string `json:"path,omitempty"`
	Text   string `json:"text"`
}

func memoryTextRef(table string, id int64, column, path string) string {
	return table + "|" + strconv.FormatInt(id, 10) + "|" + column + "|" + path
}

func parseMemoryTextRef(ref string) (table string, id int64, column, path string, ok bool) {
	parts := strings.SplitN(ref, "|", 4)
	if len(parts) != 4 {
		return "", 0, "", "", false
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || id <= 0 {
		return "", 0, "", "", false
	}
	return parts[0], id, parts[2], parts[3], true
}

func memoryTextPointerToken(token string) string {
	return strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
}

// walkMemoryText calls emit for every string value under value that a
// replace may change, with its JSON pointer.
func walkMemoryText(value any, path string, emit func(path, text string)) {
	switch v := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if memoryTextKeySkipped(key) {
				continue
			}
			walkMemoryText(v[key], path+"/"+memoryTextPointerToken(key), emit)
		}
	case []any:
		for i, item := range v {
			walkMemoryText(item, path+"/"+strconv.Itoa(i), emit)
		}
	case string:
		if strings.TrimSpace(v) != "" {
			emit(path, v)
		}
	}
}

// setMemoryText replaces the string at pointer when it still reads before.
func setMemoryText(root any, pointer, before, after string) bool {
	tokens := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	current := root
	for i, raw := range tokens {
		token := strings.ReplaceAll(strings.ReplaceAll(raw, "~1", "/"), "~0", "~")
		last := i == len(tokens)-1
		switch node := current.(type) {
		case map[string]any:
			if memoryTextKeySkipped(token) {
				return false
			}
			if last {
				if text, ok := node[token].(string); ok && text == before {
					node[token] = after
					return true
				}
				return false
			}
			current = node[token]
		case []any:
			index, err := strconv.Atoi(token)
			if err != nil || index < 0 || index >= len(node) {
				return false
			}
			if last {
				if text, ok := node[index].(string); ok && text == before {
					node[index] = after
					return true
				}
				return false
			}
			current = node[index]
		default:
			return false
		}
	}
	return false
}

// memoryTextSearch is the literal text a listing is limited to; empty Needle
// lists every field.
type memoryTextSearch struct {
	Needle        string
	CaseSensitive bool
}

func newMemoryTextSearch(needle string, caseSensitive bool) memoryTextSearch {
	if !caseSensitive {
		needle = strings.ToLower(needle)
	}
	return memoryTextSearch{Needle: needle, CaseSensitive: caseSensitive}
}

func (m memoryTextSearch) matches(text string) bool {
	if m.Needle == "" {
		return true
	}
	if !m.CaseSensitive {
		text = strings.ToLower(text)
	}
	return strings.Contains(text, m.Needle)
}

// mayMatchJSON says whether a string inside raw JSON can match, without
// decoding it: most rows of a long session hold no match, and decoding all of
// them is what made the listing slow. Text that JSON writes with an escape
// reads differently in raw, so then the answer is always yes.
func (m memoryTextSearch) mayMatchJSON(raw string) bool {
	if m.Needle == "" || strings.ContainsRune(raw, '\\') {
		return true
	}
	return m.matches(raw)
}

// memoryTextRowFields lists the fields of one row that match search.
func memoryTextRowFields(table store.MemoryTextTable, row store.MemoryTextRow, search memoryTextSearch) []memoryTextField {
	out := []memoryTextField{}
	for _, column := range table.Columns {
		raw := row.Values[column.Name]
		add := func(path, text string) {
			if strings.TrimSpace(text) != "" && search.matches(text) {
				out = append(out, memoryTextField{
					Ref: memoryTextRef(row.Table, row.ID, column.Name, path), Kind: table.Kind, Table: row.Table,
					ID: row.ID, Turn: row.Turn, Column: column.Name, Path: path, Text: text,
				})
			}
		}
		if !column.JSON {
			add("", raw)
			continue
		}
		if !search.mayMatchJSON(raw) {
			continue
		}
		var decoded any
		if err := json.Unmarshal([]byte(raw), &decoded); err == nil {
			walkMemoryText(decoded, "", add)
		}
	}
	return out
}

// The rows are read in groups, several groups at once: a long session's text
// is mostly not in the database's memory, and waiting for the disk one row
// after another took most of the time.
const (
	memoryTextRowsPerGroup = 100
	memoryTextGroupWorkers = 8
)

// memoryTextGroup is some rows of one catalog table.
type memoryTextGroup struct {
	table store.MemoryTextTable
	ids   []int64
}

func appendMemoryTextGroups(groups []memoryTextGroup, table store.MemoryTextTable, ids []int64) []memoryTextGroup {
	for part := range slices.Chunk(ids, memoryTextRowsPerGroup) {
		groups = append(groups, memoryTextGroup{table: table, ids: part})
	}
	return groups
}

// eachMemoryTextGroup runs work for every group, a few at a time, and returns
// when all are done. Work gets the group's index to store its result under.
func eachMemoryTextGroup(groups []memoryTextGroup, work func(index int, group memoryTextGroup)) {
	var next atomic.Int64
	var wg parallel.Group
	for range min(memoryTextGroupWorkers, len(groups)) {
		wg.Go(func() {
			for index := int(next.Add(1)) - 1; index < len(groups); index = int(next.Add(1)) - 1 {
				work(index, groups[index])
			}
		})
	}
	wg.Wait()
}

// listMemoryTextFields lists the matching fields of every catalog table, in
// catalog and row order.
func listMemoryTextFields(ctx context.Context, reader store.MemoryTextStore, sid string, search memoryTextSearch) ([]memoryTextField, error) {
	groups := []memoryTextGroup{}
	for _, table := range store.MemoryTextTables {
		ids, err := reader.MemoryTextRowIDs(ctx, sid, table)
		if err != nil {
			return nil, err
		}
		groups = appendMemoryTextGroups(groups, table, ids)
	}
	found, errs := make([][]memoryTextField, len(groups)), make([]error, len(groups))
	eachMemoryTextGroup(groups, func(index int, group memoryTextGroup) {
		errs[index] = reader.VisitMemoryTextRows(ctx, sid, group.table, group.ids, func(row store.MemoryTextRow) {
			found[index] = append(found[index], memoryTextRowFields(group.table, row, search)...)
		})
	})
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	out := []memoryTextField{}
	for _, fields := range found {
		out = append(out, fields...)
	}
	return out, nil
}

type memoryTextFieldsRequest struct {
	ChatSessionID string `json:"chat_session_id"`
	// Contains keeps only text with this literal (a plain search); empty
	// keeps every field (a regular expression is matched by the plugin).
	Contains      string `json:"contains,omitempty"`
	CaseSensitive bool   `json:"case_sensitive,omitempty"`
}

func (s *Server) handleMemoryTextFields(w http.ResponseWriter, r *http.Request) {
	var req memoryTextFieldsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeBadRequest(w, err.Error())
		return
	}
	sid := strings.TrimSpace(req.ChatSessionID)
	if sid == "" {
		writeBadRequest(w, "chat_session_id is required")
		return
	}
	reader, ok := s.Store.(store.MemoryTextStore)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "detail": "memory_text_store_unavailable"})
		return
	}
	fields, err := listMemoryTextFields(r.Context(), reader, sid, newMemoryTextSearch(req.Contains, req.CaseSensitive))
	if err != nil {
		writeInternalError(w, err.Error())
		return
	}
	characters := []map[string]any{}
	if catalog, err := s.characterIdentityCatalogForSession(r.Context(), sid); err == nil {
		for id, identity := range catalog.Identities {
			characters = append(characters, map[string]any{"stable_entity_id": id, "label": identity.CanonicalLabel})
		}
		sort.Slice(characters, func(i, j int) bool {
			a, b := characters[i], characters[j]
			if a["label"] != b["label"] {
				return a["label"].(string) < b["label"].(string)
			}
			return a["stable_entity_id"].(string) < b["stable_entity_id"].(string)
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "chat_session_id": sid, "fields": fields, "characters": characters})
}

type memoryTextChange struct {
	Ref    string `json:"ref"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type memoryTextRename struct {
	StableEntityID string `json:"stable_entity_id"`
	To             string `json:"to"`
}

type memoryTextApplyRequest struct {
	ChatSessionID string             `json:"chat_session_id"`
	Changes       []memoryTextChange `json:"changes"`
	Renames       []memoryTextRename `json:"renames"`
}

type memoryTextRowKey struct {
	table string
	id    int64
}

func (s *Server) handleMemoryTextApply(w http.ResponseWriter, r *http.Request) {
	if !s.usesShadowWriteStore() {
		writeShadowGuard(w, "POST /admin/memory-text/apply")
		return
	}
	var req memoryTextApplyRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&req); err != nil {
		writeBadRequest(w, err.Error())
		return
	}
	sid := strings.TrimSpace(req.ChatSessionID)
	if sid == "" {
		writeBadRequest(w, "chat_session_id is required")
		return
	}
	textStore, ok := s.Store.(store.MemoryTextStore)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "detail": "memory_text_store_unavailable"})
		return
	}
	result, changed := s.applyMemoryTextChanges(r.Context(), sid, textStore, req.Changes)
	result["renames"] = s.applyMemoryTextRenames(r.Context(), sid, req.Renames)
	result["vector_refresh"] = s.refreshMemoryTextVectors(r.Context(), sid, changed)
	s.saveAuditLogBestEffort(r.Context(), &store.AuditLog{
		ChatSessionID: sid, EventType: "memory_text_replace", TargetType: "memory_text",
		Summary:     fmt.Sprintf("replaced text in %d fields", intFromAny(result["applied"], 0)),
		DetailsJSON: mustCompactJSON(map[string]any{"applied": result["applied"], "stale": result["stale"], "renames": result["renames"]}),
		Source:      s.storeWriteSource(),
	})
	result["status"] = "ok"
	if len(result["stale"].([]string)) > 0 || len(result["failed"].([]map[string]any)) > 0 {
		result["status"] = "partial_error"
	}
	result["chat_session_id"] = sid
	writeJSON(w, http.StatusOK, result)
}

// memoryTextChanged is what an apply wrote to, as far as vectors depend on it.
type memoryTextChanged struct {
	// turns have a changed row; memoryTurns have one that their memory's
	// search text is built from.
	turns, memoryTurns map[int]bool
	// rows holds the changed row ids by table kind.
	rows map[string]map[int64]bool
}

// memoryTextOutcome is what became of some changes.
type memoryTextOutcome struct {
	applied       int
	stale         []string
	failed        []map[string]any
	turns         []int
	changedRowIDs []int64
}

func (o *memoryTextOutcome) fail(refs []string, err error) {
	for _, ref := range refs {
		o.failed = append(o.failed, map[string]any{"ref": ref, "detail": err.Error()})
	}
}

// applyMemoryTextChanges writes the changes row by row. A row is written only
// while every changed column still holds what the plugin read; otherwise its
// changes are reported stale. The changed turns and world rules come back for
// the vector refresh.
func (s *Server) applyMemoryTextChanges(ctx context.Context, sid string, textStore store.MemoryTextStore, changes []memoryTextChange) (map[string]any, memoryTextChanged) {
	byRow := map[memoryTextRowKey][]memoryTextChange{}
	idsByTable := map[string][]int64{}
	stale := []string{}
	for _, change := range changes {
		table, id, _, _, ok := parseMemoryTextRef(change.Ref)
		if _, known := store.MemoryTextTableByName(table); !ok || !known || change.Before == change.After {
			stale = append(stale, change.Ref)
			continue
		}
		key := memoryTextRowKey{table, id}
		if _, seen := byRow[key]; !seen {
			idsByTable[table] = append(idsByTable[table], id)
		}
		byRow[key] = append(byRow[key], change)
	}
	groups := []memoryTextGroup{}
	for _, table := range store.MemoryTextTables {
		groups = appendMemoryTextGroups(groups, table, idsByTable[table.Table])
	}
	outcomes := make([]memoryTextOutcome, len(groups))
	eachMemoryTextGroup(groups, func(index int, group memoryTextGroup) {
		outcomes[index] = applyMemoryTextGroup(ctx, sid, textStore, group, byRow)
	})
	applied, failed := 0, []map[string]any{}
	changed := memoryTextChanged{turns: map[int]bool{}, memoryTurns: map[int]bool{}, rows: map[string]map[int64]bool{}}
	for index, outcome := range outcomes {
		applied += outcome.applied
		stale = append(stale, outcome.stale...)
		failed = append(failed, outcome.failed...)
		kind := groups[index].table.Kind
		for _, turn := range outcome.turns {
			switch kind {
			case "source", "memories":
				changed.turns[turn], changed.memoryTurns[turn] = true, true
			case "evidence", "precise":
				changed.turns[turn] = true
			}
		}
		if changed.rows[kind] == nil {
			changed.rows[kind] = map[int64]bool{}
		}
		for _, id := range outcome.changedRowIDs {
			changed.rows[kind][id] = true
		}
	}
	return map[string]any{
		"applied": applied, "stale": stale, "failed": failed,
		"changed_turns": sortedIntKeys(changed.turns), "changed_world_rules": sortedInt64Keys(changed.rows["world"]),
	}, changed
}

// applyMemoryTextGroup reads the rows of one group as they are now, changes
// their text and writes them back together.
func applyMemoryTextGroup(ctx context.Context, sid string, textStore store.MemoryTextStore, group memoryTextGroup, byRow map[memoryTextRowKey][]memoryTextChange) memoryTextOutcome {
	out := memoryTextOutcome{}
	updates, updateRefs, updateTurns := []store.MemoryTextUpdate{}, [][]string{}, []int{}
	found := map[int64]bool{}
	readErr := textStore.VisitMemoryTextRows(ctx, sid, group.table, group.ids, func(row store.MemoryTextRow) {
		found[row.ID] = true
		update, refs, stale := changedMemoryTextRow(group.table, row, byRow[memoryTextRowKey{row.Table, row.ID}])
		out.stale = append(out.stale, stale...)
		if len(update.After) > 0 {
			updates, updateRefs, updateTurns = append(updates, update), append(updateRefs, refs), append(updateTurns, row.Turn)
		}
	})
	for _, id := range group.ids {
		if found[id] {
			continue
		}
		refs := []string{}
		for _, change := range byRow[memoryTextRowKey{group.table.Table, id}] {
			refs = append(refs, change.Ref)
		}
		if readErr != nil {
			out.fail(refs, readErr)
		} else {
			out.stale = append(out.stale, refs...)
		}
	}
	for i, result := range textStore.UpdateMemoryTextRows(ctx, sid, updates) {
		switch {
		case result.Err != nil:
			out.fail(updateRefs[i], result.Err)
		case !result.Written:
			out.stale = append(out.stale, updateRefs[i]...)
		default:
			out.applied += len(updateRefs[i])
			out.turns = append(out.turns, updateTurns[i])
			out.changedRowIDs = append(out.changedRowIDs, updates[i].ID)
		}
	}
	return out
}

// changedMemoryTextRow works out the write of one row: the update (After is
// empty when nothing is left to write), the changes it covers, and those whose
// text is no longer what the plugin read.
func changedMemoryTextRow(table store.MemoryTextTable, row store.MemoryTextRow, rowChanges []memoryTextChange) (update store.MemoryTextUpdate, done, stale []string) {
	before, after := map[string]string{}, map[string]string{}
	decoded := map[string]any{}
	for _, change := range rowChanges {
		_, _, column, path, _ := parseMemoryTextRef(change.Ref)
		isJSON := false
		for _, c := range table.Columns {
			if c.Name == column {
				isJSON = c.JSON
			}
		}
		if !isJSON {
			text, written := after[column]
			if !written {
				text = row.Values[column]
			}
			if path != "" || text != change.Before {
				stale = append(stale, change.Ref)
				continue
			}
			before[column], after[column] = row.Values[column], change.After
			done = append(done, change.Ref)
			continue
		}
		if decoded[column] == nil {
			var value any
			if err := json.Unmarshal([]byte(row.Values[column]), &value); err != nil {
				stale = append(stale, change.Ref)
				continue
			}
			decoded[column] = value
		}
		if path == "" || !setMemoryText(decoded[column], path, change.Before, change.After) {
			stale = append(stale, change.Ref)
			continue
		}
		before[column] = row.Values[column]
		done = append(done, change.Ref)
	}
	for column, value := range decoded {
		if _, changed := before[column]; changed {
			after[column] = mustCompactJSON(value)
		}
	}
	if resultJSON, changed := after["derived_result_json"]; changed && table.Table == store.MemoryTextSourceTable {
		// Replay re-encodes the decoded result the same way, so this is the
		// text its hash is checked against.
		after["derived_result_hash"] = memoryAdmissionResultHashFromCanonicalJSON(
			row.Extra["source_revision"], resultJSON, row.Extra["derived_admission_version"],
			row.Extra["derived_extractor_version"], row.Extra["derived_index_version"])
	}
	return store.MemoryTextUpdate{Table: row.Table, ID: row.ID, Before: before, After: after}, done, stale
}

func sortedIntKeys(values map[int]bool) []int {
	out := []int{}
	for value := range values {
		if value > 0 {
			out = append(out, value)
		}
	}
	sort.Ints(out)
	return out
}

func sortedInt64Keys(values map[int64]bool) []int64 {
	out := []int64{}
	for value := range values {
		out = append(out, value)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// applyMemoryTextRenames renames characters whose shown name the replace
// changed. A name another character already has merges into it (the link
// "이름 합치기" makes); a new name becomes the character's label, and is
// added as a name it is found by. Stored rows keep the names they were
// written with: reads show them under the label.
func (s *Server) applyMemoryTextRenames(ctx context.Context, sid string, renames []memoryTextRename) []map[string]any {
	results := []map[string]any{}
	if len(renames) == 0 {
		return results
	}
	catalog, err := s.characterIdentityCatalogForSession(ctx, sid)
	if err != nil {
		for _, rename := range renames {
			results = append(results, map[string]any{"stable_entity_id": rename.StableEntityID, "status": "failed", "detail": err.Error()})
		}
		return results
	}
	linker, canLink := s.Store.(store.EntityIdentityLinkWriter)
	labeler, canLabel := s.Store.(store.EntityIdentityLabelWriter)
	surfacer, canSurface := s.Store.(interface {
		SaveEntityIdentitySurface(context.Context, *store.EntityIdentitySurface) error
	})
	for _, rename := range renames {
		id, to := strings.TrimSpace(rename.StableEntityID), strings.TrimSpace(rename.To)
		identity, exists := catalog.Identities[id]
		result := map[string]any{"stable_entity_id": id, "from": identity.CanonicalLabel, "to": to}
		if !exists || to == "" {
			result["status"], result["detail"] = "failed", "unknown character or empty name"
			results = append(results, result)
			continue
		}
		targetID := ""
		for otherID, other := range catalog.Identities {
			if otherID != id && comparableEntityKey(other.CanonicalLabel) == comparableEntityKey(to) {
				targetID = otherID
				break
			}
		}
		if targetID != "" && s.characterIdentityRoot(ctx, sid, targetID) == s.characterIdentityRoot(ctx, sid, id) {
			result["status"], result["target_entity_id"] = "already_merged", targetID
			results = append(results, result)
			continue
		}
		if targetID != "" {
			targetID = s.characterIdentityRoot(ctx, sid, targetID)
			if !canLink {
				result["status"], result["detail"] = "failed", "entity identity links are not writable"
			} else {
				link := characterIdentityManualLink(sid, id, targetID, store.EntityIdentityLinkStateReviewed)
				if err := linker.SaveEntityIdentityLink(ctx, &link); err != nil {
					result["status"], result["detail"] = "failed", err.Error()
				} else {
					result["status"], result["target_entity_id"] = "merged", targetID
				}
			}
			results = append(results, result)
			continue
		}
		if !canLabel || !canSurface {
			result["status"], result["detail"] = "failed", "entity identities are not writable"
			results = append(results, result)
			continue
		}
		now := time.Now().UTC()
		key := comparableEntityKey(to)
		surfaceKey := entityIdentityIdempotencyKey(memoryTextReplaceContract, id, key)
		surface := store.EntityIdentitySurface{
			SurfaceID: entityIdentityStableID("surface", sid, surfaceKey), StableEntityID: id,
			ChatSessionID: sid, IdentityNamespace: identity.IdentityNamespace, SurfaceKind: "display_name",
			SurfaceText: to, NormalizedSurface: key, Scope: store.EntityIdentitySurfaceScopeCurrent,
			SourceContract: memoryTextReplaceContract, SourceRevision: memoryTextReplaceContract + ":" + id + ":" + key,
			SourceSpanStart: -1, SourceSpanEnd: -1, ReviewState: store.EntityIdentityReviewStateReviewed,
			IdempotencyKey: surfaceKey, CreatedAt: now, UpdatedAt: now,
		}
		if err := surfacer.SaveEntityIdentitySurface(ctx, &surface); err != nil {
			result["status"], result["detail"] = "failed", err.Error()
		} else if err := labeler.SetEntityIdentityLabel(ctx, sid, id, to); err != nil {
			result["status"], result["detail"] = "failed", err.Error()
		} else {
			result["status"] = "renamed"
		}
		results = append(results, result)
	}
	return results
}

// refreshMemoryTextVectors removes the vectors of the text that changed and
// starts a reindex: each changed turn is replayed from its stored result,
// which embeds only what is missing or different, and each changed world rule
// is embedded.
func (s *Server) refreshMemoryTextVectors(ctx context.Context, sid string, changed memoryTextChanged) map[string]any {
	out := map[string]any{"status": "skipped", "turns": len(changed.turns), "world_rules": len(changed.rows["world"])}
	if len(changed.turns) == 0 && len(changed.rows["world"]) == 0 {
		out["reason"] = "nothing_embedded_changed"
		return out
	}
	deleter, ok := s.Vector.(vector.DocumentDeleter)
	if !ok || s.Store == nil {
		out["reason"] = "vector_store_unavailable"
		return out
	}
	// Without an embedder the reindex could not fill what is removed; the old
	// vectors stay until one is configured.
	request := map[string]any{"chat_session_id": sid, "background": true, "client_meta": map[string]any{"source": memoryTextReplaceContract}}
	if !s.completeTurnExtractionConfig(mapFromAny(request["client_meta"])).Embedder.hasConfig() {
		out["reason"] = "embedder_not_configured"
		return out
	}
	ids := []string{}
	if len(changed.memoryTurns) > 0 {
		if memories, err := s.Store.ListMemories(store.WithRowOutline(ctx), sid, 0, 0); err == nil {
			for _, mem := range memories {
				if changed.memoryTurns[mem.TurnIndex] {
					ids = append(ids, memoryVectorDocumentID(sid, mem), rollbackVectorDocumentAlias("memory", sid, mem.ID), rollbackVectorDocumentLegacyAlias("memory", mem.ID))
				}
			}
		}
	}
	for _, kind := range []struct{ rows, document string }{{"evidence", "evidence"}, {"world", "world_rule"}} {
		for id := range changed.rows[kind.rows] {
			ids = append(ids, derivedArtifactVectorDocumentID(kind.document, sid, id), rollbackVectorDocumentAlias(kind.document, sid, id), rollbackVectorDocumentLegacyAlias(kind.document, id))
		}
	}
	if reader, ok := s.Store.(store.GeneralVectorPreciseMemoryReader); ok && len(changed.rows["precise"]) > 0 {
		if units, err := reader.ListGeneralVectorPreciseMemoryUnits(ctx, sid); err == nil {
			for _, unit := range units {
				if changed.rows["precise"][unit.ID] && strings.TrimSpace(unit.UnitID) != "" {
					ids = append(ids, "precise_memory:"+sid+":"+strings.TrimSpace(unit.UnitID))
				}
			}
		}
	}
	kept := uniqueNonEmptyStrings(ids)
	turns := sortedIntKeys(changed.turns)
	if err := deleter.DeleteDocuments(ctx, kept); err != nil {
		out["status"], out["reason"], out["detail"] = "failed", "vector_delete_failed", err.Error()
		return out
	}
	if s.AdminJobs == nil {
		s.AdminJobs = newAdminJobManager()
	}
	job := s.AdminJobs.start("reindex", sid, request, s.withdrawVectorWorkOnCancel(func(jobCtx context.Context, progress adminJobProgressFunc) (map[string]any, error) {
		return s.runAdminReindexJob(withReplayTurns(jobCtx, turns), sid, request, progress)
	}))
	out["status"], out["vectors_removed"], out["job_id"] = "queued", len(kept), job["job_id"]
	return out
}
