package httpapi

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// buildPrepareTurnPreprocessingNotes writes what the analysing models said about
// the memories that were delivered, as text beside them. The notes are for this
// request only: they are not memories and do not count towards their budgets.
func buildPrepareTurnPreprocessingNotes(selection *multiAgentSelection, plan map[string]any, lore *prepareTurnLorebookReferenceResult) map[string]any {
	if selection == nil {
		return nil
	}
	delivered, notSelected := preprocessingDelivery(plan)
	for _, ref := range lore.deliveredSourceRefs() {
		delivered[ref] = map[string]any{"source_refs": []string{ref}, "source_table": "lorebook_reference", "visibility": "reference_only"}
	}
	if selection.JevReview != nil {
		for i := range selection.JevReview.Items {
			item := &selection.JevReview.Items[i]
			item.DeliveryStatus, item.DeliveryReason = "not_delivered", "not_in_final_selection"
			if _, ok := delivered[item.ID]; ok {
				item.DeliveryStatus, item.DeliveryReason = "delivered", "selected_by_go"
			} else if reason, ok := notSelected[item.ID]; ok {
				item.DeliveryReason = reason
			}
		}
	}

	notes := newPreprocessingNotes(multiAgentSelectionReferences(selection))
	for _, role := range selection.Roles {
		notes.startRole(role.Role)
		explained := map[string]bool{}
		explain := func(id, reason string, round int) {
			if source, ok := delivered[id]; ok && !explained[id] {
				explained[id] = true
				notes.explain(id, reason, round, source)
			}
		}
		for _, ids := range [][]string{role.Selection.SelectedIDs, role.Selection.SelectedSummaryIDs} {
			for _, id := range ids {
				explain(id, role.Selection.Reasons[id], role.SelectionRound)
			}
		}
		if call := selection.lorebookCall; call != nil && role.Role == "world_state" {
			for _, id := range *call.Result.SelectedLorebookRefs {
				explain(id, extractionFirstNonEmpty(role.Selection.Reasons[id], call.Result.Reasons[id]), call.Round)
			}
		}
		if len(role.Selection.Unresolved) > 0 {
			scopes := analysedKnowledgeScopes(role)
			for _, text := range role.Selection.Unresolved {
				notes.leaveOpen(text, role.SelectionRound, scopes)
			}
		}
	}
	text := notes.text(selection.JevReview != nil)
	return map[string]any{
		"contract_version": "memory_preprocessing_notes.v1", "authority": "ai_interpretation",
		"items": notes.items, "source_refs": notes.sourceRefs, "source_catalog": notes.scopes,
		"final_text": text, "used_chars": utf8.RuneCountInString(text), "count": len(notes.items),
	}
}

// preprocessingDelivery returns the memories and turn summaries of the plan
// that were delivered, and the plan's reason for every one of them.
func preprocessingDelivery(plan map[string]any) (delivered map[string]map[string]any, reasons map[string]string) {
	delivered, reasons = map[string]map[string]any{}, map[string]string{}
	for _, group := range []struct{ rows, id string }{{"priority_items", "canonical_fact_id"}, {"turn_summary_items", "summary_id"}} {
		for _, raw := range outputFidelityLineageSlice(plan[group.rows]) {
			row := mapFromAny(raw)
			if extractionStringFromAny(row["selection_status"]) == "selected" {
				delivered[extractionStringFromAny(row[group.id])] = row
			}
			reasons[extractionFirstNonEmpty(stringFromMap(row, "canonical_fact_id"), stringFromMap(row, "summary_id"))] = stringFromMap(row, "selection_reason")
		}
	}
	return delivered, reasons
}

// analysedKnowledgeScopes returns who may know the memories that the role's
// accepted analysis read. Uncertainty belongs to that analysis, including its
// assigned character scopes; transport errors and search diagnostics stay in
// the trace.
func analysedKnowledgeScopes(role multiAgentRoleResult) []map[string]any {
	scopes, seen := []map[string]any{}, map[string]bool{}
	for _, call := range role.Calls {
		if call.Round != role.SelectionRound {
			continue
		}
		for _, input := range []string{"candidates", "turn_summaries"} {
			for _, raw := range outputFidelityLineageSlice(call.Input[input]) {
				scope := publisherModelSupportItem(mapFromAny(raw), []string{"visibility", "perspective_owner", "allowed_viewers", "knowledge_boundaries"})
				key, _ := json.Marshal(scope)
				if !seen[string(key)] {
					seen[string(key)] = true
					scopes = append(scopes, scope)
				}
			}
		}
	}
	return scopes
}

// preprocessingNotes collects the notes. Every item is complete by itself; in
// the joined lines, neighbours share what they have in common.
type preprocessingNotes struct {
	evidenceRefs map[string]string // short names of the memories, by id
	items        []map[string]any
	sourceRefs   []string
	scopes       map[string]any    // the source and knowledge scopes, by the name P1, P2, …
	scopeNames   map[string]string // the names, by the scope as JSON
	lines        []string

	role    string
	heading string
	// openScope is the line that the open questions below it share.
	openScope string
	// The latest explanation, its line, and the memories it explains.
	reason     string
	reasonLine int
	reasonRefs []string
}

func newPreprocessingNotes(evidenceRefs map[string]string) *preprocessingNotes {
	return &preprocessingNotes{
		evidenceRefs: evidenceRefs, items: []map[string]any{}, sourceRefs: []string{},
		scopes: map[string]any{}, scopeNames: map[string]string{}, reasonLine: -1,
	}
}

func (n *preprocessingNotes) startRole(role string) { n.role = role }

// explain notes why a memory was chosen. Memories next to each other with the
// same explanation share it, and keep all their references.
func (n *preprocessingNotes) explain(id, reason string, round int, source map[string]any) {
	if strings.TrimSpace(reason) == "" {
		return
	}
	ref := n.evidenceRefs[id]
	if ref == "" {
		ref = id
	}
	prefix := ""
	if ref != "" {
		prefix = "[" + ref + "] "
	}
	item, scopeNames := n.item("selection_reason", round, []map[string]any{source})
	line := prefix + "(" + scopeNames + ") Interpretation: " + reason
	item["evidence_id"], item["evidence_ref"], item["final_text"] = id, ref, line

	sameHeading := !n.setHeading(round)
	linked := strings.TrimSpace(prefix) + "(" + scopeNames + ")"
	if sameHeading && reason == n.reason && n.reasonLine == len(n.lines)-1 {
		n.reasonRefs = append(n.reasonRefs, linked)
		n.lines[n.reasonLine] = strings.Join(n.reasonRefs, "; ") + " Interpretation: " + reason
		return
	}
	n.lines = append(n.lines, line)
	n.reason, n.reasonLine, n.reasonRefs = reason, len(n.lines)-1, []string{linked}
}

// leaveOpen notes a question the analysis could not answer. Questions next to
// each other share the scopes the analysis read.
func (n *preprocessingNotes) leaveOpen(question string, round int, scopes []map[string]any) {
	if strings.TrimSpace(question) == "" {
		return
	}
	item, scopeNames := n.item("unresolved", round, scopes)
	item["evidence_id"], item["evidence_ref"] = "", ""
	item["final_text"] = "(" + scopeNames + ") Remaining uncertainty: " + question

	n.setHeading(round)
	if scope := "Remaining uncertainty (" + scopeNames + "):"; scope != n.openScope {
		n.openScope = scope
		n.lines = append(n.lines, scope)
	}
	n.lines = append(n.lines, "- "+question)
}

// item adds a note about the sources, and returns it with the names of their
// scopes.
func (n *preprocessingNotes) item(kind string, round int, sources []map[string]any) (map[string]any, string) {
	scopes, names, refs := []map[string]any{}, []string{}, []string{}
	for _, source := range sources {
		scope := publisherModelSupportItem(source, []string{"source_table", "source_turn", "visibility", "perspective_owner", "allowed_viewers", "knowledge_boundaries"})
		sourceRefs := stringsFromAny(source["source_refs"])
		if ref := extractionStringFromAny(source["source_ref"]); ref != "" {
			sourceRefs = appendUniqueStringValues(sourceRefs, ref)
		}
		scope["source_refs"] = sourceRefs
		scopes = append(scopes, scope)
		names = append(names, n.scopeName(scope))
		refs = appendUniqueStringValues(refs, sourceRefs...)
	}
	n.sourceRefs = appendUniqueStringValues(n.sourceRefs, refs...)
	item := map[string]any{"role": n.role, "round": round, "kind": kind, "authority": "ai_interpretation", "source_refs": refs, "source_scopes": scopes, "scope_refs": names}
	n.items = append(n.items, item)
	return item, strings.Join(names, ", ")
}

func (n *preprocessingNotes) scopeName(scope map[string]any) string {
	key, _ := json.Marshal(scope)
	name := n.scopeNames[string(key)]
	if name == "" {
		name = fmt.Sprintf("P%d", len(n.scopes)+1)
		n.scopeNames[string(key)], n.scopes[name] = name, scope
	}
	return name
}

// setHeading starts the notes of a role's round, and reports whether that was
// needed.
func (n *preprocessingNotes) setHeading(round int) bool {
	heading := fmt.Sprintf("[%s · round %d]", multiAgentRoleNames[n.role], round)
	if heading == n.heading {
		return false
	}
	n.heading, n.openScope = heading, ""
	n.lines = append(n.lines, heading)
	return true
}

func (n *preprocessingNotes) text(reviewed bool) string {
	if len(n.lines) == 0 {
		return ""
	}
	catalog := make([]string, 0, len(n.scopes))
	for i := range len(n.scopes) {
		name := fmt.Sprintf("P%d", i+1)
		catalog = append(catalog, name+" — "+knowledgeScopeText(mapFromAny(n.scopes[name])))
	}
	reviewGuidance := ""
	if reviewed {
		reviewGuidance = " Jev labels qualify editor interpretations, not stored facts. Follow original evidence and linked current state over a contradicted interpretation; unknown is not false. Historical facts remain past. Private/model information does not establish character awareness."
	}
	return "[Preprocessing Specialist Notes]\nThese are attributed AI interpretations beside the original evidence. F/S refs identify individual memories; L refs identify lorebook sources. P refs identify source turns and knowledge scope below. " + multiAgentKnowledgeScopeReading + " Uncertainty groups share scope-only P rows without an event turn; these are not missing memory bodies. The user directs the story, including revisions." + reviewGuidance + "\nKnowledge scopes:\n" + strings.Join(catalog, "\n") + "\n\n" + strings.Join(n.lines, "\n")
}

// knowledgeScopeText says from which turn a memory is and who may know it.
func knowledgeScopeText(scope map[string]any) string {
	fields := []string{}
	for _, field := range []struct{ key, label string }{{"source_turn", "turn"}, {"visibility", "visibility"}, {"perspective_owner", "owner"}, {"allowed_viewers", "viewers"}, {"knowledge_boundaries", "fact boundaries"}} {
		value, exists := scope[field.key]
		if !exists ||
			field.key == "perspective_owner" && strings.TrimSpace(extractionStringFromAny(value)) == "" ||
			field.key == "allowed_viewers" && len(stringsFromAny(value)) == 0 {
			continue
		}
		fields = append(fields, field.label+": "+prepareTurnMemoryDisplayFields(value))
	}
	return strings.Join(fields, "; ")
}
