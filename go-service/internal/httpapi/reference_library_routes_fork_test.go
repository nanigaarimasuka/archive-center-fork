package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// brokenLibrary is a library whose methods fail from a chosen call on.
type brokenLibrary struct {
	*referenceLibraryHTTPStore
	failFrom map[string]int // by method; 1 is the first call
	err      error
	calls    map[string]int
	said     []string // what was saved, in order
	edited   *store.ReferenceLibraryItemUpdate
}

func newBrokenLibrary(failFrom map[string]int) *brokenLibrary {
	return &brokenLibrary{referenceLibraryHTTPStore: newReferenceLibraryHTTPStore(), failFrom: failFrom, err: errors.New("disk full"), calls: map[string]int{}}
}

func (b *brokenLibrary) fails(method string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls[method]++
	if from := b.failFrom[method]; from > 0 && b.calls[method] >= from {
		return b.err
	}
	return nil
}

func (b *brokenLibrary) ListReferenceWorks(ctx context.Context, status string, limit int) ([]store.ReferenceWork, error) {
	b.said = append(b.said, fmt.Sprintf("works %q %d", status, limit))
	return tried(b, "works", func() ([]store.ReferenceWork, error) {
		return b.referenceLibraryHTTPStore.ListReferenceWorks(ctx, status, limit)
	})
}

// tried answers with the error of the method if it has one now.
func tried[T any](b *brokenLibrary, method string, call func() (T, error)) (T, error) {
	if err := b.fails(method); err != nil {
		var nothing T
		return nothing, err
	}
	return call()
}

func (b *brokenLibrary) CreateReferenceWork(ctx context.Context, item *store.ReferenceWork) error {
	if err := b.fails("create"); err != nil {
		return err
	}
	return b.referenceLibraryHTTPStore.CreateReferenceWork(ctx, item)
}

func (b *brokenLibrary) GetReferenceWork(ctx context.Context, id string) (*store.ReferenceWork, error) {
	return tried(b, "work", func() (*store.ReferenceWork, error) { return b.referenceLibraryHTTPStore.GetReferenceWork(ctx, id) })
}

func (b *brokenLibrary) UpsertReferenceContinuity(ctx context.Context, item *store.ReferenceContinuity) error {
	if err := b.fails("continuity"); err != nil {
		return err
	}
	return b.referenceLibraryHTTPStore.UpsertReferenceContinuity(ctx, item)
}

func (b *brokenLibrary) ListReferenceContinuities(ctx context.Context, work string) ([]store.ReferenceContinuity, error) {
	return tried(b, "continuities", func() ([]store.ReferenceContinuity, error) {
		return b.referenceLibraryHTTPStore.ListReferenceContinuities(ctx, work)
	})
}

func (b *brokenLibrary) SaveReferenceDocument(ctx context.Context, item *store.ReferenceDocument) error {
	if err := b.fails("save document"); err != nil {
		return err
	}
	return b.referenceLibraryHTTPStore.SaveReferenceDocument(ctx, item)
}

func (b *brokenLibrary) GetReferenceDocument(ctx context.Context, id string) (*store.ReferenceDocument, error) {
	return tried(b, "document", func() (*store.ReferenceDocument, error) {
		return b.referenceLibraryHTTPStore.GetReferenceDocument(ctx, id)
	})
}

func (b *brokenLibrary) ListReferenceDocuments(ctx context.Context, work, continuity, status string) ([]store.ReferenceDocument, error) {
	return tried(b, "documents", func() ([]store.ReferenceDocument, error) {
		return b.referenceLibraryHTTPStore.ListReferenceDocuments(ctx, work, continuity, status)
	})
}

func (b *brokenLibrary) UpdateReferenceDocumentStatus(ctx context.Context, id, status string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := b.fails("status " + status); err != nil {
		return err
	}
	b.said = append(b.said, "status "+status)
	return b.referenceLibraryHTTPStore.UpdateReferenceDocumentStatus(ctx, id, status)
}

func (b *brokenLibrary) ListReferenceTimelineNodes(ctx context.Context, work, continuity, status string) ([]store.ReferenceTimelineNode, error) {
	return tried(b, "timeline", func() ([]store.ReferenceTimelineNode, error) {
		return b.referenceLibraryHTTPStore.ListReferenceTimelineNodes(ctx, work, continuity, status)
	})
}

func (b *brokenLibrary) ListReferenceEntities(ctx context.Context, work, continuity, status string) ([]store.ReferenceEntity, error) {
	return tried(b, "entities", func() ([]store.ReferenceEntity, error) {
		return b.referenceLibraryHTTPStore.ListReferenceEntities(ctx, work, continuity, status)
	})
}

func (b *brokenLibrary) ListReferenceClaims(ctx context.Context, work, continuity, status, kind string) ([]store.ReferenceClaim, error) {
	return tried(b, "claims", func() ([]store.ReferenceClaim, error) {
		return b.referenceLibraryHTTPStore.ListReferenceClaims(ctx, work, continuity, status, kind)
	})
}

func (b *brokenLibrary) ListReferenceEntityAliases(ctx context.Context, id string) ([]store.ReferenceEntityAlias, error) {
	return tried(b, "aliases", func() ([]store.ReferenceEntityAlias, error) {
		return b.referenceLibraryHTTPStore.ListReferenceEntityAliases(ctx, id)
	})
}

func (b *brokenLibrary) ApplyReferenceTimelineOrder(ctx context.Context, work, continuity string, ids []string) (int, error) {
	return tried(b, "order", func() (int, error) {
		return b.referenceLibraryHTTPStore.ApplyReferenceTimelineOrder(ctx, work, continuity, ids)
	})
}

func (b *brokenLibrary) UpsertReferenceTimelineNode(ctx context.Context, item *store.ReferenceTimelineNode) error {
	if err := b.fails("save node"); err != nil {
		return err
	}
	b.said = append(b.said, fmt.Sprintf("node %s/%s under %q", item.BranchKey, item.NodeKey, item.ParentNodeID))
	return b.referenceLibraryHTTPStore.UpsertReferenceTimelineNode(ctx, item)
}

func (b *brokenLibrary) UpsertReferenceEntity(ctx context.Context, item *store.ReferenceEntity) error {
	if err := b.fails("save entity"); err != nil {
		return err
	}
	return b.referenceLibraryHTTPStore.UpsertReferenceEntity(ctx, item)
}

func (b *brokenLibrary) UpsertReferenceEntityAlias(ctx context.Context, item *store.ReferenceEntityAlias) error {
	if err := b.fails("save alias"); err != nil {
		return err
	}
	return b.referenceLibraryHTTPStore.UpsertReferenceEntityAlias(ctx, item)
}

func (b *brokenLibrary) UpsertReferenceClaim(ctx context.Context, item *store.ReferenceClaim) error {
	if err := b.fails("save claim"); err != nil {
		return err
	}
	return b.referenceLibraryHTTPStore.UpsertReferenceClaim(ctx, item)
}

func (b *brokenLibrary) ReplaceReferenceClaimKnowers(_ context.Context, claim string, knowers []string) error {
	if err := b.fails("knowers"); err != nil {
		return err
	}
	b.said = append(b.said, "knowers "+strings.Join(knowers, ","))
	return nil
}

func (b *brokenLibrary) UpdateReferenceCandidateReview(ctx context.Context, work, kind, id, status, source, reason string) error {
	if err := b.fails("review"); err != nil {
		return err
	}
	return b.referenceLibraryHTTPStore.UpdateReferenceCandidateReview(ctx, work, kind, id, status, source, reason)
}

func (b *brokenLibrary) UpdateReferenceLibraryItem(_ context.Context, item *store.ReferenceLibraryItemUpdate) error {
	if err := b.fails("edit"); err != nil {
		return err
	}
	b.edited = item
	return nil
}

// libraryServer answers requests about work w1.
func libraryServer(st store.Store) (*Server, func(method, path, body string) (int, fields)) {
	srv := &Server{Cfg: config.Config{}, Store: st}
	mux := http.NewServeMux()
	srv.registerReferenceLibraryRoutes(mux)
	return srv, func(method, path, body string) (int, fields) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/reference-"+path, strings.NewReader(body)))
		answer := fields{}
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
			answer["not JSON"] = w.Body.String()
		}
		return w.Code, answer
	}
}

const libraryCritic = `"client_meta": {"critic": {"provider": "openai", "api_key": "key", "endpoint": "https://critic.example/v1", "model": "m", "timeout_ms": 5000}}`

func TestLibraryRoutesTellWhatWentWrong(t *testing.T) {
	for _, tc := range []struct{ request, body, failing string }{
		{"GET works", "", "works"},
		{"POST works", `{"title": "T"}`, "create"},
		{"PATCH works/w1", `{"title": "T", "expected_revision": 1}`, "work"},
		{"DELETE works/w1", "", ""},
		{"GET works/w1/continuities", "", "continuities"},
		{"POST works/w1/continuities", `{"label": "L"}`, "continuity"},
		{"POST works/w1/documents", `{"continuity_id": "c1", "content": "text"}`, "document,save document"},
		{"POST works/w1/documents/d1/extract", `{` + libraryCritic + `}`, "document"},
		{"GET works/w1/library", "", "timeline,entities,claims,documents"},
		{"POST works/w1/library/timeline/normalize", `{` + libraryCritic + `}`, ""},
		{"PATCH works/w1/library/entity/e1", `{}`, "edit"},
		{"PATCH works/w1/library/entity/e1", `{"action": "exclude"}`, "review"},
		{"PATCH works/w1/library/entity/e1", `{"action": "restore"}`, "review"},
		{"DELETE works/w1/library/entity/e1", "", "review"},
		{"GET works/w1/review-candidates", "", "timeline,entities,claims"},
		{"POST works/w1/review", `{"items": [{"kind": "entity", "id": "e1", "decision": "approved"}]}`, "review"},
		{"POST works/w1/review/auto", `{"continuity_id": "c1", ` + libraryCritic + `}`, ""},
	} {
		method, path, _ := strings.Cut(tc.request, " ")
		_, call := libraryServer(store.NewNoopStore())
		if code, answer := call(method, path, tc.body); code != 501 || answer["code"] != "reference_library_unavailable" {
			t.Errorf("%s without a library: %d %v", tc.request, code, answer)
		}
		if tc.body != "" {
			st := newBrokenLibrary(nil)
			_, call = libraryServer(st)
			for _, bad := range []string{"", "{", "[]", `"text"`} {
				if code, answer := call(method, path, bad); code != 400 || answer["error"] == "" {
					t.Errorf("%s with %q: %d %v", tc.request, bad, code, answer)
				}
			}
			if code, answer := call(method, path, `{"x": "`+strings.Repeat("x", 5<<20)+`"}`); code != 413 || answer["code"] != "reference_request_too_large" {
				t.Errorf("%s with too much: %d %v", tc.request, code, answer)
			}
			if len(st.calls) > 0 {
				t.Errorf("%s with a bad body asked for %v", tc.request, st.calls)
			}
		}
		for _, failing := range strings.Split(tc.failing, ",") {
			if failing == "" {
				continue
			}
			st := newBrokenLibrary(map[string]int{failing: 1})
			st.works = []store.ReferenceWork{{WorkID: "w1", Revision: 1}}
			_, call = libraryServer(st)
			if code, answer := call(method, path, tc.body); code != 500 || answer["error"] != "disk full" {
				t.Errorf("%s while %s fails: %d %v", tc.request, failing, code, answer)
			}
		}
	}
}

func TestLibraryErrorsHaveTheirOwnStatus(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
		name string
	}{
		{store.ErrNotFound, 404, "reference_not_found"},
		{fmt.Errorf("saving: %w", store.ErrReferenceConflict), 409, "reference_conflict"},
		{store.ErrReferenceWorkInUse, 409, "reference_work_in_use"},
		{store.ErrInvalidReference, 400, "bad_request"},
		{errors.New("other"), 500, "internal_error"},
	} {
		w := httptest.NewRecorder()
		writeReferenceStoreError(w, tc.err)
		answer := fields{}
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || w.Code != tc.code || answer["code"] != tc.name || answer["error"] != tc.err.Error() {
			t.Errorf("%v: %d %v %v", tc.err, w.Code, answer, err)
		}
	}
}

func TestLibraryWorksAndContinuities(t *testing.T) {
	st := newBrokenLibrary(nil)
	_, call := libraryServer(st)
	for body, want := range map[string]string{`{"title": " "}`: "title is required"} {
		if code, answer := call("POST", "works", body); code != 400 || answer["error"] != want {
			t.Errorf("%s: %d %v", body, code, answer)
		}
	}
	code, answer := call("POST", "works", `{"title": " The Gate ", "work_type": " novel ", "default_language": " ko ", "metadata": {"a": 1}}`)
	work := mapFromAny(answer["work"])
	id := stringFromMap(work, "work_id")
	if code != 201 || len(st.works) != 1 || len(id) != 36 || id[14] != '4' || !strings.Contains("89ab", id[19:20]) {
		t.Fatalf("%d %v", code, answer)
	}
	if want := (store.ReferenceWork{WorkID: id, Title: "The Gate", WorkType: "novel", DefaultLanguage: "ko", Status: "draft", MetadataJSON: `{"a":1}`}); !reflect.DeepEqual(st.works[0], want) {
		t.Errorf("%+v", st.works[0])
	}
	if other := newReferenceID(); other == id || len(other) != 36 {
		t.Errorf("%s after %s", other, id)
	}
	if code, answer = call("GET", "works?status=%20draft%20", ""); code != 200 || len(sliceFromAny(answer["works"])) != 1 || st.said[len(st.said)-1] != `works "draft" 200` {
		t.Errorf("%d %v %v", code, answer, st.said)
	}
	st.works[0].Revision = 1
	for body, want := range map[string]int{`{"title": " ", "expected_revision": 1}`: 400, `{"title": "T"}`: 400, `{"title": "T", "expected_revision": 7}`: 409} {
		if code, answer = call("PATCH", "works/"+id, body); code != want {
			t.Errorf("%s: %d %v", body, code, answer)
		}
	}
	if code, answer = call("PATCH", "works/"+id, `{"title": " New ", "work_type": " game ", "default_language": " en ", "expected_revision": 1}`); code != 200 {
		t.Errorf("%d %v", code, answer)
	}
	if got := st.works[0]; got.Title+got.WorkType+got.DefaultLanguage != "Newgameen" || got.Revision != 2 || got.MetadataJSON != `{"a":1}` {
		t.Errorf("%+v", got)
	}
	st.failFrom = map[string]int{"work": st.calls["work"] + 2} // reading it back
	if code, answer = call("PATCH", "works/"+id, `{"title": "T", "expected_revision": 2}`); code != 500 {
		t.Errorf("%d %v", code, answer)
	}

	if code, answer = call("POST", "works/w1/continuities", `{"label": " "}`); code != 400 || answer["error"] != "label is required" {
		t.Errorf("%d %v", code, answer)
	}
	for _, key := range []string{"", " main ", "other"} {
		if code, answer = call("POST", "works/w1/continuities", `{"label": " L ", "continuity_key": "`+key+`", "metadata": {"b": 2}}`); code != 201 {
			t.Errorf("%d %v", code, answer)
		}
	}
	all := st.continuities
	if len(all) != 3 || all[0] != all[1] || all[2].ContinuityID == all[0].ContinuityID || all[2].ContinuityKey != "other" {
		t.Fatalf("%+v", all)
	}
	if want := (store.ReferenceContinuity{ContinuityID: referenceStableID("continuity", "w1", "main"), WorkID: "w1", ContinuityKey: "main", Label: "L", Status: "active", MetadataJSON: `{"b":2}`}); all[0] != want {
		t.Errorf("%+v", all[0])
	}
	if code, answer = call("GET", "works/w1/continuities", ""); code != 200 || len(sliceFromAny(answer["continuities"])) != 3 {
		t.Errorf("%d %v", code, answer)
	}
}

func TestLibraryDocumentIsSavedOnce(t *testing.T) {
	st := newBrokenLibrary(nil)
	_, call := libraryServer(st)
	for body, want := range map[string]int{
		`{"continuity_id": " ", "content": "text"}`:                                    400,
		`{"continuity_id": "c1", "content": " "}`:                                      400,
		`{"continuity_id": "c1", "content": "` + strings.Repeat("가", 4<<20/3+1) + `"}`: 413,
	} {
		if code, answer := call("POST", "works/w1/documents", body); code != want || len(st.documents) > 0 {
			t.Errorf("%.60s: %d %v", body, code, answer)
		}
	}
	code, answer := call("POST", "works/w1/documents", `{"continuity_id": "c1", "content": " The text. ", "filename": " a.txt ", "source_uri": " https://a.example ", "metadata": {"a": 1}}`)
	if code != 201 || answer["existing"] != nil || len(st.documents) != 1 {
		t.Fatalf("%d %v", code, answer)
	}
	doc := st.documents[0]
	hash := "e999b1a6b0f904c3177aac84501c7d5ace6a9becb01fe15cab80b3d57b4d4eab"
	if doc.ContentHash != hash || doc.DocumentID != referenceStableID("document", "w1", "c1", doc.ContentHash) {
		t.Errorf("%+v", doc)
	}
	doc.DocumentID, doc.ContentHash = "", ""
	if want := (store.ReferenceDocument{WorkID: "w1", ContinuityID: "c1", SourceType: "file", SourceURI: "https://a.example", RawRetention: "full", RawText: "The text.", ImportStatus: "pending",
		ProvenanceJSON: `{"filename":"a.txt","metadata":{"a":1},"source_uri":"https://a.example"}`}); !reflect.DeepEqual(doc, want) {
		t.Errorf("%+v", doc)
	}
	// Spaces around the name of the story or around the text make no other document.
	if code, answer = call("POST", "works/w1/documents", `{"continuity_id": " c1 ", "content": "The text.\n"}`); code != 200 || answer["existing"] != true || len(st.documents) != 1 {
		t.Errorf("%d %v", code, answer)
	}
	// 4 MiB are not too large.
	if code, answer = call("POST", "works/w1/documents", `{"continuity_id": "c1", "content": "`+strings.Repeat("a", 4<<20)+`"}`); code != 201 {
		t.Errorf("%d %v", code, answer)
	}
	st.documents[0].ContinuityID = "c2"
	if code, answer = call("POST", "works/w1/documents", `{"continuity_id": "c1", "content": "The text."}`); code != 409 || answer["code"] != "reference_document_scope_conflict" {
		t.Errorf("%d %v", code, answer)
	}
}

func TestLibraryItemsAndReviews(t *testing.T) {
	st := newBrokenLibrary(nil)
	_, call := libraryServer(st)
	if code, answer := call("PATCH", "works/w1/library/claim/k1", `{"action": "burn"}`); code != 400 || len(st.calls) > 0 {
		t.Errorf("%d %v", code, answer)
	}
	body := `{"action": " edit ", "entity_type": "a", "canonical_name": "b", "description_text": "c", "node_key": "d", "label": "e", "ordinal": 7, "node_kind": "f", "branch_key": "g",
		"claim_type": "h", "claim_text": "i", "evidence_excerpt": "j", "temporal_scope": "k", "knowledge_scope": "l", "confidence": 0.5}`
	if code, answer := call("PATCH", "works/w1/library/claim/k1", body); code != 200 || answer["kind"] != "claim" || answer["item_id"] != "k1" {
		t.Errorf("%d %v", code, answer)
	}
	if want := (&store.ReferenceLibraryItemUpdate{WorkID: "w1", Kind: "claim", ID: "k1", EntityType: "a", CanonicalName: "b", DescriptionText: "c", NodeKey: "d", Label: "e", Ordinal: 7, NodeKind: "f", BranchKey: "g",
		ClaimType: "h", ClaimText: "i", EvidenceExcerpt: "j", TemporalScope: "k", KnowledgeScope: "l", Confidence: 0.5}); !reflect.DeepEqual(st.edited, want) {
		t.Errorf("%+v", st.edited)
	}
	call("PATCH", "works/w1/library/entity/e1", `{"action": "exclude"}`)
	call("PATCH", "works/w1/library/entity/e1", `{"action": "restore"}`)
	if code, answer := call("DELETE", "works/w1/library/entity/e1", ""); code != 200 || answer["recoverable"] != true || answer["item_id"] != "e1" || answer["kind"] != "entity" {
		t.Errorf("%d %v", code, answer)
	}
	if code, answer := call("POST", "works/w1/review", `{"items": [{"kind": " claim ", "id": " k1 ", "decision": " approved "}]}`); code != 200 || answer["updated"] != 1.0 {
		t.Errorf("%d %v", code, answer)
	}
	if code, answer := call("POST", "works/w1/review", `{"items": [{"kind": "claim", "id": "k1", "decision": "rejected"}, {"kind": "entity", "id": "e1", "decision": "pending"}]}`); code != 200 || answer["updated"] != 2.0 {
		t.Errorf("%d %v", code, answer)
	}
	if want := []referenceReviewCall{
		{"w1", "entity", "e1", "rejected", "user_excluded", "user excluded reference data"},
		{"w1", "entity", "e1", "approved", "user_restore", "user restored reference data"},
		{"w1", "entity", "e1", "rejected", "user_excluded", "user deleted reference data"},
		{"w1", "claim", "k1", "approved", "manual", "user review"},
		{"w1", "claim", "k1", "rejected", "manual_bulk", "user review"},
		{"w1", "entity", "e1", "pending", "manual_bulk", "user review"},
	}; !reflect.DeepEqual(st.reviews, want) {
		t.Errorf("%+v", st.reviews)
	}
}

func TestLibraryReviewCandidatesByState(t *testing.T) {
	st := newBrokenLibrary(nil)
	for _, status := range []string{"pending", "approved", "rejected", "rejected"} {
		st.timeline = append(st.timeline, store.ReferenceTimelineNode{WorkID: "w1", NodeID: "n-" + status, ReviewStatus: status})
		st.claims = append(st.claims, store.ReferenceClaim{WorkID: "w1", ClaimID: "k-" + status, ReviewStatus: status})
	}
	st.entities = []store.ReferenceEntity{{WorkID: "w1", EntityID: "e", ReviewStatus: "approved"}}
	_, call := libraryServer(st)
	for state, want := range map[string]string{"": "pending 2", "%20Approved": "approved 3", "rejected": "rejected 4", "all": "all 9"} {
		code, answer := call("GET", "works/w1/review-candidates?review_status="+state, "")
		if got := fmt.Sprint(answer["review_status"], " ", answer["count"]); code != 200 || got != want {
			t.Errorf("%q: %d %s", state, code, got)
		}
		if want := (fields{"pending": 2.0, "approved": 3.0, "rejected": 4.0, "total": 9.0}); !reflect.DeepEqual(answer["summary"], want) {
			t.Errorf("%v", answer["summary"])
		}
	}
	if code, answer := call("GET", "works/w1/review-candidates?review_status=lost", ""); code != 400 {
		t.Errorf("%d %v", code, answer)
	}
}

func TestLibraryJobsNeedACriticAndAScope(t *testing.T) {
	st := newBrokenLibrary(nil)
	st.documents = []store.ReferenceDocument{{DocumentID: "d1", WorkID: "w1", ContinuityID: "c1"}}
	srv, call := libraryServer(st)
	for _, path := range []string{"works/w1/library/timeline/normalize", "works/w1/review/auto", "works/w1/documents/d1/extract"} {
		if code, answer := call("POST", path, `{"continuity_id": "c1"}`); code != 400 || answer["code"] != "critic_config_missing" {
			t.Errorf("%s: %d %v", path, code, answer)
		}
	}
	if code, answer := call("POST", "works/w1/review/auto", `{`+libraryCritic+`}`); code != 400 || answer["error"] != "work_id and continuity_id are required" {
		t.Errorf("%d %v", code, answer)
	}
	for _, path := range []string{"works/w2/documents/d1/extract", "works/w1/documents/d2/extract"} {
		if code, answer := call("POST", path, `{`+libraryCritic+`}`); code != 404 {
			t.Errorf("%s: %d %v", path, code, answer)
		}
	}
	if code, answer := call("GET", "jobs/any", ""); code != 404 || answer["status"] != "not_found" || srv.AdminJobs != nil {
		t.Errorf("%d %v", code, answer)
	}
	// Each of the three starts the job manager if it is the first.
	for path, want := range map[string]string{
		"works/w1/library/timeline/normalize?continuity_id=c1": "reference_timeline_chronology completed",
		"works/w1/review/auto":                                 "reference_auto_review completed",
		"works/w1/documents/d1/extract":                        "reference_extract failed",
	} {
		srv.AdminJobs = nil
		body := `{"continuity_id": "c1", ` + libraryCritic + `}`
		if strings.Contains(path, "?") {
			body = `{` + libraryCritic + `}`
		}
		code, answer := call("POST", path, body)
		if code != 202 || stringFromMap(mapFromAny(answer["request"]), "continuity_id") != "c1" || stringFromMap(mapFromAny(answer["request"]), "work_id") != "w1" {
			t.Fatalf("%s: %d %v", path, code, answer)
		}
		id := stringFromMap(answer, "job_id")
		for range 500 {
			if _, answer = call("GET", "jobs/"+id, ""); answer["finished_at"] != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got := fmt.Sprint(answer["kind"], " ", answer["status"]); got != want {
			t.Errorf("%s: %s %v", path, got, answer)
		}
		if code, answer = call("GET", "jobs/other", ""); code != 404 {
			t.Errorf("%d %v", code, answer)
		}
	}
	other := srv.AdminJobs.start("session_normalize", "s", nil, func(context.Context, adminJobProgressFunc) (map[string]any, error) { return nil, nil })
	if code, answer := call("GET", "jobs/"+stringFromMap(other, "job_id"), ""); code != 404 {
		t.Errorf("a job of another kind: %d %v", code, answer)
	}
}
