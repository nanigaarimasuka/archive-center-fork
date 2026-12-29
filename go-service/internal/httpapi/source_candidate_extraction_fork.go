package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// sourceCandidatePrompt tells the model how to take facts out of sections.
var sourceCandidatePrompt = strings.Join([]string{
	"You extract candidate facts from supplied source sections for an evidence ledger.",
	"The target identity is the supplied work_title and work_type. Ignore sections and candidates that clearly belong to a same-title work in a different medium.",
	"Every candidate must include work_identity_status as matched, ambiguous, or mismatch. Use mismatch for a clearly different work or medium and ambiguous when the evidence cannot decide.",
	"Extract in-world canon only: characters, places, items, factions, world rules, story events, and relations.",
	"Use kind character, location, item, or faction for named in-world entities. Use generic entity only when none of those types applies, and then include entity_type.",
	"For named entities, use canonical_name for the best-supported name and aliases only for names that the supplied evidence explicitly identifies as the same entity.",
	"Analyze the supplied sections as one structured document batch. Preserve heading, list, and table context across adjacent source_refs.",
	"Interpret names from the surrounding source meaning. Link labels, punctuation, Korean particles and citation markers can be surface fragments rather than entity names. Preserve genuinely named short entities such as L and meaningful setting notes attached to the body.",
	"Website advertising, signup or purchase prompts, navigation, reader comments and editorial maintenance notes are external_metadata even inside ordinary prose or lists. Omit this website material from records; if reporting such a candidate, use canon_scope_status external_metadata. In-world notices, quoted dialogue and factual footnotes remain source evidence when they describe the work itself.",
	"Exhaustively enumerate every explicit atomic record; do not select representative examples from rosters, tables, lists, casts, organization charts, timelines, rule lists, or relation lists.",
	"Do not classify authors, illustrators, publishers, release dates, sales, adaptations, genres, product descriptions, or publication metadata as in-world canon.",
	"Every candidate must include canon_scope_status as in_world, ambiguous, or external_metadata.",
	"Write one concise atomic derived fact per candidate. Never copy a whole paragraph into a name, description, or statement.",
	"Return JSON only with records, follow_up_queries, examined_source_refs, and incomplete_source_refs. records must contain entities, world_rules, timeline_events, relations, and facts arrays.",
	"Each entity requires canonical_name, entity_type, and source_ref. entity_type is character, location, item, faction, or other. Description is optional and is never a name.",
	"Each world rule requires statement and source_ref. Each timeline event requires label and source_ref; chronology fields are optional and only evidence-based.",
	"Each relation requires subject, relation, target, and source_ref. Each remaining atomic fact requires statement and source_ref.",
	"Every record must use the source_ref of the supplied section that supports it. The backend attaches its URL, locator, and exact evidence text.",
	"Include a source_ref in examined_source_refs only after exhausting all explicit in-world information in that section. Put partially examined sections in incomplete_source_refs.",
	"For an event, include timeline_key and timeline_ordinal only when the supplied evidence explicitly establishes that chronology. Never invent an order.",
	"Do not fill gaps, resolve conflicts, or mark anything approved.",
}, " ")

// runSourceCandidateExtractionBatch asks the model for the facts in sections
// and keeps those that a section really holds. It returns them with the
// searches that the model proposes and a record of the run.
func runSourceCandidateExtractionBatch(ctx context.Context, cfg completeTurnLLMConfig, input store.SourceDiscoveryInput, sections []any) ([]map[string]any, []map[string]any, map[string]any, error) {
	parsed, retries, err := askForSourceCandidates(ctx, cfg, sourceCandidateRequest(cfg, input, sections))
	if err != nil {
		return nil, nil, nil, err
	}
	records, rejected := sourceDiscoveryTypedCandidateRecords(parsed)
	filter := newSourceCandidateFilter(sections)
	filter.rejected[sourceCandidateUnbound] = rejected
	candidates := []map[string]any{}
	for _, raw := range records {
		candidate := mapFromAny(raw)
		if verdict := filter.admit(candidate); verdict == sourceCandidateAccepted {
			candidates = append(candidates, candidate)
		} else {
			filter.rejected[verdict]++
		}
	}
	examinedPrefix, coverageContractPresent := sourceCandidateExaminedPrefix(parsed, len(sections))
	return candidates, sourceCandidateFollowUps(parsed), map[string]any{
		"status": "completed", "provider": cfg.Provider, "model": cfg.Model,
		"accepted_candidates":                        len(candidates),
		"rejected_unbound_candidates":                filter.rejected[sourceCandidateUnbound],
		"rejected_work_identity_mismatch_candidates": filter.rejected[sourceCandidateOtherWork],
		"rejected_external_metadata_candidates":      filter.rejected[sourceCandidateMetadata],
		"rejected_non_atomic_candidates":             filter.rejected[sourceCandidateNonAtomic],
		"format_retry_count":                         retries,
		"discovered_sections":                        len(sections),
		"processed_sections":                         examinedPrefix,
		"input_truncated":                            false,
		"coverage_contract_present":                  coverageContractPresent,
	}, nil
}

func sourceCandidateRequest(cfg completeTurnLLMConfig, input store.SourceDiscoveryInput, sections []any) dto.ProxyPluginMainRequest {
	promptInput, _ := json.Marshal(map[string]any{
		"work_query": input.WorkQuery, "work_title": input.WorkTitle, "work_type": input.WorkType, "original_title": input.OriginalTitle,
		"edition_hint": input.EditionHint, "language": input.Language, "sections": sourceCandidatePromptSections(sections),
	})
	userPrompt := "Extract pending candidates and evidence-bound follow-up queries from this bounded input:\n" + string(promptInput)
	maxTokens := cfg.MaxTokens
	if cfg.MaxCompletionTokens > 0 {
		maxTokens = cfg.MaxCompletionTokens
	}
	if maxTokens <= 0 {
		maxTokens = 1600
	}
	temperature := cfg.Temperature
	request := dto.ProxyPluginMainRequest{
		APIKey: &cfg.APIKey, Endpoint: &cfg.Endpoint, Model: &cfg.Model, Provider: &cfg.Provider,
		Messages:  []any{map[string]any{"role": "system", "content": sourceCandidatePrompt}, map[string]any{"role": "user", "content": userPrompt}},
		MaxTokens: &maxTokens, MaxCompletionTokens: &maxTokens, Temperature: &temperature, TimeoutMs: &cfg.TimeoutMs,
	}
	applyProxyOverridesFromLLMConfig(&request, cfg)
	return request
}

// askForSourceCandidates returns the model's answer and how often it was asked
// again because the answer was not JSON.
func askForSourceCandidates(ctx context.Context, cfg completeTurnLLMConfig, request dto.ProxyPluginMainRequest) (map[string]any, int, error) {
	content, err := callSourceCandidateExtractionLLM(ctx, cfg, request)
	if err != nil {
		return nil, 0, err
	}
	parsed, err := parseJSONFromLLMContent(content)
	retries := 0
	if err != nil && cfg.RetryBudget.take() {
		retries = 1
		request.Messages = append(append([]any{}, request.Messages...),
			map[string]any{"role": "assistant", "content": truncateRunes(content, 4000)},
			map[string]any{"role": "user", "content": "Your previous response was not valid JSON. Return exactly one JSON object with records, follow_up_queries, examined_source_refs, and incomplete_source_refs. Do not include prose or markdown fences."},
		)
		content, err = callSourceCandidateExtractionLLM(ctx, cfg, request)
		if err != nil {
			return nil, 0, err
		}
		parsed, err = parseJSONFromLLMContent(content)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("candidate_extraction_json_invalid_after_retry: %w", err)
	}
	return parsed, retries, nil
}

// sourceCandidateVerdict says what becomes of a fact that the model returned.
type sourceCandidateVerdict int

const (
	sourceCandidateAccepted  sourceCandidateVerdict = iota
	sourceCandidateUnbound                          // of no known kind, or no section holds it
	sourceCandidateOtherWork                        // about another work
	sourceCandidateMetadata                         // about the publication, not the story
	sourceCandidateNonAtomic                        // a whole paragraph
)

// sourceCandidateFilter checks facts against the sections they came from.
type sourceCandidateFilter struct {
	byRef      map[string]map[string]any // by the name the model knows: s1, s2, …
	byEvidence map[string]map[string]any // by address and place
	rejected   map[sourceCandidateVerdict]int
}

func newSourceCandidateFilter(sections []any) *sourceCandidateFilter {
	filter := &sourceCandidateFilter{
		byRef:      map[string]map[string]any{},
		byEvidence: map[string]map[string]any{},
		rejected:   map[sourceCandidateVerdict]int{},
	}
	for index, raw := range sections {
		section := mapFromAny(raw)
		filter.byRef[fmt.Sprintf("s%d", index+1)] = section
		filter.byEvidence[sourceCandidateEvidenceKey(stringFromMap(section, "source_url"), mapFromAny(section["locator"]))] = section
	}
	return filter
}

// admit completes a fact with its evidence, or says why it is left out.
func (f *sourceCandidateFilter) admit(candidate map[string]any) sourceCandidateVerdict {
	identity := sourceCandidateStatus(candidate, "work_identity_status", "matched", "mismatch")
	if identity == "mismatch" {
		return sourceCandidateOtherWork
	}
	scope := sourceCandidateStatus(candidate, "canon_scope_status", "in_world", "external_metadata")
	if scope == "external_metadata" {
		return sourceCandidateMetadata
	}
	kind := strings.ToLower(stringFromMap(candidate, "kind"))
	switch kind {
	case "entity", "character", "location", "item", "faction", "setting", "event", "relation", "claim", "appearance":
	default:
		return sourceCandidateUnbound
	}
	if utf8.RuneCountInString(sourceCandidateDerivedText(candidate)) > 800 {
		return sourceCandidateNonAtomic
	}
	section := f.evidence(candidate)
	if section == nil {
		return sourceCandidateUnbound
	}
	candidate["kind"] = kind
	candidate["work_identity_status"] = identity
	candidate["canon_scope_status"] = scope
	candidate["review_state"] = "pending"
	candidate["admission_eligible"] = false
	candidate["provenance"] = "model_derived_candidate"
	candidate["document_sha256"] = stringFromMap(section, "document_sha256")
	candidate["source_type"] = stringFromMap(section, "source_type")
	candidate["corroborating_evidence"] = mapsToAny(sliceMapFromAny(section["equivalent_evidence"]))
	return sourceCandidateAccepted
}

// evidence returns the section that holds the fact's quote, or nil. A fact that
// names its section gets the section's address, and its text for a wrong quote.
func (f *sourceCandidateFilter) evidence(candidate map[string]any) map[string]any {
	excerpt := strings.TrimSpace(stringFromMap(candidate, "evidence_excerpt"))
	if ref := strings.TrimSpace(stringFromMap(candidate, "source_ref")); ref != "" {
		section, exists := f.byRef[ref]
		if !exists {
			return nil
		}
		text := strings.TrimSpace(stringFromMap(section, "excerpt"))
		if excerpt == "" || !strings.Contains(text, excerpt) {
			excerpt = text
		}
		candidate["source_url"] = stringFromMap(section, "source_url")
		candidate["locator"] = mapFromAny(section["locator"])
		candidate["evidence_excerpt"] = excerpt
	}
	section, exists := f.byEvidence[sourceCandidateEvidenceKey(stringFromMap(candidate, "source_url"), mapFromAny(candidate["locator"]))]
	if !exists || excerpt == "" || !strings.Contains(stringFromMap(section, "excerpt"), excerpt) {
		return nil
	}
	return section
}

// sourceCandidateStatus reads a status; any but the two given is ambiguous.
func sourceCandidateStatus(candidate map[string]any, key, good, bad string) string {
	status := strings.ToLower(strings.TrimSpace(stringFromMap(candidate, key)))
	if status == good || status == bad {
		return status
	}
	return "ambiguous"
}

// sourceCandidateFollowUps are the searches that the model proposes.
func sourceCandidateFollowUps(parsed map[string]any) []map[string]any {
	followUps := []map[string]any{}
	for _, raw := range sliceFromAny(parsed["follow_up_queries"]) {
		query := ""
		domain := ""
		if item := mapFromAny(raw); len(item) > 0 {
			query = strings.TrimSpace(stringFromMap(item, "query"))
			domain = strings.TrimSpace(stringFromMap(item, "domain"))
		} else {
			query = strings.TrimSpace(fmt.Sprint(raw))
		}
		if query == "" || query == "<nil>" {
			continue
		}
		followUps = append(followUps, map[string]any{"query": query, "domain": domain, "generated_by": "model_candidate_frontier", "state": "pending"})
	}
	return followUps
}
