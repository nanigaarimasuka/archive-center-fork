package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// saved gives what the model found to the saver.
func saved(t *testing.T, st *brokenLibrary, source, found string) (map[string]int, []string, error) {
	t.Helper()
	parsed := map[string]any{}
	if err := json.Unmarshal([]byte(found), &parsed); err != nil {
		t.Fatal(err)
	}
	return saveReferenceExtractionCandidates(context.Background(), st, &store.ReferenceDocument{DocumentID: "d1", WorkID: "w1", ContinuityID: "c1"}, parsed, source, 3)
}

func TestExtractionTellsOfTheStore(t *testing.T) {
	found := `{"timeline": [{"node_key": "a", "label": "A"}], "entities": [{"canonical_name": "Mina"}], "claims": [{"claim_text": "text"}]}`
	for method, want := range map[string]string{"timeline": "0 0 0", "entities": "0 0 0", "aliases": "0 0 0", "claims": "0 0 0", "save node": "0 0 0", "save entity": "1 0 0", "save claim": "1 1 0", "knowers": "1 1 0"} {
		st := newBrokenLibrary(map[string]int{method: 1})
		st.entities = []store.ReferenceEntity{{WorkID: "w1", ContinuityID: "c1", EntityID: "e0", CanonicalName: "Old"}}
		counts, _, err := saved(t, st, "", found)
		if got := fmt.Sprint(counts["timeline"], counts["entities"], counts["claims"]); err != st.err || got != want {
			t.Errorf("%s: %s %v", method, got, err)
		}
	}
	counts, warnings, err := saved(t, newBrokenLibrary(nil), "", `{"timeline": [{"node_key": "a"}, {"label": "A"}, "x", null], "entities": [{}, 5], "claims": [{"claim_text": " "}, []], "warnings": ["w"]}`)
	if err != nil || fmt.Sprint(counts) != "map[claims:0 entities:0 timeline:0]" || !slices.Equal(warnings, []string{"w"}) {
		t.Errorf("%v %v %v", counts, warnings, err)
	}
	if counts, warnings, err = saved(t, newBrokenLibrary(nil), "", `{"timeline": "x", "entities": {}, "claims": null}`); err != nil || len(warnings) != 0 || counts["claims"] != 0 {
		t.Errorf("%v %v %v", counts, warnings, err)
	}
}

// One key can stand for an event in several branches.
func TestExtractionKeepsTheBranchesApart(t *testing.T) {
	st := newBrokenLibrary(nil)
	st.timeline = []store.ReferenceTimelineNode{{WorkID: "w1", ContinuityID: "c1", NodeID: "main-end", NodeKey: "End", BranchKey: "main"}, {WorkID: "w1", ContinuityID: "c1", NodeID: "main-start", NodeKey: "start"}}
	counts, _, err := saved(t, st, "", `{"timeline": [{"node_key": "end", "label": "Bad end", "branch_key": "side", "parent_node_key": "START"}, {"node_key": "END", "label": "Good end", "branch_key": " "}],
		"claims": [{"claim_text": "one", "branch_key": "side", "valid_from_node_key": "start", "valid_to_node_key": "end"}, {"claim_text": "two", "valid_from_node_key": "end", "reveal_from_node_key": "lost"}]}`)
	if err != nil || counts["timeline"] != 2 {
		t.Fatalf("%v %v", counts, err)
	}
	side, good := st.timeline[2], st.timeline[3]
	if side.NodeID == "main-end" || side.NodeID != referenceStableID("timeline", "w1", "c1", "side", "end") || side.ParentNodeID != "main-start" || good.NodeID != "main-end" || good.BranchKey != "main" {
		t.Errorf("%+v\n%+v", side, good)
	}
	if one := st.claims[0]; one.ValidFromNodeID != "main-start" || one.ValidToNodeID != side.NodeID || one.BranchKey != "side" {
		t.Errorf("%+v", one)
	}
	if two := st.claims[1]; two.ValidFromNodeID != "main-end" || two.ValidToNodeID+two.RevealFromNodeID != "" {
		t.Errorf("%+v", two)
	}
}

// The database refuses an event whose parent it does not have yet.
func TestExtractionSavesParentsFirst(t *testing.T) {
	id := func(key string) string { return referenceStableID("timeline", "w1", "c1", "main", key) }
	item := func(key, parent string) string {
		return fmt.Sprintf(`{"node_key": %q, "label": "L", "parent_node_key": %q}`, key, parent)
	}
	for name, tc := range map[string]struct {
		items []string
		want  []string
		warn  int
	}{
		"backwards": {[]string{item("c", "b"), item("b", "a"), item("a", "")}, []string{"a<", "b<a", "c<b"}, 0},
		"itself":    {[]string{item("a", "a"), item("b", "unknown")}, []string{"a<", "b<"}, 0},
		"circle":    {[]string{item("c", "b"), item("a", "b"), item("b", "a")}, []string{"b<", "c<b", "a<b"}, 1},
		"twice":     {[]string{item("a", ""), item("b", "a"), item("a", "")}, []string{"a<", "b<a", "a<"}, 0},
	} {
		st := newBrokenLibrary(nil)
		counts, warnings, err := saved(t, st, "", `{"timeline": [`+strings.Join(tc.items, ",")+`]}`)
		want := []string{}
		for _, one := range tc.want {
			key, parent, _ := strings.Cut(one, "<")
			if parent != "" {
				parent = id(parent)
			}
			want = append(want, fmt.Sprintf("node main/%s under %q", key, parent))
		}
		if err != nil || counts["timeline"] != len(want) || !slices.Equal(st.said, want) || len(warnings) != tc.warn {
			t.Errorf("%s: %q %q %v", name, st.said, warnings, err)
		}
	}
}

func TestExtractionSavesWhatWasFound(t *testing.T) {
	st := newBrokenLibrary(nil)
	st.entities = []store.ReferenceEntity{{WorkID: "w1", ContinuityID: "c1", EntityID: "e-bell", CanonicalName: "Bell", DescriptionText: "a bell", MetadataJSON: `{"old": 1}`}, {WorkID: "w1", ContinuityID: "c1", EntityID: "e-lee", CanonicalName: "Lee"}}
	st.aliases = map[string][]store.ReferenceEntityAlias{"e-bell": {{AliasText: "The  Ringer"}, {AliasText: "Lee"}, {AliasText: " "}}}
	st.claims = []store.ReferenceClaim{{WorkID: "w1", ContinuityID: "c1", ClaimID: "k-old", ClaimType: "rule", ClaimText: "Bells ring.", EvidenceExcerpt: "kept", MetadataJSON: `{"old": 2}`}}
	source := "Mina, called M, opened\nthe gate. Bells ring."
	counts, warnings, err := saved(t, st, source, `{
		"timeline": [{"node_key": " gate ", "label": " The gate ", "ordinal": 4, "node_kind": "era", "evidence_excerpt": "Mina, called M, opened the gate."}, {"node_key": "x", "label": "X", "evidence_excerpt": "never said"}],
		"entities": [{"canonical_name": " Mina  Park ", "description": "a girl", "aliases": [" M ", " ", "Lee"], "evidence_excerpt": "Mina"}, {"canonical_name": "the ringer", "entity_type": "item", "evidence_excerpt": "nobody"}, {"canonical_name": "Lee"}],
		"claims": [{"claim_text": " Mina opened the gate. ", "subject": "MINA PARK", "fact_key": " gate ", "evidence_excerpt": "opened the gate", "valid_from_node_key": " GATE ", "knowledge_scope": "entity_scoped", "knowers": ["m", " Mina   Park", "Ghost", " "], "confidence": 0.75},
			{"claim_text": "bells  ring.", "claim_type": "Rule", "temporal_scope": "timeless", "subject": "nobody"}, {"claim_text": "new", "evidence_excerpt": "no", "knowers": []}]}`)
	if err != nil || fmt.Sprint(counts) != "map[claims:3 entities:3 timeline:2]" {
		t.Fatalf("%v %v", counts, err)
	}
	if want := []string{"timeline evidence excerpt was not found in source: x", "entity evidence excerpt was not found in source: the ringer", "claim knower is unknown: Ghost",
		"claim evidence excerpt was not found in source: new", "claim chronology unresolved: new"}; !slices.Equal(warnings, want) {
		t.Errorf("%q", warnings)
	}
	gate := referenceStableID("timeline", "w1", "c1", "main", "gate")
	quoted := `{"chunk_index":3,"document_id":"d1","evidence_excerpt":"Mina, called M, opened\nthe gate.","evidence_grounded":true}`
	if want := (store.ReferenceTimelineNode{NodeID: gate, WorkID: "w1", ContinuityID: "c1", NodeKey: "gate", Label: "The gate", Ordinal: 4, BranchKey: "main", NodeKind: "era", MetadataJSON: quoted, ReviewStatus: "pending"}); st.timeline[0] != want {
		t.Errorf("%+v", st.timeline[0])
	}
	if got := st.timeline[1]; got.NodeKind != "event" || got.MetadataJSON != `{"chunk_index":3,"document_id":"d1","evidence_excerpt":"","evidence_grounded":false}` {
		t.Errorf("%+v", got)
	}
	mina := referenceStableID("entity", "w1", "c1", "mina park")
	if want := (store.ReferenceEntity{EntityID: mina, WorkID: "w1", ContinuityID: "c1", EntityType: "character", CanonicalName: "Mina  Park", DescriptionText: "a girl", MetadataJSON: `{"chunk_index":3,"document_id":"d1","evidence_excerpt":"Mina","evidence_grounded":true}`, ReviewStatus: "pending"}); st.entities[2] != want {
		t.Errorf("%+v", st.entities[2])
	}
	// Found again by another name: name, description and evidence stay.
	if got := st.entities[3]; got.EntityID != "e-bell" || got.CanonicalName != "Bell" || got.DescriptionText != "a bell" || got.MetadataJSON != `{"old": 1}` || got.EntityType != "item" {
		t.Errorf("%+v", got)
	}
	if got := st.entities[4]; got.EntityID != "e-lee" {
		t.Errorf("a name of two: %+v", got)
	}
	if got := st.aliases[mina]; len(got) != 2 || got[0] != (store.ReferenceEntityAlias{WorkID: "w1", ContinuityID: "c1", EntityID: mina, AliasText: "M", NormalizedAlias: "m"}) {
		t.Errorf("%+v", got)
	}
	opened := st.claims[1]
	if want := (store.ReferenceClaim{ClaimID: referenceStableID("claim", "w1", "c1", "event", "mina park", "mina opened the gate."), WorkID: "w1", ContinuityID: "c1", DocumentID: "d1", ClaimType: "event", SubjectEntityID: mina,
		ClaimText: "Mina opened the gate.", EvidenceExcerpt: "opened\nthe gate", TemporalScope: "bounded", ValidFromNodeID: gate, BranchKey: "main", KnowledgeScope: "entity_scoped", Confidence: 0.75, ReviewStatus: "pending",
		MetadataJSON: `{"chunk_index":3,"document_id":"d1","evidence_grounded":true,"fact_key":"gate"}`}); !reflect.DeepEqual(opened, want) {
		t.Errorf("%+v", opened)
	}
	if got := st.claims[2]; got.ClaimID != "k-old" || got.EvidenceExcerpt != "kept" || got.MetadataJSON != `{"old": 2}` || got.SubjectEntityID != "" || got.KnowledgeScope != "public_world" {
		t.Errorf("%+v", got)
	}
	if got := st.said[len(st.said)-3:]; !slices.Equal(got, []string{"knowers " + mina + "," + mina, "knowers ", "knowers "}) {
		t.Errorf("%q", got)
	}
}

type wholeAliasLibrary struct {
	*brokenLibrary
	aliases map[string][]store.ReferenceEntityAlias
}

func (w wholeAliasLibrary) ListReferenceWorkEntityAliases(_ context.Context, work, continuity string) (map[string][]store.ReferenceEntityAlias, error) {
	w.said = append(w.said, "aliases of "+work+" "+continuity)
	return w.aliases, w.err
}

// The aliases of the whole work are read at once where the store can do it.
func TestExtractionReadsAllAliasesAtOnce(t *testing.T) {
	st := wholeAliasLibrary{newBrokenLibrary(nil), map[string][]store.ReferenceEntityAlias{"e1": {{AliasText: "M"}}}}
	st.entities = []store.ReferenceEntity{{WorkID: "w1", ContinuityID: "c1", EntityID: "e1", CanonicalName: "Mina"}}
	doc := &store.ReferenceDocument{DocumentID: "d1", WorkID: "w1", ContinuityID: "c1"}
	found := map[string]any{"claims": []any{map[string]any{"claim_text": "text", "subject": "m"}}}
	if _, _, err := saveReferenceExtractionCandidates(context.Background(), st, doc, found, "", 0); err != st.err || len(st.claims) > 0 {
		t.Errorf("%v %v", err, st.claims)
	}
	st.err = nil
	if _, _, err := saveReferenceExtractionCandidates(context.Background(), st, doc, found, "", 0); err != nil || st.claims[0].SubjectEntityID != "e1" || st.calls["aliases"] != 0 || st.said[0] != "aliases of w1 c1" {
		t.Errorf("%v %v %v", err, st.claims, st.said)
	}
}

func TestExtractionGoesOnWithoutAnAlias(t *testing.T) {
	st := newBrokenLibrary(map[string]int{"save alias": 1})
	counts, warnings, err := saved(t, st, "", `{"entities": [{"canonical_name": "Mina", "aliases": ["M"]}], "claims": [{"claim_text": "text", "subject": "M", "temporal_scope": "timeless"}]}`)
	if err != nil || counts["entities"] != 1 || !slices.Equal(warnings, []string{"alias not saved (disk full): M"}) || st.claims[0].SubjectEntityID != "" {
		t.Errorf("%v %q %v", counts, warnings, err)
	}
}

// A record found again keeps its evidence, until there is a new one.
func TestExtractionReplacesEvidenceOnlyByEvidence(t *testing.T) {
	const old = `{"old": 1}`
	for excerpt, want := range map[string]string{"": old, "Mina": "Mina", "never said": old} {
		st := newBrokenLibrary(nil)
		st.entities = []store.ReferenceEntity{{WorkID: "w1", ContinuityID: "c1", EntityID: "e1", CanonicalName: "Mina", MetadataJSON: old}}
		st.timeline = []store.ReferenceTimelineNode{{WorkID: "w1", ContinuityID: "c1", NodeID: "n1", NodeKey: "gate", BranchKey: "main", MetadataJSON: old}}
		st.claims = []store.ReferenceClaim{{WorkID: "w1", ContinuityID: "c1", ClaimID: "k1", ClaimType: "event", ClaimText: "She came.", EvidenceExcerpt: "old words", MetadataJSON: old}}
		if _, _, err := saved(t, st, "Mina came.", strings.ReplaceAll(`{"timeline": [{"node_key": "gate", "label": "G", "evidence_excerpt": "?"}], "entities": [{"canonical_name": "Mina", "evidence_excerpt": "?"}], "claims": [{"claim_text": "She came.", "evidence_excerpt": "?"}]}`, "?", excerpt)); err != nil {
			t.Fatal(err)
		}
		node, entity, claim := st.timeline[len(st.timeline)-1], st.entities[len(st.entities)-1], st.claims[len(st.claims)-1]
		if node.NodeID != "n1" || entity.EntityID != "e1" || claim.ClaimID != "k1" {
			t.Errorf("%q: %+v %+v %+v", excerpt, node, entity, claim)
		}
		for _, metadata := range []string{node.MetadataJSON, entity.MetadataJSON} {
			if metadata != old && stringFromMap(parseJSONMap(metadata), "evidence_excerpt") != want || metadata == old && want != old {
				t.Errorf("%q: %s", excerpt, metadata)
			}
		}
		if kept := claim.EvidenceExcerpt == "old words" && claim.MetadataJSON == old; kept != (want == old) || !kept && claim.EvidenceExcerpt != want {
			t.Errorf("%q: %+v", excerpt, claim)
		}
	}
}
