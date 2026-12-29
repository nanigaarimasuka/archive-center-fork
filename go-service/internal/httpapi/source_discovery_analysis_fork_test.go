package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// minaRecords is an answer of the critic with one character, taken from s1.
const minaRecords = `{"records":{"entities":[{"canonical_name":"Mina","entity_type":"character","source_ref":"s1","canon_scope_status":"in_world"}]},"follow_up_queries":[],"examined_source_refs":[%s],"incomplete_source_refs":[%s]}`

func TestDiscoveryResumeStates(t *testing.T) {
	mina, rowan := section(1, "a", "Mina reads."), section(2, "b", "Rowan guards.")
	earlier := map[string]any{"kind": "character", "name": "Mina", "canonical_name": "Mina", "evidence_set": []any{map[string]any{"source_url": "https://other.example/c", "document_sha256": "c", "locator": map[string]any{"type": "p", "value": "9"}, "evidence_excerpt": "Mina is the archivist."}}}
	for name, tc := range map[string]struct {
		sections []any
		answer   string
		broken   string
		state    string
		reason   string
		want     string // processed, examined, remaining, deferred, staging
		parsed   []string
	}{
		"all is read, from one source": {[]any{mina, rowan}, fmt.Sprintf(minaRecords, `"s1","s2"`, ""), "", "awaiting_exception_review", "coverage_review_required", "2 2 0 0 completed", []string{"id-a=parsed", "id-b=parsed"}},
		"two sources agree":            {[]any{mina}, fmt.Sprintf(minaRecords, `"s1"`, ""), "", "ready_for_admission", "coverage_saturation", "1 1 0 0 completed", []string{"id-a=parsed"}},
		"nothing found":                {[]any{mina}, `{"records":[],"follow_up_queries":[],"examined_source_refs":["s1"],"incomplete_source_refs":[]}`, "", "insufficient_source_coverage", "coverage_review_required", "1 1 0 0 completed", []string{"id-a=parsed"}},
		"one half read":                {[]any{mina, rowan}, fmt.Sprintf(minaRecords, `"s1","s2"`, `"s2"`), "", "awaiting_exception_review", "coverage_review_required", "2 1 0 1 completed", nil},
		"candidates not saved":         {[]any{mina}, fmt.Sprintf(minaRecords, `"s1"`, ""), "work", "awaiting_exception_review", "coverage_review_required", "1 1 0 0 failed", []string{"id-a=parsed"}},
		"documents not listed":         {[]any{mina}, fmt.Sprintf(minaRecords, `"s1"`, ""), "documents", "awaiting_exception_review", "coverage_review_required", "1 1 0 0 completed", nil},
		"documents not marked":         {[]any{mina}, fmt.Sprintf(minaRecords, `"s1"`, ""), "status", "awaiting_exception_review", "coverage_review_required", "1 1 0 0 completed", nil},
	} {
		t.Run(name, func(t *testing.T) {
			st := &discoveryStore{job: boundJob(map[string]any{"section_candidates": tc.sections, "extraction_contract": sourceCandidateExtractionContract}), broken: map[string]error{tc.broken: errDiscoveryStore},
				stored: []store.ReferenceDocument{{DocumentID: "id-a", ContentHash: "a"}, {DocumentID: "id-b", ContentHash: "b"}, {DocumentID: "id-z", ContentHash: "z"}}}
			if name == "two sources agree" {
				st.job.Result["discovered_candidates"] = []any{earlier}
			}
			srv, _ := discoveryServer(st)
			input, err := sourceDiscoveryInputFromJob(st.job)
			if err != nil {
				t.Fatal(err)
			}
			answerWith(t, criticAnswer(tc.answer))
			job, err := srv.resumeSourceDiscoveryJob(context.Background(), st, st, st.copied(st.job), input, discoveryCritic(t))
			if err != nil {
				t.Fatal(err)
			}
			e, staging := mapFromAny(job.Result["extraction"]), mapFromAny(job.Result["staging"])
			got := fmt.Sprint(e["processed_sections"], " ", e["exhaustively_processed_sections"], " ", e["remaining_sections"], " ", e["deferred_incomplete_sections"], " ", staging["status"])
			if job.State != tc.state || job.Result["termination_reason"] != tc.reason || got != tc.want {
				t.Errorf("%s %v %s", job.State, job.Result["termination_reason"], got)
			}
			if tc.broken == "work" && staging["error"] != errDiscoveryStore.Error() {
				t.Errorf("staging %v", staging)
			}
			if !reflect.DeepEqual(st.parsed, tc.parsed) {
				t.Errorf("parsed %v", st.parsed)
			}
			if deferred := sliceMapFromAny(job.Result["deferred_incomplete_sections"]); len(deferred) > 0 && deferred[0]["document_sha256"] != "b" {
				t.Errorf("deferred %v", deferred)
			}
			if again, err := srv.resumeSourceDiscoveryJob(context.Background(), st, st, job, input, discoveryCritic(t)); err != nil || again != job {
				t.Errorf("a finished job was analysed again: %v %v", again, err)
			}
		})
	}
}

func TestDiscoveryResumeRoute(t *testing.T) {
	st := &discoveryStore{job: boundJob(map[string]any{"section_candidates": []any{section(1, "a", "Mina reads.")}})}
	_, call := discoveryServer(st)
	code, answer := call("POST", "/jobs/job-1/resume/v1", "{}")
	result := mapFromAny(answer["result"])
	if code != 200 || answer["state"] != "insufficient_source_coverage" || result["termination_reason"] != "analysis_backlog_remaining" || mapFromAny(result["extraction"])["remaining_sections"] != 1.0 {
		t.Errorf("%d %v", code, answer)
	}
	st.broken = map[string]error{"update": errDiscoveryStore}
	if code, answer := call("POST", "/jobs/job-1/resume/v1", "{}"); code < 500 || answer["status"] != "error" {
		t.Errorf("%d %v", code, answer)
	}
}

func TestDiscoveryExtractionIsCutShort(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	sections := []any{section(1, "a", strings.Repeat("alpha ", 1500)), section(2, "b", strings.Repeat("bravo ", 1500))}
	done := criticAnswer(`{"records":[],"follow_up_queries":[],"examined_source_refs":["s1"],"incomplete_source_refs":[]}`)
	answerWith(t, done)
	inner := proxyHTTPClient.Transport
	proxyHTTPClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		defer cancel()
		return inner.RoundTrip(r)
	})
	_, _, trace, err := runSourceCandidateExtraction(ctx, discoveryCritic(t), store.SourceDiscoveryInput{}, map[string]any{"section_candidates": sections})
	if err != nil || trace["processed_sections"] != 1 || trace["remaining_sections"] != 1 || trace["processing_incomplete"] != true || trace["batch_error"] != context.Canceled.Error() || trace["llm_call_count"] != 1 {
		t.Errorf("%v %v", trace, err)
	}
	if _, _, _, err := runSourceCandidateExtraction(context.Background(), discoveryCritic(t), store.SourceDiscoveryInput{}, nil); err == nil || !strings.Contains(err.Error(), "no fetched section") {
		t.Errorf("without sections: %v", err)
	}
	answerWith(t, criticAnswer("  "))
	if _, _, _, err := runSourceCandidateExtraction(context.Background(), discoveryCritic(t), store.SourceDiscoveryInput{}, map[string]any{"section_candidates": sections[:1]}); err == nil {
		t.Error("an empty answer was taken")
	}
	for tokens, want := range map[int64]int{0: 8000, 1999: 8000, 2001: 8004, 6000: 24000, 6001: 24000} {
		if got := sourceCandidateExtractionPromptRuneBudget(completeTurnLLMConfig{MaxTokens: tokens}); got != want {
			t.Errorf("%d tokens: %d", tokens, got)
		}
	}
}

func TestDiscoveryStaging(t *testing.T) {
	material := func(hash, text, url string) map[string]any {
		return map[string]any{"document_sha256": hash, "raw_text": text, "source_url": url, "media_type": "text/html", "document_title": "Tale", "retrieved_at": "now"}
	}
	id := referenceStableID("source-discovery-document", "work-1", "continuity-1", "h")
	stage := func(st *discoveryStore, continuity string, materials ...map[string]any) (string, error) {
		counts, err := stageSourceDiscoveryResult(context.Background(), st, "job-1", "work-1", continuity, materials, nil)
		return fmt.Sprint(counts["documents"], counts["documents_retained"], counts["documents_upgraded"], counts["source_observations"]), err
	}
	st := &discoveryStore{}
	got, err := stage(st, "continuity-1", material("h", "text", "https://a.example/"), material("h", "text", " https://b.example/ "), material("h", "text", "https://a.example/"), material("", "x", ""), material("i", "", ""))
	saved := st.documents[id]
	if err != nil || got != "1 1 0 5" || len(st.documents) != 1 || saved == nil || saved.SourceURI != "https://a.example/" || saved.RawText != "text" || saved.RawRetention != "full" || saved.ImportStatus != "pending" || saved.SourceType != "community_wiki" {
		t.Fatalf("%s %v %+v", got, err, saved)
	}
	var metadata map[string]any
	if err := json.Unmarshal([]byte(saved.ProvenanceJSON), &metadata); err != nil || fmt.Sprint(metadata["source_urls"], metadata["retrieved_at"], metadata["job_id"], metadata["document_title"]) != "[https://a.example/ https://b.example/] [now]job-1Tale" {
		t.Errorf("%v %v", metadata, err)
	}
	// Once more: nothing changes. A document without its text gets it.
	if got, err := stage(st, "continuity-1", material("h", "text", "")); err != nil || got != "0 1 0 1" || st.documents[id] != saved {
		t.Errorf("%s %v", got, err)
	}
	saved.RawText, saved.ImportStatus = " ", "parsed"
	if got, err := stage(st, "continuity-1", material("h", "text", "")); err != nil || got != "0 1 1 1" || st.documents[id].RawText != "text" || st.documents[id].ImportStatus != "parsed" || st.documents[id].SourceURI != "" {
		t.Errorf("%s %v %+v", got, err, st.documents[id])
	}
	for name, tc := range map[string]struct {
		stored     *store.ReferenceDocument
		broken     string
		continuity string
		want       error
	}{
		"no work":              {nil, "work", "continuity-1", errDiscoveryStore},
		"no continuities":      {nil, "continuities", "continuity-1", errDiscoveryStore},
		"another continuity":   {nil, "", "continuity-2", store.ErrInvalidReference},
		"not looked up":        {nil, "document", "continuity-1", errDiscoveryStore},
		"not saved":            {nil, "new document", "continuity-1", errDiscoveryStore},
		"not upgraded":         {&store.ReferenceDocument{WorkID: "work-1", ContinuityID: "continuity-1", ContentHash: "h", RawRetention: "none", RawText: "text"}, "source", "continuity-1", errDiscoveryStore},
		"of another work":      {&store.ReferenceDocument{WorkID: "work-2", ContinuityID: "continuity-1", ContentHash: "h"}, "", "continuity-1", store.ErrReferenceConflict},
		"of another story":     {&store.ReferenceDocument{WorkID: "work-1", ContinuityID: "continuity-2", ContentHash: "h"}, "", "continuity-1", store.ErrReferenceConflict},
		"with another content": {&store.ReferenceDocument{WorkID: "work-1", ContinuityID: "continuity-1", ContentHash: "g"}, "", "continuity-1", store.ErrReferenceConflict},
	} {
		st := &discoveryStore{broken: map[string]error{tc.broken: errDiscoveryStore}}
		if tc.stored != nil {
			st.documents = map[string]*store.ReferenceDocument{id: tc.stored}
		}
		if got, err := stage(st, tc.continuity, material("h", "text", "")); !errors.Is(err, tc.want) || !strings.HasPrefix(got, "0") {
			t.Errorf("%s: %s %v", name, got, err)
		}
	}
	// The documents are saved, the candidates are not: both is told.
	st = &discoveryStore{broken: map[string]error{}}
	broken := brokenAfterDocuments{st}
	counts, err := stageSourceDiscoveryResult(context.Background(), broken, "job-1", "work-1", "continuity-1", []map[string]any{material("h", "text", "")}, nil)
	if !errors.Is(err, errDiscoveryStore) || counts["documents"] != 1 {
		t.Errorf("%v %v", counts, err)
	}
}

// brokenAfterDocuments loses the database once a document is saved.
type brokenAfterDocuments struct{ *discoveryStore }

func (b brokenAfterDocuments) SaveReferenceDocument(ctx context.Context, item *store.ReferenceDocument) error {
	defer func() { b.broken["work"] = errDiscoveryStore }()
	return b.discoveryStore.SaveReferenceDocument(ctx, item)
}

func TestDiscoveryStoredDocumentsAreDivided(t *testing.T) {
	st := &discoveryStore{stored: []store.ReferenceDocument{
		{ContentHash: " a ", RawRetention: "full", RawText: "<p>Mina reads.</p><p>Rowan guards.</p>", SourceURI: "https://stored.example/a", SourceType: "stored"},
		{ContentHash: "b", RawRetention: "full", RawText: "Mina reads!\n\n...", SourceURI: "https://stored.example/b", SourceType: "stored"}}}
	seen := map[string]any{"observations": []any{map[string]any{"document_sha256": "a", "media_type": "text/html"}, map[string]any{"document_sha256": "b", "requested_url": "https://asked.example/b", "source_type": "official_primary"}}}
	got, err := sourceDiscoverySectionsFromStoredDocuments(context.Background(), st, store.SourceDiscoveryInput{}, seen)
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %v", got, err)
	}
	first := mapFromAny(got[0])
	same := sliceMapFromAny(first["equivalent_evidence"])
	if first["excerpt"] != "Mina reads." || first["source_url"] != "https://stored.example/a" || first["source_type"] != "stored" || first["review_state"] != "pending" ||
		len(same) != 1 || same[0]["source_url"] != "https://asked.example/b" || same[0]["source_type"] != "official_primary" {
		t.Errorf("%v", first)
	}
	// Given twice, the same evidence counts once.
	appendDiscoveryEquivalentEvidence(first, map[string]any{"source_url": "https://asked.example/b", "source_type": "official_primary", "document_sha256": "b", "locator": same[0]["locator"], "excerpt": "Mina reads!"})
	if len(sliceMapFromAny(first["equivalent_evidence"])) != 1 {
		t.Errorf("%v", first["equivalent_evidence"])
	}
}

func TestDiscoveryInputFromJob(t *testing.T) {
	if _, err := sourceDiscoveryInputFromJob(nil); !errors.Is(err, store.ErrInvalidReference) {
		t.Errorf("no job: %v", err)
	}
	for name, input := range map[string]map[string]any{"no JSON": {"x": func() {}}, "another type": {"work_id": 5}} {
		if _, err := sourceDiscoveryInputFromJob(&store.SourceDiscoveryJob{Input: input}); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	for name, tc := range map[string]struct {
		extraction map[string]any
		want       int
	}{
		"none": {nil, 0}, "below": {map[string]any{"processed_sections": -1, "aggregate": true}, 0}, "above": {map[string]any{"processed_sections": 11, "aggregate": true}, 10},
		"all": {map[string]any{"processed_sections": 10, "aggregate": true}, 10}, "last round only": {map[string]any{"processed_sections": 2, "discovered_sections": 4}, 8},
		"round of all": {map[string]any{"processed_sections": 2, "discovered_sections": 10}, 2},
	} {
		if got := sourceDiscoveryResumeOffset(map[string]any{"extraction": tc.extraction}, 10); got != tc.want {
			t.Errorf("%s: %d", name, got)
		}
	}
}

func TestDiscoverySearch(t *testing.T) {
	srv, _ := discoveryServer(&discoveryStore{})
	if got, told, err := srv.discoverSourcesWithSearchLLM(context.Background(), store.SourceDiscoveryInput{}); got != nil || told["status"] != "failed" || err == nil {
		t.Errorf("not configured: %v %v %v", got, told, err)
	}
	srv.updateRuntimeConfig(map[string]any{"sourceSearchPlannerProvider": "openai", "sourceSearchPlannerApiKey": "k", "sourceSearchPlannerEndpoint": "https://search.example/v1", "sourceSearchPlannerModel": "m", "sourceSearchPlannerTimeout": 5})
	korean := store.SourceDiscoveryInput{WorkQuery: "미나 이야기", WorkTitle: "미나 이야기", AllowedSourceTypes: []string{"community_wiki"}}
	answerWith(t, "400 {}")
	if got, told, err := srv.discoverSourcesWithSearchLLM(context.Background(), korean); got != nil || told["status"] != "failed" || told["provider"] != "openai" || err == nil {
		t.Errorf("refused: %v %v %v", got, told, err)
	}
	answerWith(t, `200 {"output":[]}`)
	if got, told, err := srv.discoverSourcesWithSearchLLM(context.Background(), korean); got != nil || told["status"] != "completed_no_results" || told["result_count"] != 0 || told["model"] != "m" || err != nil {
		t.Errorf("nothing found: %v %v %v", got, told, err)
	}
	answerWith(t, "400 {}")
	if _, result, _, state := srv.runSourceDiscoveryPipeline(context.Background(), completeTurnLLMConfig{}, korean); state != "blocked_by_access_policy" || mapFromAny(sliceFromAny(result["exceptions"])[0])["code"] != "search_provider_failed" {
		t.Errorf("%s %v", state, result["exceptions"])
	}
	found := func(urls ...string) string {
		notes := []any{}
		for _, one := range urls {
			notes = append(notes, map[string]any{"type": "url_citation", "url": one, "title": "Mina"})
		}
		raw, _ := json.Marshal(map[string]any{"output": []any{map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": "x", "annotations": notes}}}}})
		return "200 " + string(raw)
	}
	asked := answerWith(t, found("https://en.wikipedia.org/wiki/Mina", "https://ko.wikipedia.org/wiki/Mina"))
	got, told, err := srv.discoverSourcesWithSearchLLM(context.Background(), korean)
	if err != nil || len(got) != 1 || got[0].URL != "https://ko.wikipedia.org/wiki/Mina" || told["status"] != "completed" || told["result_count"] != 1 || told["deferred_locale_result_count"] != 1 ||
		!reflect.DeepEqual(told["deferred_locale_results"], []string{"https://en.wikipedia.org/wiki/Mina"}) || told["search_locale"] != "ko" || told["search_locale_basis"] != "display_title_script" {
		t.Errorf("%v %v %v", got, told, err)
	}
	if raw := jsonText(t, (*asked)[0].body); !strings.Contains(raw, "Prioritize wiki pages written in search_locale") {
		t.Errorf("asked %s", raw)
	}
}

func TestDiscoveryRounds(t *testing.T) {
	type found = []store.SourceDiscoverySource
	source := func(url string) store.SourceDiscoverySource {
		return store.SourceDiscoverySource{URL: url, SourceType: "community_wiki"}
	}
	asked, fetched := []string{}, []string{}
	extracts := 0
	deps := sourceDiscoveryPipelineDeps{
		search: func(_ context.Context, input store.SourceDiscoveryInput) ([]store.SourceDiscoverySource, map[string]any, error) {
			asked = append(asked, input.WorkQuery)
			if input.WorkQuery == "broken" {
				return nil, nil, errors.New("search is away")
			}
			return found{source("https://a.example/"), source("https://a.example/"), source("::"), source("https://lost.example/"), source("https://nohash.example/")}, map[string]any{"provider": "p"}, nil
		},
		fetch: func(_ context.Context, one store.SourceDiscoverySource) (map[string]any, []map[string]any, error) {
			fetched = append(fetched, one.URL)
			switch one.URL {
			case "https://lost.example/":
				return nil, nil, errors.New("gone")
			case "https://nohash.example/":
				return map[string]any{"_raw_body": "x"}, nil, nil
			}
			return map[string]any{"document_sha256": "h", "_raw_body": "Mina reads.", "final_url": one.URL}, []map[string]any{{"locator": map[string]any{"type": "p", "value": "1"}, "excerpt": "Mina reads."}}, nil
		},
		extract: func(context.Context, completeTurnLLMConfig, store.SourceDiscoveryInput, map[string]any) ([]map[string]any, []map[string]any, map[string]any, error) {
			extracts++
			query := func(text string) map[string]any { return map[string]any{"query": text, "domain": "entities"} }
			return []map[string]any{{"kind": "character", "name": "Mina", "evidence_excerpt": "Mina reads."}}, []map[string]any{query("broken"), query(" TALE "), query("")}, map[string]any{"processed_sections": 1, "discovered_sections": 1}, nil
		},
	}
	codes := func(result map[string]any) string {
		out := []string{}
		for _, one := range sliceFromAny(result["exceptions"]) {
			out = append(out, stringFromMap(mapFromAny(one), "code"))
		}
		return strings.Join(out, " ")
	}
	_, result, _, state := runSourceDiscoveryPipelineWith(context.Background(), completeTurnLLMConfig{}, store.SourceDiscoveryInput{WorkQuery: " Tale ", RequestedDomains: []string{"entities"}}, deps)
	if !reflect.DeepEqual(asked, []string{"Tale", "broken"}) || !reflect.DeepEqual(fetched, []string{"https://a.example/", "https://lost.example/", "https://nohash.example/"}) || extracts != 1 {
		t.Errorf("asked %v, fetched %v, extracted %d times", asked, fetched, extracts)
	}
	if codes(result) != "fetch_failed search_provider_failed" || len(sliceMapFromAny(result["_retained_documents"])) != 1 || len(sliceFromAny(result["observations"])) != 2 || strings.Contains(jsonText(t, result["observations"]), "_raw_body") {
		t.Errorf("%s: %v", codes(result), result)
	}
	if state != "ready_for_admission" || result["termination_reason"] != "coverage_saturation" || mapFromAny(result["admission_preview"])["eligible_count"] != 0 {
		t.Errorf("state %s %v", state, result["termination_reason"])
	}

	// The rounds are counted, and end with one that brings nothing new.
	rounds := []string{}
	for _, one := range sliceMapFromAny(result["coverage_delta"]) {
		rounds = append(rounds, fmt.Sprint(one["round"], ": ", one["new_candidates"], "+", one["duplicate_candidates"]))
	}
	if !slices.Equal(rounds, []string{"1: 1+0", "2: 0+0"}) {
		t.Errorf("rounds %q ", rounds)
	}

	// Facts without a further question: one more look, then the end. The same
	// fact twice is one.
	mina := map[string]any{"kind": "character", "name": "Mina", "evidence_excerpt": "Mina reads."}
	answered := deps
	for what, trace := range map[string]map[string]any{
		"whole": {"processed_sections": 1, "discovered_sections": 1}, "incomplete": {"processing_incomplete": true}, "truncated": {"input_truncated": true}, "sections left": {"processed_sections": 1, "discovered_sections": 2},
	} {
		answered.extract = func(context.Context, completeTurnLLMConfig, store.SourceDiscoveryInput, map[string]any) ([]map[string]any, []map[string]any, map[string]any, error) {
			return []map[string]any{mina, maps.Clone(mina)}, nil, trace, nil
		}
		_, result, _, _ := runSourceDiscoveryPipelineWith(context.Background(), completeTurnLLMConfig{}, store.SourceDiscoveryInput{WorkQuery: "Tale", RequestedDomains: []string{"entities"}, Sources: found{source("https://a.example/")}}, answered)
		deltas := sliceMapFromAny(result["coverage_delta"])
		cut := strings.Contains(codes(result), "processing_inventory_incomplete")
		if cut == (what == "whole") || len(deltas) != map[bool]int{true: 1, false: 2}[cut] || deltas[0]["new_candidates"] != 1 || deltas[0]["duplicate_candidates"] != 1 {
			t.Errorf("%s: %s %v", what, codes(result), deltas)
		}
	}

	// The analysis fails: the sections are kept, and it is told.
	given := store.SourceDiscoveryInput{WorkQuery: "Tale", Sources: found{source("https://a.example/"), source("::")}}
	deps.extract = func(context.Context, completeTurnLLMConfig, store.SourceDiscoveryInput, map[string]any) ([]map[string]any, []map[string]any, map[string]any, error) {
		return nil, nil, nil, errors.New("critic is away")
	}
	_, result, _, state = runSourceDiscoveryPipelineWith(context.Background(), completeTurnLLMConfig{}, given, deps)
	if state != "insufficient_source_coverage" || codes(result) != "candidate_extraction_failed" || mapFromAny(result["extraction"])["status"] != "failed" || len(sliceFromAny(result["section_candidates"])) != 1 {
		t.Errorf("%s %s %v", state, codes(result), result["extraction"])
	}
	// Two sources contradict each other.
	deps.extract = func(context.Context, completeTurnLLMConfig, store.SourceDiscoveryInput, map[string]any) ([]map[string]any, []map[string]any, map[string]any, error) {
		return []map[string]any{{"kind": "claim", "subject": "Mina", "statement": "Mina is twelve."}, {"kind": "claim", "subject": "Mina", "statement": "Mina is ten."}}, nil, map[string]any{"processed_sections": 1, "discovered_sections": 1}, nil
	}
	_, result, _, state = runSourceDiscoveryPipelineWith(context.Background(), completeTurnLLMConfig{}, given, deps)
	if state != "awaiting_exception_review" || result["termination_reason"] != "exception_review_required" || len(sliceMapFromAny(result["conflicts"])) != 1 {
		t.Errorf("%s %v %v", state, result["termination_reason"], result["conflicts"])
	}
	// Another round is asked for, but nothing contradicts and nothing is complete.
	deps.extract = func(context.Context, completeTurnLLMConfig, store.SourceDiscoveryInput, map[string]any) ([]map[string]any, []map[string]any, map[string]any, error) {
		return nil, nil, map[string]any{"processed_sections": 1, "discovered_sections": 1}, nil
	}
	_, result, _, state = runSourceDiscoveryPipelineWith(context.Background(), completeTurnLLMConfig{}, given, deps)
	if state != "insufficient_source_coverage" || result["termination_reason"] != "insufficient_source_coverage" {
		t.Errorf("%s %v", state, result["termination_reason"])
	}
	// An empty query is not searched for.
	asked = nil
	if runSourceDiscoveryPipelineWith(context.Background(), completeTurnLLMConfig{}, store.SourceDiscoveryInput{WorkQuery: " "}, deps); len(asked) != 0 {
		t.Errorf("asked %v", asked)
	}
	// Nothing to search with, nothing readable, no time.
	_, result, _, state = runSourceDiscoveryPipelineWith(context.Background(), completeTurnLLMConfig{}, store.SourceDiscoveryInput{WorkQuery: "Tale"}, sourceDiscoveryPipelineDeps{})
	if state != "insufficient_source_coverage" || result["termination_reason"] != "search_provider_required" {
		t.Errorf("%s %v", state, result["termination_reason"])
	}
	given.Sources = found{source("https://lost.example/")}
	_, result, _, state = runSourceDiscoveryPipelineWith(context.Background(), completeTurnLLMConfig{}, given, deps)
	if state != "blocked_by_access_policy" || result["termination_reason"] != "all_sources_blocked_or_failed" {
		t.Errorf("%s %v", state, result["termination_reason"])
	}
	late, cancel := context.WithCancel(context.Background())
	cancel()
	_, result, _, state = runSourceDiscoveryPipelineWith(late, completeTurnLLMConfig{}, given, deps)
	if state != "insufficient_source_coverage" || result["termination_reason"] != "operational_limit_reached" || codes(result) != "operational_timeout" {
		t.Errorf("%s %v %s", state, result["termination_reason"], codes(result))
	}
}
