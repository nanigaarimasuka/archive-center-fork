package httpapi

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func silent(map[string]any) {}

// stages collects what a job tells of its progress.
func stages(out *[]string) adminJobProgressFunc {
	return func(p map[string]any) {
		if chunk, given := p["chunk"]; given && chunk != p["processed"].(int)+1 {
			*out = append(*out, fmt.Sprint("wrong chunk ", chunk))
		}
		*out = append(*out, fmt.Sprint(p["stage"], " ", p["processed"], "/", p["candidate_count"], " ", p["progress_percent"]))
	}
}

func node(id, status string) store.ReferenceTimelineNode {
	return store.ReferenceTimelineNode{NodeID: id, WorkID: "w1", ContinuityID: "c1", NodeKey: "key " + id, Label: "Label " + id, NodeKind: "event", ReviewStatus: status, MetadataJSON: `{"evidence_excerpt": "seen ` + id + `"}`}
}

func TestLibraryBrowseShowsEveryRecordOnce(t *testing.T) {
	st := newBrokenLibrary(nil)
	twin := func(id, source string) store.ReferenceEntity {
		return store.ReferenceEntity{WorkID: "w1", EntityID: id, EntityType: " Character", CanonicalName: "MINA  Park", ReviewStatus: "approved", ReviewSource: source}
	}
	st.entities = []store.ReferenceEntity{twin("e1", ""), twin("e2", "user_restore"), twin("e3", "user_edit"),
		{WorkID: "w1", EntityID: "e4", EntityType: "item", CanonicalName: "mina park", ReviewStatus: "approved"},
		{WorkID: "w1", EntityID: "e5", ReviewStatus: "rejected", ReviewSource: "user_excluded"}, {WorkID: "w1", EntityID: "e6", ReviewStatus: "pending"}}
	for _, one := range []struct{ id, branch, source string }{{"n1", "main", ""}, {"n2", "MAIN ", "user_edit"}, {"n3", "side", ""}} {
		st.timeline = append(st.timeline, store.ReferenceTimelineNode{WorkID: "w1", NodeID: one.id, NodeKey: "start", BranchKey: one.branch, Label: one.id, ReviewStatus: "approved", ReviewSource: one.source})
	}
	st.timeline = append(st.timeline, store.ReferenceTimelineNode{WorkID: "w1", NodeID: "n4", ReviewStatus: "rejected", ReviewSource: "user_excluded"})
	claim := func(id, kind, subject, text, source string) store.ReferenceClaim {
		return store.ReferenceClaim{WorkID: "w1", ClaimID: id, ClaimType: kind, SubjectEntityID: subject, ClaimText: text, ReviewStatus: "approved", ReviewSource: source, MetadataJSON: `{"fact_key": " Age "}`}
	}
	st.claims = []store.ReferenceClaim{claim("k1", "rule", "e1", "She is 20.", ""), claim("k2", " RULE", "e1 ", "she  is 20.", "user_edit"), claim("k3", "rule", "e1", "She is 21.", ""), claim("k4", "rule", "e2", "She is 20.", "")}
	st.claims = append(st.claims, store.ReferenceClaim{WorkID: "w1", ClaimID: "k5", ReviewStatus: "rejected", ReviewSource: "user_excluded"})
	st.documents = []store.ReferenceDocument{{DocumentID: "d1", WorkID: "w1", RawText: "가나다"}}
	_, call := libraryServer(st)
	for range 20 {
		code, answer := call("GET", "works/w1/library", "")
		ids := func(list any, key string) (out []string) {
			for _, item := range sliceMapFromAny(list) {
				out = append(out, stringFromMap(item, key))
			}
			return out
		}
		got := fmt.Sprint(ids(answer["timeline"], "node_id"), ids(answer["entities"], "entity_id"), ids(answer["claims"], "claim_id"), answer["count"], answer["type_counts"])
		if want := "[n2 n3] [e2 e4] [k2 k3 k4] 7 map[claims:3 entities:2 entity_character:1 entity_item:1 timeline:2]"; code != 200 || got != want {
			t.Fatalf("%d got  %s\nwant %s", code, got, want)
		}
		if order := sliceMapFromAny(answer["timeline"]); order[0]["display_order"] != 1.0 || order[1]["display_order"] != 2.0 {
			t.Errorf("%v", order)
		}
		out, waiting := mapFromAny(answer["excluded"]), mapFromAny(answer["pending"])
		if out["count"] != 3.0 || !slices.Equal(ids(out["claims"], "claim_id"), []string{"k5"}) || !slices.Equal(ids(out["timeline"], "node_id"), []string{"n4"}) || !slices.Equal(ids(out["entities"], "entity_id"), []string{"e5"}) || waiting["count"] != 1.0 || !slices.Equal(ids(waiting["entities"], "entity_id"), []string{"e6"}) {
			t.Errorf("%v %v", out, waiting)
		}
		found := mapFromAny(answer["diagnostics"])
		groups := []string{}
		for _, group := range append(sliceMapFromAny(found["duplicate_groups"]), sliceMapFromAny(found["conflict_groups"])...) {
			groups = append(groups, fmt.Sprintf("%v%v%v", group["label"], group["ids"], group["count"]))
		}
		if want := []string{"she  is 20.[k1 k2]2", "MINA  Park[e1 e2 e3]3", "n2[n1 n2]2", "<nil>[k1 k2 k3]3"}; !slices.Equal(groups, want) || found["duplicate_count"] != 3.0 || found["conflict_count"] != 1.0 || found["user_locked_count"] != 4.0 {
			t.Fatalf("%q %v", groups, found)
		}
		if docs := sliceMapFromAny(answer["documents"]); len(docs) != 1 || docs[0]["raw_text_length"] != 3.0 || docs[0]["raw_text"] != nil {
			t.Errorf("%v", docs)
		}
	}
}

func TestLibraryDocumentTitles(t *testing.T) {
	page := "<html><head><title>  The \n Page </title></head><body><p>x</p></body></html>"
	for want, doc := range map[string]store.ReferenceDocument{
		"given":        {ProvenanceJSON: `{"document_title": " ", "title": " given ", "filename": "f"}`, RawText: page},
		"The Page":     {RawText: page, SourceURI: "https://a.example/x"},
		"Typed":        {ProvenanceJSON: `{"media_type": " Text/HTML "}`, RawText: "<h1>Typed</h1>"},
		"last part":    {SourceURI: "https://a.example/wiki/last_part/", RawText: "<html>" + strings.Repeat("<div>", 600)},
		"가":            {SourceURI: "https://a.example/%EA%B0%80", ProvenanceJSON: "broken"},
		"a.example":    {SourceURI: "https://a.example:80/__", RawText: "<html><body><p>no title</p></body></html>"},
		"b.example":    {SourceURI: " https://b.example "},
		"입력 문서":        {SourceURI: "file.txt"},
		"입력 문서 ":       {SourceURI: "http://:80/"},
		"far down.htm": {RawText: "<html>" + strings.Repeat(" ", 256<<10) + "<title>Too late</title>", SourceURI: "https://a.example/far_down.htm"},
	} {
		if got := referenceDocumentTitle(doc); got != strings.TrimSpace(want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := compactReferenceDocumentTitle(strings.Repeat("가", 241)); got != strings.Repeat("가", 240) {
		t.Errorf("%d runes", len([]rune(got)))
	}
}

func TestLibraryMetadataThatIsMissingOrBroken(t *testing.T) {
	for raw, want := range map[string]string{"": "false||", "[]": "false||", `{"k": null}`: "false||", `{"k": "true"}`: "false|true|", ` {"k": true, "evidence_excerpt": "e"}`: "true|true|e", `{"k": 5}`: "false|5|"} {
		if got := fmt.Sprint(referenceMetadataBool(raw, "k"), "|", referenceMetadataString(raw, "k"), "|", referenceMetadataEvidence(raw)); got != want {
			t.Errorf("%s: %s", raw, got)
		}
	}
	if got := splitReferenceDocument(strings.Repeat("가", 16001), 0); len(got) != 2 || got[1] != "가" {
		t.Errorf("%d parts", len(got))
	}
	if got := splitReferenceDocument("가나다", 2); !slices.Equal(got, []string{"가나", "다"}) {
		t.Errorf("%q", got)
	}
}

func TestLibraryExtractionText(t *testing.T) {
	for raw, want := range map[string]string{
		"plain <p>text</p>":                       "plain <p>text</p>",
		"<html><h1>Top</h1><p>One</p>":            "[Top] [heading] Top\n[Top] [prose] One\n",
		"<!DOCTYPE html><p>One</p>":               "[prose] One\n",
		"<html>" + strings.Repeat("<div>", 600):   "error",
		strings.Repeat("x", 1001) + "<html> late": strings.Repeat("x", 1001) + "<html> late",
	} {
		got, err := referenceDocumentExtractionText(raw)
		if err != nil {
			got += "error"
		}
		if got != want {
			t.Errorf("%.50s: %q %v", raw, got, err)
		}
	}
}

func extractionLibrary(text string, failFrom map[string]int) (*Server, *brokenLibrary, *store.ReferenceDocument) {
	st := newBrokenLibrary(failFrom)
	st.documents = []store.ReferenceDocument{{DocumentID: "d1", WorkID: "w1", ContinuityID: "c1", RawText: text, SourceURI: "https://a.example"}}
	return &Server{Store: st}, st, &st.documents[0]
}

const oneEntity = `{"entities": [{"canonical_name": "Mina", "evidence_excerpt": "Mina"}]}`

func TestLibraryExtractionReportsEachPart(t *testing.T) {
	cfg := completeTurnExtractionConfig{Critic: discoveryCritic(t)}
	two := "Mina" + strings.Repeat(".", 8000)
	for name, tc := range map[string]struct {
		text     string
		failFrom map[string]int
		answers  []string
		err      string
		said     string
		warnings string
	}{
		"no text":          {" ", nil, nil, "reference_document_raw_text_missing", "", ""},
		"unreadable page":  {"<html>" + strings.Repeat("<div>", 600), nil, nil, "html", "", ""},
		"cannot start":     {"x", map[string]int{"status extracting": 1}, nil, "disk full", "", ""},
		"cannot end":       {"x", map[string]int{"status parsed": 1}, []string{criticAnswer("{}")}, "disk full", "status extracting", ""},
		"all well":         {two, nil, []string{criticAnswer(oneEntity), criticAnswer("{}")}, "", "status extracting,status parsed", ""},
		"one part lost":    {two, nil, []string{"lost", criticAnswer(`{"warnings": ["unclear"]}`)}, "", "status extracting,status parsed_with_warnings", "chunk 1: |unclear"},
		"one part unsaved": {two, map[string]int{"save entity": 1}, []string{criticAnswer(oneEntity), criticAnswer("{}")}, "", "status extracting,status parsed_with_warnings", "chunk 1 save: disk full"},
		"all lost":         {two, nil, []string{"lost", "200 {}"}, "reference_extraction_all_chunks_failed", "status extracting,status failed", "chunk 1: |chunk 2: "},
		"all lost, silent": {"x", map[string]int{"status failed": 1}, []string{"lost"}, "reference_extraction_all_chunks_failed\ndisk full", "status extracting", "chunk 1: "},
	} {
		t.Run(name, func(t *testing.T) {
			srv, st, doc := extractionLibrary(tc.text, tc.failFrom)
			asked := answerWith(t, tc.answers...)
			told := []string{}
			result, err := srv.runReferenceExtractionJob(context.Background(), st, doc, cfg, false, stages(&told))
			if (err == nil) != (tc.err == "") || !strings.Contains(errorString(err), tc.err) || strings.Join(st.said, ",") != tc.said {
				t.Fatalf("%v, saved %q", err, st.said)
			}
			warnings := stringSliceFromAny(result["warnings"])
			want := []string{}
			if tc.warnings != "" {
				want = strings.Split(tc.warnings, "|")
			}
			if !slices.EqualFunc(warnings, want, strings.HasPrefix) {
				t.Errorf("warnings %q", warnings)
			}
			if name != "all well" {
				return
			}
			if want := []string{"critic_extract 0/2 0", "critic_extract 1/2 50", "pending_review 2/2 100"}; !slices.Equal(told, want) {
				t.Errorf("%q", told)
			}
			if want := (map[string]any{"status": "parsed", "document_id": "d1", "counts": map[string]int{"timeline": 0, "entities": 1, "claims": 0}, "warnings": []string{}, "auto_review": map[string]any(nil),
				"vector_index": map[string]any{"status": "skipped", "reason": "manual_approval_required"}, "pending_review": 1}); !reflect.DeepEqual(result, want) {
				t.Errorf("%v", result)
			}
			if prompt := jsonText(t, (*asked)[1].body); !strings.Contains(prompt, `Chunk: 2/2`) || !strings.Contains(prompt, `Document: https://a.example`) {
				t.Errorf("%.300s", prompt)
			}
		})
	}
}

func TestLibraryExtractionThatIsStopped(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	srv, st, doc := extractionLibrary("Mina"+strings.Repeat(".", 8000), nil)
	answerWith(t, criticAnswer(oneEntity), "lost")
	_, err := srv.runReferenceExtractionJob(ctx, st, doc, completeTurnExtractionConfig{Critic: discoveryCritic(t)}, false, func(p map[string]any) {
		if p["processed"] == 1 {
			stop()
		}
	})
	if !errors.Is(err, context.Canceled) || strings.Join(st.said, ",") != "status extracting,status failed" || len(st.entities) != 1 {
		t.Errorf("%v %v %v", err, st.said, st.entities)
	}
}

func TestLibraryExtractionWithReview(t *testing.T) {
	cfg := completeTurnExtractionConfig{Critic: discoveryCritic(t)}
	srv, st, doc := extractionLibrary("Mina", nil)
	st.timeline = []store.ReferenceTimelineNode{node("n1", "approved"), node("n2", "approved")}
	answerWith(t, criticAnswer(oneEntity), criticAnswer(`{"decisions": []}`), criticAnswer(`{"ordered_ids": ["n2", "n1"]}`))
	result, err := srv.runReferenceExtractionJob(context.Background(), st, doc, cfg, true, silent)
	if err != nil || result["status"] != "parsed" || result["pending_review"] != 1 || mapFromAny(result["auto_review"])["status"] != "completed" || st.timeline[1].Ordinal != 10 {
		t.Errorf("%v %v", result, err)
	}
	// A page of which nothing is left asks nobody.
	srv, st, doc = extractionLibrary("<html><body><nav>Home</nav></body></html>", nil)
	answerWith(t)
	result, err = srv.runReferenceExtractionJob(context.Background(), st, doc, cfg, true, silent)
	if err != nil || result["status"] != "parsed" || result["pending_review"] != 0 || len(result["auto_review"].(map[string]any)) != 0 {
		t.Errorf("nothing to read: %v %v", result, err)
	}
	// Whatever was found waits for a review.
	srv, st, doc = extractionLibrary("Mina found the key", nil)
	answerWith(t, criticAnswer(`{"entities": [{"canonical_name": "Mina", "evidence_excerpt": "Mina"}], "timeline": [{"node_key": "key_found", "label": "The key is found", "evidence_excerpt": "Mina found the key"}], "claims": [{"subject": "Mina", "predicate": "found", "object": "key", "claim_text": "Mina found the key", "temporal_scope": "timeless", "evidence_excerpt": "Mina found the key"}]}`))
	result, err = srv.runReferenceExtractionJob(context.Background(), st, doc, cfg, false, silent)
	if want := map[string]int{"timeline": 1, "entities": 1, "claims": 1}; err != nil || result["pending_review"] != 3 || !reflect.DeepEqual(result["counts"], want) {
		t.Errorf("three to review: %v %v", result, err)
	}
	// The review fails, then the order: the extraction itself is kept.
	srv, st, doc = extractionLibrary("Mina", nil)
	st.timeline = []store.ReferenceTimelineNode{node("n1", "approved"), node("n2", "approved")}
	answerWith(t, criticAnswer(oneEntity), "lost", "lost")
	result, err = srv.runReferenceExtractionJob(context.Background(), st, doc, cfg, true, silent)
	warnings := stringSliceFromAny(result["warnings"])
	if err != nil || result["status"] != "parsed_with_warnings" || result["pending_review"] != 1 || mapFromAny(result["auto_review"])["status"] != "failed" ||
		!slices.EqualFunc(warnings, []string{"automatic review: ", "timeline chronology normalization: "}, strings.HasPrefix) {
		t.Errorf("%v %v", result, err)
	}
}

func TestLibraryReviewRecommendsOnly(t *testing.T) {
	st := newBrokenLibrary(nil)
	srv := &Server{Store: st}
	run := func() (map[string]any, error) {
		return srv.runReferenceAutoReviewJob(context.Background(), st, "w1", "c1", discoveryCritic(t), silent)
	}
	result, err := run()
	if err != nil || result["status"] != "completed" || result["remaining_pending"] != 0 {
		t.Errorf("nothing to review: %v %v", result, err)
	}
	st.timeline = []store.ReferenceTimelineNode{node("n1", "pending"), node("n2", "approved")}
	st.entities = []store.ReferenceEntity{{EntityID: "e1", WorkID: "w1", ContinuityID: "c1", EntityType: "item", CanonicalName: "Key", DescriptionText: "old", ReviewStatus: "pending"}, {EntityID: "e2", WorkID: "w1", ContinuityID: "c1", CanonicalName: "Door", ReviewStatus: "approved"}}
	for i := range 50 {
		st.claims = append(st.claims, store.ReferenceClaim{ClaimID: fmt.Sprint("k", i), WorkID: "w1", ContinuityID: "c1", ClaimType: "rule", KnowledgeScope: "public_world", ClaimText: "text", EvidenceExcerpt: "seen", TemporalScope: "timeless", Confidence: 0.5, ReviewStatus: "pending", MetadataJSON: `{"fact_key": "f"}`})
	}
	st.claims = append(st.claims, store.ReferenceClaim{ClaimID: "old", WorkID: "w1", ContinuityID: "c1", ReviewStatus: "approved"})
	first := `{"decisions": [{"kind": " timeline ", "id": " n1 ", "decision": " Approve ", "reason": " good "}, {"kind": "timeline", "id": "n1", "decision": "reject"}, {"kind": "entity", "id": "e1", "decision": "approved"},
		{"kind": "claim", "id": "k0", "decision": "reject"}, {"kind": "claim", "id": "k1", "decision": "burn"}, {"kind": "claim", "id": "k49", "decision": "approved"}, {"kind": "entity", "id": "k0", "decision": "approved"}, "text"]}`
	asked := answerWith(t, criticAnswer(first), criticAnswer(`{"decisions": [{"kind": "claim", "id": "k49", "decision": "approved"}]}`))
	result, err = run()
	if want := (map[string]any{"status": "completed", "mode": "recommendation_only", "approved": 0, "rejected": 0, "recommended_approved": 2, "recommended_rejected": 1, "recommended_pending": 1, "invalid_decisions": 5,
		"remaining_pending": 52, "vector_index": map[string]any{"status": "skipped", "reason": "manual_approval_required"}}); err != nil || !reflect.DeepEqual(result, want) {
		t.Errorf("%v %v", result, err)
	}
	if want := []referenceReviewCall{{"w1", "timeline", "n1", "pending", "machine_recommended_approved", "good"}, {"w1", "entity", "e1", "pending", "machine_recommended_pending", ""},
		{"w1", "claim", "k0", "pending", "machine_recommended_rejected", ""}, {"w1", "claim", "k49", "pending", "machine_recommended_approved", ""}}; !reflect.DeepEqual(st.reviews, want) {
		t.Errorf("%+v", st.reviews)
	}
	prompt := stringFromMap(mapFromAny(sliceFromAny((*asked)[0].body["messages"])[1]), "content")
	for _, part := range []string{`{"kind":"timeline","id":"n1","title":"Label n1","detail":"key n1 / event","evidence_excerpt":"seen n1"}`, `{"kind":"entity","id":"e1","title":"Key","detail":"item / old"}`,
		`{"kind":"claim","id":"k47","title":"text","detail":"rule / public_world","evidence_excerpt":"seen","temporal_scope":"timeless","confidence":0.5,"fact_key":"f"}]`,
		`[{"kind":"timeline","id":"n2",`, `{"kind":"entity","id":"e2","title":"Door","detail":" / "},{"kind":"claim","id":"old","title":"","detail":" / "}]`} {
		if !strings.Contains(prompt, part) {
			t.Errorf("prompt without %s", part)
		}
	}
	// The second part fails: the first one is told of.
	answerWith(t, criticAnswer(first), "lost")
	if result, err = run(); err == nil || fmt.Sprint(result["recommended_approved"], result["recommended_rejected"], result["recommended_pending"], result["remaining_pending"]) != "1 1 1 52" {
		t.Errorf("%v %v", result, err)
	}
}

func TestLibraryJobsTellOfTheStore(t *testing.T) {
	order := criticAnswer(`{"ordered_ids": ["n1", "n2"]}`)
	decided := criticAnswer(`{"decisions": [{"kind": "timeline", "id": "n3", "decision": "pending"}]}`)
	for failing, answer := range map[string]string{"review timeline 1": "", "review entities 1": "", "review claims 1": "", "review timeline 2": "", "review entities 2": "", "review claims 2": "",
		"review timeline 3": decided, "review review 1": decided, "order timeline 1": "", "order order 1": order} {
		t.Run(failing, func(t *testing.T) {
			part := strings.Fields(failing)
			st := newBrokenLibrary(map[string]int{part[1]: intFromAny(part[2], 0)})
			st.timeline = []store.ReferenceTimelineNode{node("n1", "approved"), node("n2", "approved"), node("n3", "pending")}
			if answer != "" {
				answerWith(t, answer)
			}
			srv := &Server{Store: st}
			run := srv.runReferenceAutoReviewJob
			if part[0] == "order" {
				run = srv.runReferenceTimelineChronologyJob
			}
			if result, err := run(context.Background(), st, "w1", "c1", discoveryCritic(t), silent); result != nil || !errors.Is(err, st.err) {
				t.Errorf("%v %v", result, err)
			}
		})
	}
}

func TestLibraryTimelineOrder(t *testing.T) {
	st := newBrokenLibrary(nil)
	srv := &Server{Store: st}
	st.timeline = []store.ReferenceTimelineNode{node("n1", "approved"), node("n9", "pending")}
	run := func(told *[]string) (map[string]any, error) {
		return srv.runReferenceTimelineChronologyJob(context.Background(), st, "w1", "c1", discoveryCritic(t), stages(told))
	}
	told := []string{}
	if result, err := run(&told); err != nil || !reflect.DeepEqual(result, map[string]any{"status": "completed", "updated": 1, "ordered_ids": []string{"n1"}, "unresolved_ids": []string{}}) || len(told) > 0 {
		t.Errorf("%v %v", result, err)
	}
	st.timeline = append(st.timeline, node("n2", "approved"), node("n3", "approved"))
	st.timeline[2].ParentNodeID, st.timeline[2].Ordinal = "n1", 7
	asked := answerWith(t, criticAnswer(`{"ordered_ids": [" n3 ", "n1", "n3", "n9", "zz"], "unresolved_ids": ["n1", "n2"], "duplicate_groups": [{"ids": ["n1", "n3"]}], "notes": ["note"]}`))
	result, err := run(&told)
	if want := (map[string]any{"status": "completed", "updated": 3, "ordered_ids": []string{"n3", "n1", "n2"}, "unresolved_ids": []string{"n1", "n2"},
		"duplicate_groups": []any{map[string]any{"ids": []any{"n1", "n3"}}}, "conflict_groups": sliceFromAny(nil), "notes": []string{"note"}}); err != nil || !reflect.DeepEqual(result, want) {
		t.Errorf("%#v %v", result, err)
	}
	if want := []string{"critic_timeline_chronology 0/3 10", "apply_timeline_chronology 3/3 80", "timeline_chronology_complete 3/3 100"}; !slices.Equal(told, want) {
		t.Errorf("%q", told)
	}
	prompt := stringFromMap(mapFromAny(sliceFromAny((*asked)[0].body["messages"])[1]), "content")
	if part := `{"id":"n2","label":"Label n2","node_key":"key n2","node_kind":"event","parent_node_id":"n1","evidence_excerpt":"seen n2","current_order":7}`; !strings.Contains(prompt, part) {
		t.Errorf("%s", prompt)
	}
	answerWith(t, "lost")
	if result, err := run(&told); result != nil || err == nil {
		t.Errorf("%v %v", result, err)
	}
}

// Of records said twice the first one counts, unless the user wrote another.
func TestLibraryRecordsSaidTwice(t *testing.T) {
	for sources, want := range map[string]string{"ai ai": "first", "ai user_edit": "second", "user_edit ai": "first", "user_edit user_add": "first"} {
		first, second, _ := strings.Cut(sources, " ")
		nodes := dedupeReferenceTimeline([]store.ReferenceTimelineNode{{BranchKey: " Main", NodeKey: "A", ReviewSource: first, Label: "first"}, {BranchKey: "main", NodeKey: " a ", ReviewSource: second, Label: "second"}, {BranchKey: "other", NodeKey: "a"}})
		if len(nodes) != 2 || nodes[0].Label != want {
			t.Errorf("%s: %+v", sources, nodes)
		}
		claims := dedupeReferenceClaims([]store.ReferenceClaim{{ClaimType: "Fact", ClaimText: "x", ReviewSource: first, ClaimID: "first"}, {ClaimType: " fact ", ClaimText: " X ", ReviewSource: second, ClaimID: "second"}, {ClaimType: "fact", ClaimText: "x", SubjectEntityID: "e"}})
		if len(claims) != 2 || claims[0].ClaimID != want {
			t.Errorf("%s: %+v", sources, claims)
		}
	}
}

func TestLibraryAsksForTheLengthThatIsSet(t *testing.T) {
	for _, tc := range []struct{ tokens, completion, want int64 }{{3000, 0, 3000}, {3000, 9000, 9000}, {3000, 2000, 3000}} {
		cfg := discoveryCritic(t)
		cfg.Endpoint = "https://critic.example/v1/responses" // takes one limit for thoughts and answer
		cfg.MaxTokens, cfg.MaxCompletionTokens = tc.tokens, tc.completion
		asked := answerWith(t, `200 {"status": "completed", "output_text": "{\"a\": 1}"}`)
		if got, err := askReferenceLLM(context.Background(), cfg, "system", "user"); err != nil || got["a"] != 1.0 {
			t.Errorf("%v %v", got, err)
		}
		if got := (*asked)[0].body["max_output_tokens"]; got != float64(tc.want) {
			t.Errorf("%+v: %v", tc, (*asked)[0].body)
		}
	}
}
