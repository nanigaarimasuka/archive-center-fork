package httpapi

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

type fields = map[string]any

func evidenceOf(url, hash, excerpt string) fields {
	return fields{"source_url": url, "document_sha256": hash, "source_type": "community_wiki", "locator": fields{"type": "p", "value": "1"}, "evidence_excerpt": excerpt}
}

func with(base fields, more fields) fields {
	out := cloneMap(base)
	for key, value := range more {
		out[key] = value
	}
	return out
}

func excerptsOf(candidate fields) (out []string) {
	for _, item := range sliceMapFromAny(candidate["evidence_set"]) {
		out = append(out, stringFromMap(item, "evidence_excerpt"))
	}
	return out
}

func TestReconcileSourceCandidates(t *testing.T) {
	first, second, third := evidenceOf("https://a.example/1", "h1", "one"), evidenceOf("https://b.example/2", "h2", "two"), evidenceOf("https://c.example/3", "h3", "three")
	generic := with(first, fields{"kind": "entity", "name": "Mina", "provenance": "heading"})
	existing, duplicates := reconcileSourceCandidates(nil, []map[string]any{generic, {}, {"kind": ""}})
	if len(existing) != 1 || duplicates != 0 || existing[0]["review_state"] != "pending" || existing[0]["admission_eligible"] != false || existing[0]["independent_source_count"] != 1 || !reflect.DeepEqual(excerptsOf(existing[0]), []string{"one"}) {
		t.Fatalf("first candidate %v, %d duplicates", existing, duplicates)
	}
	// A more exact kind replaces the generic one, and the evidence of both stays.
	exact := with(second, fields{"kind": "Character", "canonical_name": "MINA!", "provenance": "analysis", "evidence_set": []any{second}, "corroborating_evidence": []any{second, third}})
	merged, duplicates := reconcileSourceCandidates(existing, []map[string]any{exact, exact})
	if len(merged) != 1 || duplicates != 2 || merged[0]["kind"] != "Character" || merged[0]["structural_provenance"] != "analysis" && merged[0]["structural_provenance"] != "heading" {
		t.Fatalf("merged %v, %d duplicates", merged, duplicates)
	}
	if got := merged[0]; got["structural_provenance"] != "heading" || got["independent_source_count"] != 3 || got["corroborating_evidence"] != nil || !reflect.DeepEqual(excerptsOf(got), []string{"one", "two", "three"}) {
		t.Errorf("merged %v", got)
	}
	// A stored one without a list keeps its own evidence, not the new one's.
	plain := with(first, fields{"kind": "entity", "name": "Mina"})
	merged, _ = reconcileSourceCandidates([]map[string]any{plain}, []map[string]any{with(second, fields{"kind": "item", "name": "Mina"})})
	if len(merged) != 1 || !reflect.DeepEqual(excerptsOf(merged[0]), []string{"one", "two"}) || merged[0]["structural_provenance"] != nil {
		t.Errorf("without a list: %v", merged)
	}
	// Different things stay apart.
	apart, duplicates := reconcileSourceCandidates(nil, []map[string]any{
		{"kind": "character", "name": "Rose"}, {"kind": "item", "name": "Rose"}, {"kind": "character", "name": "Rose", "edition": "2nd"},
		{"kind": "claim", "subject": "Rose", "statement": "is kind"}, {"kind": "claim", "subject": "Rose", "statement": "is cruel"}, {"kind": "character", "statement": "nameless"},
	})
	if len(apart) != 6 || duplicates != 0 {
		t.Errorf("%d apart, %d duplicates: %v", len(apart), duplicates, apart)
	}
	// A generic one after the exact one adds only its evidence.
	merged, duplicates = reconcileSourceCandidates(nil, []map[string]any{with(first, fields{"kind": "faction", "name": "Guild"}), with(second, fields{"kind": "entity", "name": "guild"})})
	if len(merged) != 1 || duplicates != 1 || merged[0]["kind"] != "faction" || merged[0]["name"] != "Guild" || len(excerptsOf(merged[0])) != 2 {
		t.Errorf("generic after exact: %v", merged)
	}
}

func TestEquivalentEvidenceAndScopes(t *testing.T) {
	first, second := evidenceOf("https://a.example/1", "h1", "one"), evidenceOf("https://b.example/2", "h2", "two")
	section := fields{"source_url": "https://a.example/1", "locator": first["locator"]}
	twin := with(second, fields{"excerpt": "two"})
	appendDiscoveryEquivalentEvidence(section, twin)
	appendDiscoveryEquivalentEvidence(section, twin)
	if got := sliceMapFromAny(section["equivalent_evidence"]); len(got) != 1 || !reflect.DeepEqual(got[0], second) {
		t.Fatalf("equivalent %v", got)
	}
	candidates := []map[string]any{with(first, fields{"kind": "character", "name": "Mina"}), {"name": "none"}}
	for range 2 {
		enrichSourceCandidatesWithEquivalentEvidence(candidates, []any{section, fields{}, nil})
	}
	if !reflect.DeepEqual(excerptsOf(candidates[0]), []string{"one", "two"}) || candidates[0]["independent_source_count"] != 2 || len(excerptsOf(candidates[1])) != 1 {
		t.Errorf("candidates %v", candidates)
	}

	scoped := []map[string]any{{"kind": "claim", "name": "Zed", "edition": "b"}, {"kind": "claim", "name": "zed", "edition": "A"}, {"kind": "claim", "name": "Zed", "edition": "B"},
		{"kind": "claim", "name": "Ann", "branch": "x"}, {"kind": "claim", "name": "Ann", "branch": "y"}, {"kind": "claim", "name": "One", "edition": "a"}, {"kind": "claim", "name": "No"}, {"edition": "a"}}
	want := []map[string]any{
		{"identity_key": "claim\x00ann", "classification": "scope_distinct_not_conflict", "scopes": []string{"x", "y"}},
		{"identity_key": "claim\x00zed", "classification": "scope_distinct_not_conflict", "scopes": []string{"a", "b"}},
	}
	for range 5 {
		if got := sourceDiscoveryScopeDistinctGroups(scoped); !reflect.DeepEqual(got, want) {
			t.Fatalf("groups %v", got)
		}
	}
}

func TestSourceDiscoveryRecordKinds(t *testing.T) {
	got, rejected := sourceDiscoveryTypedCandidateRecords(fields{"candidates": []any{fields{"name": "old"}}, "records": fields{
		"entities":        []any{fields{"canonical_name": "Mina", "entity_type": " Character "}, fields{"canonical_name": "Fog", "entity_type": "weather"}, fields{"canonical_name": " "}, nil},
		"world_rules":     []any{fields{"statement": "Magic costs"}, fields{}},
		"timeline_events": []any{fields{"label": "War"}, fields{"statement": "no label"}},
		"relations":       []any{fields{"subject": "Mina", "predicate": "likes", "object": "Rose"}, fields{"subject": "Mina", "relation": "likes"}, fields{"subject": "Mina", "target": "Rose"}, fields{"relation": "likes", "target": "Rose"}},
		"facts":           []any{fields{"statement": "She reads"}, "text"},
	}})
	want := []any{fields{"name": "old"}, fields{"canonical_name": "Mina", "entity_type": " Character ", "kind": "character"}, fields{"canonical_name": "Fog", "entity_type": "other", "kind": "entity"},
		fields{"statement": "Magic costs", "kind": "setting"}, fields{"label": "War", "kind": "event"},
		fields{"subject": "Mina", "predicate": "likes", "object": "Rose", "target": "Rose", "kind": "relation", "statement": "Mina likes Rose"}, fields{"statement": "She reads", "kind": "claim"}}
	if !reflect.DeepEqual(got, want) || rejected != 8 {
		t.Errorf("%d rejected: %v", rejected, got)
	}
	if got, rejected := sourceDiscoveryTypedCandidateRecords(nil); len(got) != 0 || rejected != 0 {
		t.Errorf("nothing: %v %d", got, rejected)
	}
}

func TestSourceDiscoveryCoverageAndPreview(t *testing.T) {
	kinds := map[string]string{"entity": "entities", "Character": "entities", "item": "items", "location": "locations", "faction": "factions", "setting": "settings", "event": "events", "relation": "relations", "claim": "identity", "appearance": "visual_appearance"}
	for kind, domain := range kinds {
		got := discoveryCoverageFromCandidates([]string{domain}, []map[string]any{{"kind": kind}}, []any{1}, nil, nil, true, true)
		if got["saturation"] != "coverage_saturation" || len(got["missing_domains"].([]string)) != 0 || got["domains"].([]map[string]any)[0]["candidate_count"] != 1 || got["successful_sources"] != 1 {
			t.Errorf("%s: %v", kind, got)
		}
	}
	for _, one := range []struct {
		saturated, limit bool
		want             string
	}{{true, false, "insufficient_source_coverage"}, {true, true, "operational_limit_reached"}, {false, false, "insufficient_source_coverage"}} {
		got := discoveryCoverageFromCandidates([]string{"identity", "items"}, []map[string]any{{"kind": "other"}}, nil, nil, nil, one.saturated, one.limit)
		if got["saturation"] != one.want || !reflect.DeepEqual(got["missing_domains"], []string{"items"}) || !reflect.DeepEqual(got["domains"].([]map[string]any)[1]["missing_topics"], []string{"items evidence"}) {
			t.Errorf("%+v: %v", one, got)
		}
	}

	two := func(name string) fields {
		return fields{"kind": "character", "name": name, "independent_source_count": 2}
	}
	preview := sourceDiscoveryAdmissionPreview([]map[string]any{two("Good"), two("Disputed"), two("Unsure"), {"kind": "character", "name": "Single", "independent_source_count": 1}, {"name": "None"}},
		[]map[string]any{{"candidates": []any{two("Disputed")}}}, []map[string]any{{"candidate_key": sourceCandidateLogicalKey(two("Unsure"))}})
	if !reflect.DeepEqual(preview["eligible_batch"], []any{two("Good")}) || preview["eligible_count"] != 1 || preview["exception_count"] != 2 || preview["requires_explicit_admission"] != true {
		t.Errorf("preview %v", preview)
	}
}

func TestSourceDiscoverySummaries(t *testing.T) {
	sections := []any{fields{"document_sha256": "a"}, fields{"document_sha256": "a"}, fields{"document_sha256": "b"}}
	if got := summarizeSourceDiscoveryExtraction(nil, sections); got["status"] != "skipped" || got["remaining_sections"] != 3 {
		t.Errorf("no traces: %v", got)
	}
	got := summarizeSourceDiscoveryExtraction([]map[string]any{{"processed_sections": 1, "provider": "p", "model": "m"}, {"processed_sections": 1, "accepted_candidates": 2, "provider": "q", "batch_error": " lost "}}, sections)
	if got["processed_sections"] != int64(2) || got["remaining_sections"] != 1 || got["processing_incomplete"] != true || got["batch_error"] != "lost" || got["provider"] != "p" || got["model"] != "m" || got["accepted_candidates"] != int64(2) || got["processed_document_count"] != 1 || got["remaining_document_count"] != 1 {
		t.Errorf("part: %v", got)
	}
	got = summarizeSourceDiscoveryExtraction([]map[string]any{{"processed_sections": 9}}, sections)
	if got["processed_sections"] != 3 || got["remaining_sections"] != 0 || got["processing_incomplete"] != false {
		t.Errorf("too many: %v", got)
	}
	if got = summarizeSourceDiscoveryExtraction([]map[string]any{{"processed_sections": 3, "processing_incomplete": true}}, sections); got["processing_incomplete"] != true {
		t.Errorf("incomplete: %v", got)
	}

	if got := sourceDiscoverySearchSummary(nil); got["status"] != "not_run" {
		t.Errorf("no search: %v", got)
	}
	got = sourceDiscoverySearchSummary([]map[string]any{{"diagnostics": fields{"result_count": 2, "provider": "p", "model": "m"}}, {"diagnostics": fields{"result_count": 3, "excluded_result_count": 1}}, {}})
	if want := (fields{"status": "completed", "round_count": 3, "result_count": int64(5), "approved_source_count": int64(0), "excluded_result_count": int64(1), "rewritten_source_count": int64(0), "provider": "p", "model": "m"}); !reflect.DeepEqual(got, want) {
		t.Errorf("searches: %v", got)
	}

	for text, want := range map[string]string{"critic provider configuration is required for candidate extraction": "blocked extractor_config_missing", "no fetched section candidates are available": "skipped no_fetched_sections",
		"Context deadline exceeded": "failed candidate_extraction_timeout", "broken": "failed extractor_request_failed"} {
		if got := sourceCandidateExtractionFailure(errors.New(text)); got["status"].(string)+" "+got["code"].(string) != want || got["reason"] != text {
			t.Errorf("%s: %v", text, got)
		}
	}
	if got := sourceCandidateExtractionFailure(nil); got["reason"] != "candidate extraction failed" || got["code"] != "extractor_request_failed" {
		t.Errorf("no error: %v", got)
	}
	if got := sourceCandidateExtractionFailure(context.DeadlineExceeded); got["code"] != "candidate_extraction_timeout" {
		t.Errorf("deadline: %v", got)
	}
}

func TestSourceDiscoveryInputPolicies(t *testing.T) {
	good := func() store.SourceDiscoveryInput {
		return store.SourceDiscoveryInput{WorkQuery: "Mina", AllowedSourceTypes: []string{" community_wiki "}, DomainPolicies: []store.SourceDiscoveryDomainPolicy{{Domain: "Wiki.Example.", SourceType: "community_wiki", AccessClass: "public"}},
			Sources: []store.SourceDiscoverySource{{URL: "https://wiki.example/", SourceType: "community_wiki", AccessClass: "public"}}}
	}
	for want, change := range map[string]func(*store.SourceDiscoveryInput){
		"":                                    func(*store.SourceDiscoveryInput) {},
		"work_query is required":              func(in *store.SourceDiscoveryInput) { in.WorkQuery = " " },
		`unsupported allowed source type "x"`: func(in *store.SourceDiscoveryInput) { in.AllowedSourceTypes = []string{"community_wiki", "x"} },
		"allowed_source_types is required":    func(in *store.SourceDiscoveryInput) { in.AllowedSourceTypes = nil },
		"every domain policy requires a bare DNS domain":                  func(in *store.SourceDiscoveryInput) { in.DomainPolicies[0].Domain = "https://wiki.example" },
		"domain policy must use an approved source_type and access_class": func(in *store.SourceDiscoveryInput) { in.DomainPolicies[0].AccessClass = " " },
		`source type "user_local" was not approved for this job`:          func(in *store.SourceDiscoveryInput) { in.Sources[0].SourceType = "user_local" },
		"every source requires access_class":                              func(in *store.SourceDiscoveryInput) { in.Sources[0].AccessClass = "" },
	} {
		input := good()
		change(&input)
		if got := errorString(validateSourceDiscoveryInput(input)); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	input := good()
	input.DomainPolicies[0].Domain = "."
	if validateSourceDiscoveryInput(input) == nil {
		t.Error("an empty domain passed")
	}
	input = good()
	input.DomainPolicies[0].SourceType = "user_local"
	if validateSourceDiscoveryInput(input) == nil {
		t.Error("a policy for a type that is not allowed passed")
	}
}

func TestDiscoverySourcesFromResults(t *testing.T) {
	results := []sourceSearchProviderResult{{URL: " "}, {URL: "http://%zz/"}, {URL: "https://a.wiki.example/1"}, {URL: "https://a.wiki.example/1"}, {URL: "https://Wiki.Example./2"}, {URL: "https://refused.wiki.example/"}, {URL: "https://other.example/"}}
	in := store.SourceDiscoveryInput{DomainPolicies: []store.SourceDiscoveryDomainPolicy{{Domain: " Wiki.Example. ", SourceType: "official_primary", AccessClass: "open", PolicyConfirmed: true},
		{Domain: "refused.wiki.example", SourceType: "official_primary", AccessClass: "open"}, {Domain: " "}}}
	got, unmatched := providerSourcesFromResults(in, results)
	want := []store.SourceDiscoverySource{{URL: "https://a.wiki.example/1", SourceType: "official_primary", AccessClass: "open", PolicyConfirmed: true}, {URL: "https://Wiki.Example./2", SourceType: "official_primary", AccessClass: "open", PolicyConfirmed: true}}
	if !reflect.DeepEqual(got, want) || unmatched != 5 {
		t.Errorf("%d %+v", unmatched, got)
	}
	got, unmatched = providerSourcesFromResults(store.SourceDiscoveryInput{}, results)
	if len(got) != 4 || unmatched != 3 || got[3] != (store.SourceDiscoverySource{URL: "https://other.example/", SourceType: "community_wiki", AccessClass: "public_web", PolicyConfirmed: true}) {
		t.Errorf("without rules: %d %+v", unmatched, got)
	}
	for want, in := range map[string]store.SourceDiscoveryInput{
		"Tale wiki": {WorkTitle: " Tale ", WorkQuery: "tale", OriginalTitle: "TALE", WorkType: "Other"}, "query original novel wiki": {WorkQuery: "query", OriginalTitle: "original", WorkType: " novel "},
		"Tale query original wiki": {WorkTitle: "Tale", WorkQuery: " query ", OriginalTitle: "original", WorkType: "custom"}, " wiki": {},
	} {
		if got := sourceDiscoverySearchQuery(in); got != want {
			t.Errorf("query %q, want %q", got, want)
		}
	}
	found := parseClaudeNativeSourceSearchResults(map[string]any{"content": []any{map[string]any{"type": "text", "citations": []any{map[string]any{"url": "https://a.example/", "title": "A"}, 3}}, 4}})
	if !reflect.DeepEqual(found, []sourceSearchProviderResult{{URL: "https://a.example/", Title: "A"}}) {
		t.Errorf("citations %+v", found)
	}
}

func TestDiscoverySourcesAndAddresses(t *testing.T) {
	got := sourceDiscoverySourcesFromObservations([]any{fields{"final_url": "https://A.example"}, fields{"final_url": "https://a.example/#part"}, fields{"requested_url": "https://b.example/x", "source_type": "official_primary", "access_class": "open"}, fields{}, nil})
	want := []store.SourceDiscoverySource{{URL: "https://A.example", SourceType: "discovered_public", AccessClass: "public_web", PolicyConfirmed: true}, {URL: "https://b.example/x", SourceType: "official_primary", AccessClass: "open", PolicyConfirmed: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sources %+v", got)
	}
	for raw, want := range map[string]string{"https://A.Example": "https://a.example/", "https://a.example/x#y": "https://a.example/x", "": "", "/x": "", "http://%zz/": ""} {
		if got := canonicalDiscoveryURL(raw); got != want {
			t.Errorf("%q: %q", raw, got)
		}
	}
	queue := uniqueSourceDiscoveryFrontier([]map[string]any{{"query": " Mina ", "why": "x"}, {"query": "mina"}, {"query": "SEEN"}, {"query": " "}, {}}, map[string]bool{"seen": true})
	if !reflect.DeepEqual(queue, []map[string]any{{"query": " Mina ", "why": "x", "state": "pending"}}) {
		t.Errorf("queue %v", queue)
	}
	for url, want := range map[string]string{"https://ko.wiki.example/": "ko", "https://site.kr/": "ko", "https://site.co.jp/": "ja", "https://ja.a.example/": "ja", "https://de.wiki.example/": "de", "https://a.co.uk/": "uk", "https://wiki.example/": "ko", "%zz": "ko"} {
		if got := sourceSearchResultLocale(sourceSearchProviderResult{URL: url, Title: "미나"}); got != want {
			t.Errorf("%s: %q, want %q", url, got, want)
		}
	}
	if got := sourceSearchResultURLs([]sourceSearchProviderResult{{URL: " a "}, {}, {URL: "b"}}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("addresses %q", got)
	}
}

func TestDiscoverySectionOrderAndText(t *testing.T) {
	names := func(sections []any) (out []string) {
		for _, one := range sections {
			out = append(out, stringFromMap(one.(fields), "n"))
		}
		return out
	}
	sections := []any{}
	for _, one := range []string{"p p", "caption caption", "figure figcaption", "cell table_cell", "th th", "head h2", "heading heading"} {
		name, kind, _ := strings.Cut(one, " ")
		section := fields{"n": name, "excerpt": "same words", "section_kind": kind}
		if kind == "h2" || kind == "th" || kind == "figcaption" {
			section = fields{"n": name, "excerpt": "same words", "locator": fields{"type": kind}}
		}
		sections = append(sections, section)
	}
	if got := names(prioritizeDiscoverySections(sections)); !reflect.DeepEqual(got, []string{"head", "heading", "cell", "th", "caption", "figure", "p"}) {
		t.Errorf("order %v", got)
	}
	rare := []any{fields{"n": "common", "excerpt": "a words words"}, fields{"n": "empty"}, fields{"n": "rare", "excerpt": "words unique"}}
	if got := names(prioritizeDiscoverySections(rare)); !reflect.DeepEqual(got, []string{"rare", "common", "empty"}) {
		t.Errorf("rare words first: %v", got)
	}
	if got := prioritizeDiscoverySections(rare[:1]); len(got) != 1 {
		t.Errorf("one: %v", got)
	}
	if discoverySectionSignature(fields{"excerpt": " ?! "}) != "" || discoverySectionSignature(fields{"excerpt": "Mina, 미나!"}) != discoverySectionSignature(fields{"excerpt": " mina 미나"}) || discoverySectionSignature(fields{"excerpt": "a"}) == discoverySectionSignature(fields{"excerpt": "b"}) {
		t.Error("signatures")
	}
	if got := boundedDiscoveryText(" \n "); got != "" {
		t.Errorf("blank: %q", got)
	}
	if got := boundedDiscoveryText(strings.Repeat("가", 801)); got != strings.Repeat("가", 800) {
		t.Errorf("%d characters", len([]rune(got)))
	}
	if got := discoveryTextChunks("a  bcd", 2); !reflect.DeepEqual(got, []string{"a ", "bc", "d"}) {
		t.Errorf("parts %q", got)
	}
	if got := discoveryTextChunks("abc", 0); !reflect.DeepEqual(got, []string{"abc"}) {
		t.Errorf("no limit %q", got)
	}
}
