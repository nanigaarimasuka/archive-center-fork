package httpapi

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/dto"
	"github.com/risulongmemory/archive-center-go/internal/parallel"
)

// multiAgentRun lets the roles recommend memories in two rounds. Between the
// rounds it searches for what they asked.
type multiAgentRun struct {
	// The request.
	s             *Server
	ctx           context.Context
	cfg           multiAgentSettings
	req           dto.PrepareTurnRequest
	facts         []prepareTurnPriorityMemoryCandidate
	summaries     []prepareTurnPriorityTurnSummaryCandidate
	capChars      int
	maxItems      int
	laneCaps      map[string]int
	search        func(string) ([]prepareTurnPriorityMemoryCandidate, []prepareTurnPriorityTurnSummaryCandidate, map[string]any)
	scopedContext []map[string]any

	// Set by runMultiAgent itself.
	result       *multiAgentSelection
	measurement  *backendTimingTrace
	stageStarted time.Time

	// From readContext.
	inputContext map[string]any
	scope        map[string]any
	lore         []map[string]any
	refs         map[string]string

	// From askFirstRound.

	// From collectRequests.
	needs               map[string]bool
	searchJobs          []multiAgentSearchJob
	related             map[string][]map[string]any
	focused             map[string]bool
	searchRank          map[string]float64
	searchEvidenceRanks map[string]map[string]float64
}

// readContext takes the shared context and lists the roles that take part.
func (run *multiAgentRun) readContext() {
	run.inputContext = map[string]any{}
	run.scope = map[string]any{}
	var lexicalText func(string) prepareTurnPriorityLexicalText
	if len(run.scopedContext) > 0 {
		for key, value := range run.scopedContext[0] {
			if key == "go_baseline_plan" {
				run.result.captureBaseline(mapFromAny(value))
				continue
			}
			if key == "lexical_text" {
				// Request-local text analysis cache; never part of a role input.
				lexicalText, _ = value.(func(string) prepareTurnPriorityLexicalText)
				continue
			}
			if key == "lorebook_candidates" || key == "lorebook_budget_chars" || key == "recent_conversation_reading" || key == "story_time_note" {
				run.inputContext[key] = value
			} else {
				run.scope[key] = value
			}
		}
	}
	run.lore, _ = run.inputContext["lorebook_candidates"].([]map[string]any)
	run.refs = multiAgentReferences(run.facts, run.summaries, run.lore, nil)
	run.inputContext["candidate_refs"] = run.refs
	// Every role reads the same current-input relevance for the same text.
	// Score each text once here, before role goroutines; roles only read it.
	if currentInput := strings.TrimSpace(stringPtrValue(run.req.RawUserInput, "")); currentInput != "" {
		run.inputContext["current_relevance_by_text"] = multiAgentCurrentRelevanceByText(currentInput, run.facts, lexicalText)
	}
	for _, role := range multiAgentRoles {
		if run.cfg.Roles[role].Enabled || (!run.cfg.Enabled && run.cfg.Jev.Enabled) {
			run.result.Roles = append(run.result.Roles, multiAgentRoleResult{Role: role, Source: "go_default", Reason: "no_recommendation"})
		}
	}
}

// askFirstRound asks every role for a first recommendation.
func (run *multiAgentRun) askFirstRound() {
	// Role inputs only read the shared candidates and context, as in round two;
	// each role writes its own indexed slot.
	firstInputs := make([]map[string]any, len(run.result.Roles))
	var firstInputWG parallel.Group
	for i := range run.result.Roles {
		firstInputWG.Go(func() {
			input := multiAgentInput(run.result.Roles[i].Role, run.facts, run.summaries, run.req, run.cfg, run.capChars, run.maxItems, run.laneCaps, run.inputContext)
			if len(run.scopedContext) > 0 {
				input["scope"] = run.scope
			}
			firstInputs[i] = input
		})
	}
	firstInputWG.Wait()
	run.measurement.addElapsed("first_input_preparation", run.stageStarted)
	run.stageStarted = time.Now()
	firstCalls := run.s.callMultiAgentRound(run.ctx, run.cfg, 1, run.result.Roles, firstInputs, run.req.ChatSessionID)
	run.measurement.addElapsed("first_round_wall", run.stageStarted)
	run.stageStarted = time.Now()
	for i := range run.result.Roles {
		r := &run.result.Roles[i]
		r.Calls = []multiAgentCall{firstCalls[i]}
		r.Selection, r.SelectionRound = firstCalls[i].Result, 1
	}
}

// collectRequests gathers the questions and hand-overs of the first round.
func (run *multiAgentRun) collectRequests() {
	run.needs = map[string]bool{}

	run.searchJobs = []multiAgentSearchJob{}
	run.related = map[string][]map[string]any{}
	// This is a second-round reading set, not a change to source eligibility or
	// final recommendations. The complete original pool stays in result.
	run.focused = map[string]bool{}
	run.searchRank = map[string]float64{}
	run.searchEvidenceRanks = map[string]map[string]float64{}
	public := map[string]prepareTurnPriorityMemoryCandidate{}
	referenceIDs := map[string]string{}
	for id, ref := range run.refs {
		referenceIDs[id], referenceIDs[ref] = id, id
	}
	for _, c := range run.facts {
		// Memory-derived public facts carry this label from appendPrepareTurnPriorityMemoryFactSeeds.
		if multiAgentPublicEvidence(c) {
			public[c.CanonicalFactID] = c
		}
	}
	for i := range run.result.Roles {
		r := &run.result.Roles[i]
		questions := append([]string(nil), r.Selection.SearchRequests...)
		for _, request := range r.Selection.RelatedRequests {
			if strings.TrimSpace(request.Reason) != "" {
				questions = append(questions, request.Reason)
			}
		}
		for j, q := range questions {
			if j > 0 {
				r.Unresolved = append(r.Unresolved, "search_limit: "+q)
				continue
			}
			run.needs[r.Role] = true
			if run.search == nil {
				r.Unresolved = append(r.Unresolved, "search_unavailable: "+q)
				continue
			}
			run.searchJobs = append(run.searchJobs, multiAgentSearchJob{role: r.Role, query: q})
		}
		for _, request := range r.Selection.RelatedRequests {
			if run.result.role(request.Role) == nil {
				r.Unresolved = append(r.Unresolved, "related_role_unavailable: "+request.Role)
				continue
			}
			run.needs[r.Role], run.needs[request.Role] = true, true
			for _, ref := range request.Refs {
				if c, ok := public[ref]; ok {
					// Keep the editor's public request purpose separate from canonical evidence.
					item := prepareTurnMemoryModelCandidate(c, run.refs)
					item["from_role"], item["request_reason"] = r.Role, request.Reason
					run.related[request.Role] = append(run.related[request.Role], item)
				} else {
					reason := "related_reference_not_public: "
					if id := referenceIDs[ref]; id == "" {
						reason = "related_reference_unresolved: "
					} else if _, ok := public[id]; ok {
						reason = "related_reference_outside_assignment: "
					}
					r.Unresolved = append(r.Unresolved, reason+ref)
				}
			}
		}
	}
}

// searchForRoles runs the searches the roles asked for and adds what they found.
func (run *multiAgentRun) searchForRoles() {
	if len(run.searchJobs) > 0 {
		searchStarted := time.Now()
		requestID, _ := run.ctx.Value(multiAgentHUDRequestKey{}).(string)
		hud := turnWorkflowHUDPreprocessingSearch{Status: "running", StartedAt: searchStarted.UTC(), QueryCount: len(run.searchJobs)}
		for _, job := range run.searchJobs {
			hud.Queries = append(hud.Queries, turnWorkflowHUDPreprocessingSearchQuery{Role: job.role, Status: "running"})
		}
		run.s.TurnWorkflows.recordPreprocessingSearch(requestID, hud)
		slots, querySlots := run.runSearches(requestID, &hud)
		// Completion order never allocates aliases or chooses a duplicate's owner.
		knownFacts, knownSummaries := map[string]bool{}, map[string]bool{}
		for _, c := range run.result.Candidates {
			knownFacts[c.CanonicalFactID] = true
		}
		for _, c := range run.result.Summaries {
			knownSummaries[c.SummaryID] = true
		}
		for index, outcome := range slots {
			shared := len(querySlots[run.searchJobs[index].query]) > 1
			run.takeSearchResult(index, outcome, shared, knownFacts, knownSummaries)
		}
		multiAgentReferences(run.result.Candidates, run.result.Summaries, run.lore, run.refs)
		searchDuration := time.Since(searchStarted)
		run.result.SearchDurationMS = durationMilliseconds(searchDuration)
		hud.DurationMS = searchDuration.Milliseconds()
		hud.Status = multiAgentSearchesStatus(hud.Queries)
		run.s.TurnWorkflows.recordPreprocessingSearch(requestID, hud)
	}
	// This interval includes the separately reported supplemental search wall time.
	run.measurement.addElapsed("search_and_handoff", run.stageStarted)
	run.stageStarted = time.Now()
}

// multiAgentSearchResult is what one search found; index is the job that ran it.
type multiAgentSearchResult struct {
	index     int
	facts     []prepareTurnPriorityMemoryCandidate
	summaries []prepareTurnPriorityTurnSummaryCandidate
	trace     map[string]any
	duration  time.Duration
	panicked  *parallel.Panic
}

// runSearches runs every different question once, shows the progress, and
// returns the outcome for every job and which jobs share a question.
func (run *multiAgentRun) runSearches(requestID string, hud *turnWorkflowHUDPreprocessingSearch) ([]multiAgentSearchResult, map[string][]int) {
	completed := make(chan multiAgentSearchResult, len(run.searchJobs))
	// Retrieval is scoped by this request's search closure. Identical questions
	// share one execution; each role still receives its own evidence ranks,
	// scope checks and supplemental reading packet below.
	querySlots := map[string][]int{}
	for index, job := range run.searchJobs {
		querySlots[job.query] = append(querySlots[job.query], index)
	}
	for index, job := range run.searchJobs {
		if querySlots[job.query][0] != index {
			continue
		}
		go func() {
			started := time.Now()
			result := multiAgentSearchResult{index: index}
			result.panicked = parallel.Catch(func() { result.facts, result.summaries, result.trace = run.search(job.query) })
			result.duration = time.Since(started)
			completed <- result
		}()
	}
	slots := make([]multiAgentSearchResult, len(run.searchJobs))
	for range querySlots {
		outcome := <-completed
		if outcome.panicked != nil {
			panic(outcome.panicked) // Here it ends this request, there the program.
		}
		for _, index := range querySlots[run.searchJobs[outcome.index].query] {
			slots[index] = outcome
			query := &hud.Queries[index]
			query.DurationMS = outcome.duration.Milliseconds()
			query.Status = multiAgentSearchOutcomeStatus(outcome.trace)
			query.BreakdownMS, _ = outcome.trace["breakdown_ms"].(map[string]float64)
			hud.CompletedCount++
		}
		hud.DurationMS = time.Since(hud.StartedAt).Milliseconds()
		run.s.TurnWorkflows.recordPreprocessingSearch(requestID, *hud)
	}
	return slots, querySlots
}

// takeSearchResult ranks what a job found for its role and adds the sources
// that are new.
func (run *multiAgentRun) takeSearchResult(index int, outcome multiAgentSearchResult, shared bool, knownFacts, knownSummaries map[string]bool) {
	job := run.searchJobs[index]
	trace := make(map[string]any, len(outcome.trace)+3)
	for key, value := range outcome.trace {
		trace[key] = value
	}
	trace["role"], trace["query"] = job.role, job.query
	trace["duration_ms"] = durationMilliseconds(outcome.duration)
	if shared {
		trace["shared_search_role"] = run.searchJobs[outcome.index].role
		if outcome.index != index {
			// Provider counts belong to the execution owner, not every reader.
			trace["query_embedding_count"], trace["query_text_count"] = 0, 0
		}
	}
	run.result.Searches = append(run.result.Searches, trace)
	questionRelevance := prepareTurnPriorityRelevanceScorer(nil, job.query)
	ownEvidenceRanks := map[string]float64{}
	run.searchEvidenceRanks[job.role] = ownEvidenceRanks
	matched := []string{}
	for _, c := range outcome.facts {
		score := questionRelevance(prepareTurnMemoryReadingText(c))
		if c.SourceSelectionScoreIsVector || c.SupplementalQueryMatched {
			score = math.Max(score, c.Relevance)
		}
		if score > 0 || c.SourceSelectionScoreIsVector || c.SupplementalQueryMatched || !knownFacts[c.CanonicalFactID] {
			run.focused[c.CanonicalFactID] = true
			matched = append(matched, c.CanonicalFactID)
			ownEvidenceRanks[c.CanonicalFactID] = score
		}
		run.searchRank[c.CanonicalFactID] = math.Max(run.searchRank[c.CanonicalFactID], score)
		if !knownFacts[c.CanonicalFactID] {
			run.result.Candidates = append(run.result.Candidates, c)
			knownFacts[c.CanonicalFactID] = true
		}
	}
	for _, c := range outcome.summaries {
		score := questionRelevance(c.CompleteText)
		if c.SourceVectorSimilarityObserved {
			score = math.Max(score, c.SourceVectorSimilarity)
		}
		if score > 0 || c.SourceVectorSimilarityObserved || !knownSummaries[c.SummaryID] {
			run.focused[c.SummaryID] = true
			matched = append(matched, c.SummaryID)
			ownEvidenceRanks[c.SummaryID] = score
		}
		run.searchRank[c.SummaryID] = math.Max(run.searchRank[c.SummaryID], score)
		if !knownSummaries[c.SummaryID] {
			run.result.Summaries = append(run.result.Summaries, c)
			knownSummaries[c.SummaryID] = true
		}
	}
	trace["question_evidence_count"] = len(matched)
	trace["question_evidence_ids"] = matched
}

// multiAgentSearchesStatus sums up the outcomes of the searches.
func multiAgentSearchesStatus(queries []turnWorkflowHUDPreprocessingSearchQuery) string {
	status := "succeeded"
	failed := 0
	for _, query := range queries {
		if query.Status != "succeeded" {
			status = "partial"
		}
		if query.Status == "failed" {
			failed++
		}
	}
	if failed == len(queries) {
		return "failed"
	}
	return status
}

// askSecondRound asks the roles again that wanted more or were handed something.
func (run *multiAgentRun) askSecondRound() {
	var wg parallel.Group
	secondInputs := make([]map[string]any, len(run.result.Roles))
	for i := range run.result.Roles {
		r := &run.result.Roles[i]
		if !run.needs[r.Role] {
			continue
		}
		wg.Go(func() { secondInputs[i] = run.secondInput(r) })
	}
	wg.Wait()
	run.measurement.addElapsed("second_input_preparation", run.stageStarted)
	run.stageStarted = time.Now()
	secondCalls := run.s.callMultiAgentRound(run.ctx, run.cfg, 2, run.result.Roles, secondInputs, run.req.ChatSessionID)
	run.measurement.addElapsed("second_round_wall", run.stageStarted)
	run.stageStarted = time.Now()
	for i := range run.result.Roles {
		if secondInputs[i] == nil {
			continue
		}
		r := &run.result.Roles[i]
		call := secondCalls[i]
		r.Calls = append(r.Calls, call)
		if call.Error == "" || (!multiAgentHasSelection(r.Selection) && multiAgentHasSelection(call.Result)) {
			r.Selection = call.Result
			r.SelectionRound = call.Round
		} else {
			r.Unresolved = append(r.Unresolved, "supplement_failed_first_result_retained")
		}
	}
}

// settleRoles decides per role what its recommendation rests on and notes what
// stayed open.
func (run *multiAgentRun) settleRoles() {
	countedRequests := map[string]bool{}

	for i := range run.result.Roles {
		run.settleRole(&run.result.Roles[i], countedRequests)
	}
}

// reviewWithJev lets Jev check the recommendations.
func (run *multiAgentRun) reviewWithJev() {
	if run.cfg.Enabled && run.cfg.Jev.Enabled {
		run.measurement.addElapsed("analysis_result_projection", run.stageStarted)
		run.stageStarted = time.Now()
		run.result.JevReview = run.s.reviewWithJev(run.ctx, run.cfg, run.result, run.req, run.capChars, run.maxItems, run.laneCaps, run.inputContext, run.scope)
		applyJevReview(run.result)
		requestID, _ := run.ctx.Value(multiAgentHUDRequestKey{}).(string)
		if snapshot, ok := run.s.TurnWorkflows.snapshot(requestID); ok {
			for _, item := range snapshot.Preprocessing {
				if role := run.result.role(item.Role); role != nil && len(item.Calls) > 0 {
					run.s.TurnWorkflows.recordPreprocessingCall(requestID, item.Role, item.Calls[len(item.Calls)-1], role.Source)
				}
			}
		}
		run.measurement.addElapsed("jev_review_wall", run.stageStarted)
		run.stageStarted = time.Now()
	}
}

// secondInput is what a role reads in the second round.
func (run *multiAgentRun) secondInput(r *multiAgentRoleResult) map[string]any {
	// Newly searched evidence must not sit behind an already-full input
	// window. Retain first-round selected evidence, then show new sources.
	preferred := map[string]int{}
	for _, c := range run.facts {
		preferred[c.CanonicalFactID] = 2
	}
	for _, c := range run.summaries {
		preferred[c.SummaryID] = 2
	}
	for _, id := range r.Selection.SelectedIDs {
		preferred[id] = -1
	}
	for _, id := range r.Selection.SelectedSummaryIDs {
		preferred[id] = -1
	}
	for _, item := range run.related[r.Role] {
		preferred[extractionStringFromAny(item["id"])] = -1
	}
	orderedFacts := []prepareTurnPriorityMemoryCandidate{}
	orderedSummaries := []prepareTurnPriorityTurnSummaryCandidate{}
	handoffQuestions := []string{}
	for _, item := range run.related[r.Role] {
		handoffQuestions = append(handoffQuestions, extractionStringFromAny(item["request_reason"]))
	}
	handoffScore := prepareTurnPriorityRelevanceScorer(handoffQuestions, "")
	for _, c := range run.result.Candidates {
		if run.cfg.Enabled || !multiAgentHasSelection(r.Selection) || preferred[c.CanonicalFactID] == -1 || run.focused[c.CanonicalFactID] || (len(handoffQuestions) > 0 && handoffScore(prepareTurnMemoryReadingText(c)) > 0) {
			orderedFacts = append(orderedFacts, c)
		}
	}
	for _, c := range run.result.Summaries {
		if run.cfg.Enabled || !multiAgentHasSelection(r.Selection) || preferred[c.SummaryID] == -1 || run.focused[c.SummaryID] || (len(handoffQuestions) > 0 && handoffScore(c.CompleteText) > 0) {
			orderedSummaries = append(orderedSummaries, c)
		}
	}
	sort.SliceStable(orderedFacts, func(i, j int) bool {
		a, b := orderedFacts[i].CanonicalFactID, orderedFacts[j].CanonicalFactID
		if (preferred[a] == -1) != (preferred[b] == -1) {
			return preferred[a] == -1
		}
		if run.cfg.Enabled && run.focused[a] != run.focused[b] {
			return run.focused[a]
		}
		return run.searchRank[a] > run.searchRank[b]
	})
	sort.SliceStable(orderedSummaries, func(i, j int) bool {
		a, b := orderedSummaries[i].SummaryID, orderedSummaries[j].SummaryID
		if (preferred[a] == -1) != (preferred[b] == -1) {
			return preferred[a] == -1
		}
		if run.cfg.Enabled && run.focused[a] != run.focused[b] {
			return run.focused[a]
		}
		return run.searchRank[a] > run.searchRank[b]
	})
	secondContext := map[string]any{}
	for key, value := range run.inputContext {
		secondContext[key] = value
	}
	retainedIDs := map[string]bool{}
	for _, id := range r.Selection.SelectedIDs {
		retainedIDs[id] = true
	}
	for _, id := range r.Selection.SelectedSummaryIDs {
		retainedIDs[id] = true
	}
	if r.Selection.SelectedLorebookRefs != nil {
		for _, id := range *r.Selection.SelectedLorebookRefs {
			retainedIDs[id] = true
		}
	}
	secondContext["retained_ids"] = retainedIDs
	secondContext["search_evidence_ranks"] = run.searchEvidenceRanks[r.Role]
	secondContext["supplemental_lore_review"] = r.Role == "world_state" && multiAgentHasSelection(r.Selection)
	input := multiAgentInput(r.Role, orderedFacts, orderedSummaries, run.req, run.cfg, run.capChars, run.maxItems, run.laneCaps, secondContext)
	if len(run.scopedContext) > 0 {
		input["scope"] = run.scope
	}
	ownSearches := []map[string]any{}
	for _, trace := range run.result.Searches {
		if trace["role"] == r.Role {
			// Timing and full canonical ID lists stay in the diagnostic trace.
			ownSearches = append(ownSearches, map[string]any{"query": trace["query"], "status": multiAgentSearchOutcomeStatus(trace), "question_evidence_count": trace["question_evidence_count"]})
		}
	}
	input["previous_result"], input["related_evidence"], input["search_results"] = r.Selection, run.related[r.Role], ownSearches
	input["reference_format"].(map[string]any)["supplemental_input"] = "Review the complete final selection using first-round selected sources, evidence matched by supplemental questions and public handoffs. Your chosen C passages preserve recent context verbatim. The complete source pool and recent text remain in Go; final selected refs retain their original texts."
	if run.cfg.Enabled {
		input["reference_format"].(map[string]any)["supplemental_input"] = "Reconsider the complete final selection with full configured recent context. Earlier unselected candidates remain eligible in this reading packet alongside retained selections and supplemental evidence. Revise the first interpretation when another source qualifies it; final selected refs retain their original texts."
	}
	return input
}

// settleRole settles one role. Requests that several roles share count once.
func (run *multiAgentRun) settleRole(r *multiAgentRoleResult, countedRequests map[string]bool) {
	// Lore assessment is independent from this role's canonical-memory
	// recommendation. A successful explicit empty list is meaningful; a
	// failed or unassessed supplement retains the previous lore assessment.
	if r.Role == "world_state" && run.lore != nil {
		for _, call := range r.Calls {
			if (call.Error == "" || call.ResponseStatus == "partial") && call.Result.SelectedLorebookRefs != nil {
				ids := append([]string{}, (*call.Result.SelectedLorebookRefs)...)
				run.result.LorebookRefs = &ids
				run.result.lorebookCall = &call
			}
		}
		r.Selection.SelectedLorebookRefs = run.result.LorebookRefs
		if run.result.LorebookRefs != nil {
			knownLore := map[string]bool{}
			for _, candidate := range run.lore {
				knownLore[extractionStringFromAny(candidate["id"])] = true
			}
			for _, ref := range *run.result.LorebookRefs {
				if !knownLore[ref] {
					r.Unresolved = append(r.Unresolved, "lorebook_reference_unresolved: "+ref)
				}
			}
		}
	}
	for _, call := range r.Calls {
		if call.SharedRequestID != "" {
			if countedRequests[call.SharedRequestID] {
				continue
			}
			countedRequests[call.SharedRequestID] = true
		}
		run.result.AnalysisAttempts++
		if call.Dispatched {
			if call.Jev != nil {
				run.result.AnalysisCalls += call.Jev.Requests
			} else {
				run.result.AnalysisCalls++
			}
		}
	}
	if multiAgentHasSelection(r.Selection) {
		r.Source, r.Reason = "ai", "received_recommendation"
		if run.cfg.Jev.Enabled && !run.cfg.Enabled {
			r.Source, r.Reason = "jev", "received_ranking"
		}
	} else if run.cfg.Jev.Enabled && !run.cfg.Enabled && r.Selection.SelectedLorebookRefs != nil {
		r.Source, r.Reason = "jev", "received_lorebook_ranking"
	} else if r.Calls[len(r.Calls)-1].Error != "" {
		r.Reason = "call_failed_without_recommendation"
	}
	if len(r.Calls) == 2 {
		for _, q := range r.Calls[1].Result.SearchRequests {
			r.Unresolved = append(r.Unresolved, "round_limit: "+q)
		}
		for _, request := range r.Calls[1].Result.RelatedRequests {
			r.Unresolved = append(r.Unresolved, "round_limit_related: "+request.Role)
		}
	}
	known := map[string]bool{}
	for _, c := range run.result.Candidates {
		if c.Lane == r.Role {
			known[c.CanonicalFactID] = true
		}
	}
	for _, id := range r.Selection.SelectedIDs {
		if !known[id] {
			r.Unresolved = append(r.Unresolved, "canonical_reference_unresolved: "+id)
		}
	}
	knownSummaries := map[string]bool{}
	if r.Role == "event_recent" {
		for _, c := range run.result.Summaries {
			knownSummaries[c.SummaryID] = true
		}
	}
	for _, id := range r.Selection.SelectedSummaryIDs {
		if !knownSummaries[id] {
			r.Unresolved = append(r.Unresolved, "canonical_summary_reference_unresolved: "+id)
		}
	}
	requestID, _ := run.ctx.Value(multiAgentHUDRequestKey{}).(string)
	if snapshot, ok := run.s.TurnWorkflows.snapshot(requestID); ok {
		for _, item := range snapshot.Preprocessing {
			if item.Role == r.Role && len(item.Calls) > 0 {
				run.s.TurnWorkflows.recordPreprocessingCall(requestID, r.Role, item.Calls[len(item.Calls)-1], r.Source)
			}
		}
	}
}
