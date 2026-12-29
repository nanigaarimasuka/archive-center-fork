package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// multiAgentModelInput writes the input of a helper model as compact JSON:
// what many rows share is named once, and long ids are replaced by short refs.
func multiAgentModelInput(input map[string]any, round int) string {
	packed := maps.Clone(input)
	if packed == nil {
		packed = map[string]any{}
	}
	delete(packed, "recent_conversation_reading")
	packed["recent_conversation"], packed["recent_context_status"] = multiAgentRecentContext(input, round)
	rows := multiAgentRowPacker{sources: map[string]any{}, sourceKeys: map[string]string{}, scopes: map[string]any{}, scopeKeys: map[string]string{}, refs: map[string]string{}}
	for _, key := range []string{"candidates", "turn_summaries", "lorebook_candidates", "related_evidence", "search_evidence"} {
		if list, present := input[key]; present {
			packed[key] = rows.packRows(list)
		}
	}
	if previous, ok := input["previous_result"]; ok {
		packed["previous_result"] = rows.packPreviousResult(previous)
	}
	if len(rows.sources) > 0 {
		packed["source_catalog"], packed["source_scopes"] = rows.sources, rows.scopes
	}
	packed["reference_format"] = multiAgentReferenceFormat(input, len(rows.sources) > 0, rows.linkedState)
	packed["analysis_round"] = round
	return writeMultiAgentPacket(packed)
}

// multiAgentRecentContext returns the recent conversation in passages, and a
// status that says which part of it is there. The second round gets only the
// passages the first one chose.
func multiAgentRecentContext(input map[string]any, round int) ([]map[string]any, string) {
	reading := input["recent_conversation"]
	if projected, ok := input["recent_conversation_reading"]; ok {
		reading = projected
	}
	recent := multiAgentRecentPassages(reading)
	summarized := slices.ContainsFunc(recent, func(turn map[string]any) bool {
		return extractionStringFromAny(turn["Source"]) == "recent_conversation_stored_summary"
	})
	status := "full_recent_conversations"
	if summarized {
		status = "recent_summaries_with_latest_original"
	}
	if input["recent_context_policy"] == "full_configured" {
		return recent, "full_configured_recent_context"
	}
	if round != 2 {
		return recent, status
	}
	var previous multiAgentRecommendation
	b, _ := json.Marshal(input["previous_result"])
	_ = json.Unmarshal(b, &previous)
	switch {
	case previous.RecentContextRefs != nil:
		if !keepChosenPassages(recent, *previous.RecentContextRefs) {
			return recent, "full_recent_unresolved_context_reference"
		}
		return recent, "first_round_selected_verbatim_passages"
	case summarized:
		return recent, "recent_summary_context_unassessed"
	default:
		return recent, "full_recent_context_unassessed"
	}
}

// keepChosenPassages drops the other passages. If one of the refs is unknown
// it drops nothing and returns false.
func keepChosenPassages(recent []map[string]any, refs []string) bool {
	known, chosen := map[string]bool{}, map[string]bool{}
	for _, turn := range recent {
		for _, passage := range turn["Text"].([]map[string]any) {
			known[passage["ref"].(string)] = true
		}
	}
	for _, ref := range refs {
		if !known[ref] {
			return false
		}
		chosen[ref] = true
	}
	for _, turn := range recent {
		passages := []map[string]any{}
		for _, passage := range turn["Text"].([]map[string]any) {
			if chosen[passage["ref"].(string)] {
				passages = append(passages, passage)
			}
		}
		turn["Text"] = passages
	}
	return true
}

// multiAgentRowPacker replaces where a row comes from and who may know it by
// the name of an entry in a catalog.
type multiAgentRowPacker struct {
	sources, scopes       map[string]any    // the catalogs, by name
	sourceKeys, scopeKeys map[string]string // their names, by content
	refs                  map[string]string // short refs by canonical id
	linkedState           bool              // some row has linked state
}

func (p *multiAgentRowPacker) packRows(list any) []map[string]any {
	items := []map[string]any{}
	for _, raw := range outputFidelityLineageSlice(list) {
		items = append(items, p.packRow(mapFromAny(raw)))
	}
	return items
}

func (p *multiAgentRowPacker) packRow(row map[string]any) map[string]any {
	item, source := map[string]any{}, map[string]any{}
	for field, value := range row {
		if short := multiAgentSourceFields[field]; short != "" {
			source[short] = value
		} else if field != "id" {
			item[field] = value
		}
	}
	if reading, ok := item["original_reading"]; ok {
		item["text"] = reading
		delete(item, "original_reading")
		p.linkedState = true
	}
	if id, ref := extractionStringFromAny(row["id"]), extractionStringFromAny(row["ref"]); id != "" && ref != "" {
		p.refs[id] = ref
	}
	if len(source) > 0 {
		item["source"] = p.sourceName(source)
	}
	return item
}

// multiAgentSourceFields are the short names of the fields about a row's source.
var multiAgentSourceFields = map[string]string{
	"source_ref":           "r",
	"source_table":         "t",
	"source_turn":          "n",
	"visibility":           "v",
	"perspective_owner":    "o",
	"allowed_viewers":      "a",
	"knowledge_boundaries": "b",
}

// sourceName returns the catalog name of a source, and adds it if it is new.
func (p *multiAgentRowPacker) sourceName(source map[string]any) string {
	return catalogName("P", source, p.sources, p.sourceKeys, func() {
		// Row identity/time vary; table and disclosure scope often repeat
		// hundreds of times. Factor those values without merging rows.
		scope := map[string]any{}
		for _, field := range []string{"t", "v", "o", "a", "b"} {
			if value, exists := source[field]; exists {
				scope[field] = value
				delete(source, field)
			}
		}
		if len(scope) > 0 {
			source["g"] = catalogName("G", scope, p.scopes, p.scopeKeys, nil)
		}
	})
}

// catalogName names entries by their content. A new one is numbered and, after
// beforeAdding, put in the catalog.
func catalogName(prefix string, entry, catalog map[string]any, names map[string]string, beforeAdding func()) string {
	b, _ := json.Marshal(entry)
	key := string(b)
	if name := names[key]; name != "" {
		return name
	}
	if beforeAdding != nil {
		beforeAdding()
	}
	name := fmt.Sprintf("%s%d", prefix, len(catalog)+1)
	names[key], catalog[name] = name, entry
	return name
}

// packPreviousResult keeps one reference vocabulary when the first result is
// reviewed. The trace and all selection owners still retain the resolved
// canonical identifiers.
func (p *multiAgentRowPacker) packPreviousResult(previous any) map[string]any {
	var result multiAgentRecommendation
	b, _ := json.Marshal(previous)
	_ = json.Unmarshal(b, &result)
	shorten := func(ids []string) {
		for i, id := range ids {
			if ref := p.refs[id]; ref != "" {
				ids[i] = ref
			}
		}
	}
	shorten(result.SelectedIDs)
	shorten(result.SelectedSummaryIDs)
	if result.SelectedLorebookRefs != nil {
		shorten(*result.SelectedLorebookRefs)
	}
	for i := range result.RelatedRequests {
		shorten(result.RelatedRequests[i].Refs)
	}
	// The model reviews exact evidence, prior choices and open questions.
	// Full first-round prose remains in call.Input/Result for inspection.
	result.Reasons = nil
	b, _ = json.Marshal(result)
	var packed map[string]any
	_ = json.Unmarshal(b, &packed)
	delete(packed, "reasons")
	return packed
}

// multiAgentReferenceFormat explains the packet to the model.
func multiAgentReferenceFormat(input map[string]any, hasSources, hasLinkedState bool) map[string]any {
	format := map[string]any{}
	maps.Copy(format, mapFromAny(input["reference_format"]))
	if hasSources {
		format["source_catalog"] = "source names a P row: r=source_ref, n=source_turn, g=G entry in source_scopes. G fields: t=source_table, v=visibility, o=perspective_owner, a=allowed_viewers. Read the row and its scope together. F/S/L refs identify exact original evidence. " + multiAgentKnowledgeScopeReading
	}
	format["canonical_ids"] = "Return the supplied F/S/L refs; Go retains their exact canonical IDs."
	if hasLinkedState {
		format["linked_state"] = "Read each candidate's text together with its linked_state, resolving shared_record entries. Linked state is a separately dated stored observation, not proof that it remains true now. Its source turn belongs to that state, not to the candidate's original event. Prefer later explicit evidence for the same attribute; do not rewrite history."
	}
	if input["recent_context_policy"] == "full_configured" {
		format["recent_conversation"] = "Complete configured recent conversations, newest first, with original user and assistant text in both rounds. C refs retain the same passages; source turns are not story time. current_input is separate."
		format["recent_context_refs"] = "C refs highlight supporting passages. They do not restrict the full configured context supplied to the second LLM review."
	} else {
		format["recent_conversation"] = "Configured recent completed conversations, newest first. The latest conversation and user directions remain original. Older assistant text can use a stored public summary, labeled by Source and summary_sources; a summary is a condensed account. Text contains ordered C passages copied from this reading context. C refs are context, separate from selectable F/S/L memories, and keep their positions in both rounds."
		format["recent_context_refs"] = "C refs select verbatim recent passages for this role's supplemental review, independently from final memory selection."
	}
	format["reuse_previous_reasons"] = "true retains prior explanations for still-selected refs; new/changed reasons override. Final F/S/L lists remain complete."
	return format
}

// multiAgentReadingOrder is the order in which the model reads the fields; a
// map would put the candidates before current_input. Others follow by name.
var multiAgentReadingOrder = []string{"current_input", "recent_conversation", "role", "selectable_refs", "public_handoff_refs", "reference_format", "scope", "analysis_round", "budgets", "previous_result", "related_evidence", "search_results", "source_scopes", "source_catalog", "candidates", "turn_summaries", "lorebook_candidates", "search_evidence"}

func writeMultiAgentPacket(packed map[string]any) string {
	order := slices.Clone(multiAgentReadingOrder)
	for _, key := range slices.Sorted(maps.Keys(packed)) {
		if !slices.Contains(multiAgentReadingOrder, key) {
			order = append(order, key)
		}
	}
	var out bytes.Buffer
	out.WriteByte('{')
	for _, key := range order {
		value, ok := packed[key]
		if !ok {
			continue
		}
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		name, _ := json.Marshal(key)
		out.Write(name)
		out.WriteByte(':')
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(false)
		_ = encoder.Encode(value)
		out.Write(bytes.TrimSpace(encoded.Bytes()))
	}
	out.WriteByte('}')
	return out.String()
}
