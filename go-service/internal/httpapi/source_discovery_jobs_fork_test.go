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

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
)

// discoveryStore keeps one job the way the database does: as JSON. The names in
// broken are the methods that fail.
type discoveryStore struct {
	sourceDiscoveryAdmissionFake
	store.Store
	job     *store.SourceDiscoveryJob
	broken  map[string]error
	stored  []store.ReferenceDocument
	parsed  []string
	updates int
}

var errDiscoveryStore = errors.New("the database is away")

func (d *discoveryStore) copied(t *store.SourceDiscoveryJob) *store.SourceDiscoveryJob {
	raw, err := json.Marshal(t)
	copied := &store.SourceDiscoveryJob{}
	if err := errors.Join(err, json.Unmarshal(raw, copied)); err != nil {
		panic(err)
	}
	return copied
}

func (d *discoveryStore) SaveSourceDiscoveryJob(_ context.Context, input store.SourceDiscoveryInput, state string, result, coverage map[string]any) (*store.SourceDiscoveryJob, error) {
	if err := d.broken["save"]; err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(input)
	d.job = &store.SourceDiscoveryJob{JobID: "job-1", State: state, Result: result, CoverageReport: coverage}
	json.Unmarshal(raw, &d.job.Input)
	d.job = d.copied(d.job)
	return d.copied(d.job), nil
}

func (d *discoveryStore) GetSourceDiscoveryJob(_ context.Context, id string) (*store.SourceDiscoveryJob, error) {
	if err := d.broken["get"]; err != nil {
		return nil, err
	}
	if d.job == nil || d.job.JobID != id {
		return nil, store.ErrNotFound
	}
	return d.copied(d.job), nil
}

func (d *discoveryStore) UpdateSourceDiscoveryJob(_ context.Context, id, state string, result, coverage map[string]any) (*store.SourceDiscoveryJob, error) {
	if err := d.broken["update"]; err != nil {
		return nil, err
	}
	d.updates++
	d.job = d.copied(&store.SourceDiscoveryJob{JobID: id, State: state, Input: d.job.Input, Result: result, CoverageReport: coverage})
	return d.copied(d.job), nil
}

func (d *discoveryStore) FindLatestSourceDiscoveryJob(_ context.Context, work, continuity string) (*store.SourceDiscoveryJob, error) {
	if err := d.broken["latest"]; err != nil {
		return nil, err
	}
	if d.job == nil || d.job.Input["work_id"] != work || d.job.Input["continuity_id"] != continuity {
		return nil, fmt.Errorf("latest: %w", store.ErrNotFound)
	}
	return d.copied(d.job), nil
}

func (d *discoveryStore) ListReferenceDocuments(context.Context, string, string, string) ([]store.ReferenceDocument, error) {
	return d.stored, d.broken["documents"]
}

func (d *discoveryStore) UpdateReferenceDocumentStatus(_ context.Context, id, status string) error {
	if err := d.broken["status"]; err != nil {
		return err
	}
	d.parsed = append(d.parsed, id+"="+status)
	return nil
}

func (d *discoveryStore) ListReferenceContinuities(ctx context.Context, work string) ([]store.ReferenceContinuity, error) {
	if err := d.broken["continuities"]; err != nil {
		return nil, err
	}
	return d.sourceDiscoveryAdmissionFake.ListReferenceContinuities(ctx, work)
}

func (d *discoveryStore) GetReferenceDocument(ctx context.Context, id string) (*store.ReferenceDocument, error) {
	if err := d.broken["document"]; err != nil {
		return nil, err
	}
	return d.sourceDiscoveryAdmissionFake.GetReferenceDocument(ctx, id)
}

func (d *discoveryStore) SaveReferenceDocument(ctx context.Context, item *store.ReferenceDocument) error {
	if err := d.broken["new document"]; err != nil {
		return err
	}
	return d.sourceDiscoveryAdmissionFake.SaveReferenceDocument(ctx, item)
}

func (d *discoveryStore) UpdateReferenceDocumentSource(ctx context.Context, item *store.ReferenceDocument) error {
	if err := d.broken["source"]; err != nil {
		return err
	}
	return d.sourceDiscoveryAdmissionFake.UpdateReferenceDocumentSource(ctx, item)
}

func (d *discoveryStore) UpdateReferenceCandidateReview(ctx context.Context, work, kind, id, status, source, note string) error {
	if err := d.broken["review"]; err != nil {
		return err
	}
	return d.sourceDiscoveryAdmissionFake.UpdateReferenceCandidateReview(ctx, work, kind, id, status, source, note)
}

func (d *discoveryStore) GetReferenceWork(context.Context, string) (*store.ReferenceWork, error) {
	return &store.ReferenceWork{WorkID: "work-1", Title: " Neutral Tale ", WorkType: " Novel "}, d.broken["work"]
}

// Only the first two methods of the interface: no updates, no reference library.
type savingOnly struct {
	store.Store
	store.SourceDiscoveryStore
}

type changingOnly struct {
	store.Store
	store.SourceDiscoveryMutableStore
}

func discoveryServer(st store.Store) (*Server, func(method, path, body string) (int, map[string]any)) {
	srv := NewServer(config.Default())
	srv.Cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv.Store = st
	mux := http.NewServeMux()
	srv.registerSourceDiscoveryRoutes(mux)
	return srv, func(method, path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/source-discovery"+path, strings.NewReader(body)))
		answer := map[string]any{}
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
			answer["not JSON"] = w.Body.String()
		}
		return w.Code, answer
	}
}

// section is one part of a source text, with its number in the locator.
func section(number int, document, excerpt string) any {
	return map[string]any{"source_url": "https://wiki.example/" + document, "document_sha256": document, "source_type": "community_wiki",
		"locator": map[string]any{"type": "p", "value": fmt.Sprint(number)}, "excerpt": excerpt}
}

func boundJob(result map[string]any) *store.SourceDiscoveryJob {
	return &store.SourceDiscoveryJob{JobID: "job-1", State: "insufficient_source_coverage", Result: result, CoverageReport: map[string]any{},
		Input: map[string]any{"work_query": "Neutral Tale", "work_id": "work-1", "continuity_id": "continuity-1", "requested_domains": []any{"entities"}}}
}

func criticAnswer(content string) string {
	raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": content}}}})
	return "200 " + string(raw)
}

func discoveryCritic(t *testing.T) completeTurnLLMConfig {
	return completeTurnLLMConfig{Provider: "openai", APIKey: "key", Endpoint: "https://critic.example/v1", Model: "m", TimeoutMs: 5000, RetryBudget: newLLMRetryBudget(0)}
}

func TestDiscoveryRoutesRefuseWhatTheStoreCannotDo(t *testing.T) {
	posts := []string{"/jobs/v1", "/jobs/job-1/resume/v1", "/jobs/job-1/complete/v1", "/jobs/job-1/admit/v1", "/jobs/job-1/repair-structural-roster/v1"}
	full := &discoveryStore{job: boundJob(map[string]any{})}
	for name, tc := range map[string]struct {
		st     store.Store
		mode   config.StoreMode
		routes []string
		gets   []string
		want   string
	}{
		"another mode":  {full, "shadow", posts, []string{"/latest-job/v1", "/jobs/job-1/v1"}, "source_discovery_unavailable"},
		"no store":      {nil, "", posts, []string{"/latest-job/v1", "/jobs/job-1/v1"}, "source_discovery_unavailable"},
		"no changes":    {savingOnly{nil, full}, "", posts[1:3], nil, "source_discovery_resume_unavailable"},
		"no repair":     {savingOnly{nil, full}, "", posts[4:], nil, "source_discovery_repair_unavailable"},
		"no admission":  {savingOnly{nil, full}, "", posts[3:4], nil, "source_discovery_admission_unavailable"},
		"no lookup":     {savingOnly{nil, full}, "", nil, []string{"/latest-job/v1"}, "source_discovery_query_unavailable"},
		"no library":    {changingOnly{nil, full}, "", posts[1:3], nil, "source_discovery_resume_unavailable"},
		"nor to repair": {changingOnly{nil, full}, "", posts[4:], nil, "source_discovery_repair_unavailable"},
	} {
		srv, call := discoveryServer(tc.st)
		if tc.mode != "" {
			srv.Cfg.StoreMode = tc.mode
		}
		for i, path := range append(append([]string{}, tc.routes...), tc.gets...) {
			method := "POST"
			if i >= len(tc.routes) {
				method = "GET"
			}
			if code, answer := call(method, path, "{}"); code != http.StatusServiceUnavailable || !strings.Contains(fmt.Sprint(answer), tc.want) {
				t.Errorf("%s: %s gave %d %v", name, path, code, answer)
			}
		}
	}
	if full.updates != 0 {
		t.Error("a refused request changed the job")
	}
}

func TestDiscoveryJobIsReadAndFound(t *testing.T) {
	st := &discoveryStore{job: boundJob(map[string]any{"x": "y"})}
	_, call := discoveryServer(st)
	for path, want := range map[string]string{
		"/jobs/job-1/v1": "200 job-1", "/jobs/none/v1": "404 <nil>",
		"/latest-job/v1?work_id=%20work-1%20&continuity_id=continuity-1": "200 job-1", "/latest-job/v1?work_id=other": "200 <nil>",
	} {
		code, answer := call("GET", path, "")
		if got := fmt.Sprint(code, " ", answer["job_id"]); got != want {
			t.Errorf("%s: %s, want %s (%v)", path, got, want, answer)
		}
	}
	if _, answer := call("GET", "/latest-job/v1", ""); !reflect.DeepEqual(answer, map[string]any{"status": "none"}) {
		t.Errorf("no job: %v", answer)
	}
	st.broken = map[string]error{"get": errDiscoveryStore, "latest": errDiscoveryStore}
	for _, path := range []string{"/jobs/job-1/v1", "/latest-job/v1"} {
		if code, _ := call("GET", path, ""); code != http.StatusInternalServerError {
			t.Errorf("%s with a lost database: %d", path, code)
		}
	}
}

func TestDiscoveryRequestsThatAreNotRight(t *testing.T) {
	unbound := boundJob(map[string]any{})
	unbound.Input["continuity_id"] = " "
	damaged := boundJob(map[string]any{})
	damaged.Input["work_id"] = 7
	for name, tc := range map[string]struct {
		job        *store.SourceDiscoveryJob
		broken     string
		path, body string
		want       int
	}{
		"preview no JSON":       {nil, "", "/preview/v1", "{", 400},
		"preview no query":      {nil, "", "/preview/v1", `{"allowed_source_types":["community_wiki"]}`, 422},
		"preview no work":       {nil, "work", "/preview/v1", `{"work_id":"work-1"}`, 500},
		"create no JSON":        {nil, "", "/jobs/v1", "[]", 400},
		"create no types":       {nil, "", "/jobs/v1", `{"work_query":"x"}`, 422},
		"create no work":        {nil, "work", "/jobs/v1", `{"work_id":"work-1"}`, 500},
		"create not saved":      {nil, "save", "/jobs/v1", `{"work_query":"x","allowed_source_types":["user_local"]}`, 500},
		"create not updated":    {nil, "update", "/jobs/v1", `{"work_query":"x","allowed_source_types":["user_local"]}`, 500},
		"resume no JSON":        {boundJob(nil), "", "/jobs/job-1/resume/v1", "", 400},
		"resume no job":         {nil, "", "/jobs/job-1/resume/v1", "{}", 404},
		"resume unbound":        {unbound, "", "/jobs/job-1/resume/v1", "{}", 422},
		"resume damaged":        {damaged, "", "/jobs/job-1/resume/v1", "{}", 422},
		"resume not saved":      {boundJob(map[string]any{"section_candidates": []any{section(1, "a", "text")}}), "update", "/jobs/job-1/resume/v1", "{}", 500},
		"complete no JSON":      {boundJob(nil), "", "/jobs/job-1/complete/v1", "x", 400},
		"complete no job":       {nil, "", "/jobs/job-1/complete/v1", "{}", 404},
		"complete unbound":      {unbound, "", "/jobs/job-1/complete/v1", "{}", 422},
		"complete no critic":    {boundJob(nil), "", "/jobs/job-1/complete/v1", "{}", 400},
		"admit no JSON":         {boundJob(nil), "", "/jobs/job-1/admit/v1", "x", 400},
		"admit not confirmed":   {boundJob(nil), "", "/jobs/job-1/admit/v1", `{"work_id":"work-1","continuity_id":"continuity-1"}`, 422},
		"admit no work":         {boundJob(nil), "", "/jobs/job-1/admit/v1", `{"work_id":" ","continuity_id":"c","confirm_evidence_validated_batch":true}`, 422},
		"admit no continuity":   {boundJob(nil), "", "/jobs/job-1/admit/v1", `{"work_id":"w","confirm_evidence_validated_batch":true}`, 422},
		"admit no job":          {nil, "", "/jobs/job-1/admit/v1", `{"work_id":"w","continuity_id":"c","confirm_evidence_validated_batch":true}`, 404},
		"admit nothing to do":   {boundJob(nil), "", "/jobs/job-1/admit/v1", `{"work_id":"w","continuity_id":"c","confirm_evidence_validated_batch":true}`, 409},
		"repair no job":         {nil, "", "/jobs/job-1/repair-structural-roster/v1", "", 404},
		"repair unbound":        {unbound, "", "/jobs/job-1/repair-structural-roster/v1", "", 409},
		"repair not saved":      {boundJob(map[string]any{}), "update", "/jobs/job-1/repair-structural-roster/v1", "", 500},
		"repair not reviewable": {boundJob(map[string]any{"discovered_candidates": []any{rosterCandidate("Mina")}}), "review", "/jobs/job-1/repair-structural-roster/v1", "", 500},
	} {
		st := &discoveryStore{job: tc.job, broken: map[string]error{tc.broken: errDiscoveryStore}}
		_, call := discoveryServer(st)
		if code, answer := call("POST", tc.path, tc.body); code != tc.want {
			t.Errorf("%s: %d, want %d: %v", name, code, tc.want, answer)
		}
		if st.updates != 0 {
			t.Errorf("%s: the job was changed", name)
		}
	}
}

func rosterCandidate(name string) any {
	return map[string]any{"kind": "entity", "name": name, "provenance": "deterministic_structural_roster.v1"}
}

func TestDiscoveryRosterRepair(t *testing.T) {
	mina := map[string]any{"kind": "entity", "name": "Mina", "independent_source_count": 2, "evidence_excerpt": "Mina reads."}
	st := &discoveryStore{job: boundJob(map[string]any{"discovered_candidates": []any{rosterCandidate("Advert"), mina, rosterCandidate(""),
		map[string]any{"kind": "claim", "name": "Links", "statement": "x", "provenance": "deterministic_structural_roster.v1"}}})}
	_, call := discoveryServer(st)
	code, answer := call("POST", "/jobs/job-1/repair-structural-roster/v1", "")
	if code != 200 || answer["status"] != "repaired" || answer["removed"] != 3.0 || answer["remaining"] != 1.0 || st.job.State != "awaiting_exception_review" {
		t.Fatalf("%d %v", code, answer)
	}
	id := referenceStableID("source-discovery-entity", "work-1", "continuity-1", "advert")
	if want := []string{"entity:" + id + ":rejected:system_structural_roster_repair"}; !reflect.DeepEqual(st.reviews, want) {
		t.Errorf("reviews %v, want %v", st.reviews, want)
	}
	if left := sliceMapFromAny(st.job.Result["discovered_candidates"]); len(left) != 1 || left[0]["name"] != "Mina" {
		t.Errorf("left %v", left)
	}
	if preview := mapFromAny(st.job.Result["admission_preview"]); preview["eligible_count"] != 1.0 {
		t.Errorf("preview %v", preview)
	}
	// Nothing is left, and the candidate was never stored: that is no failure.
	st = &discoveryStore{job: boundJob(map[string]any{"discovered_candidates": []any{rosterCandidate("Advert")}}), broken: map[string]error{"review": store.ErrNotFound}}
	_, call = discoveryServer(st)
	if code, answer := call("POST", "/jobs/job-1/repair-structural-roster/v1", ""); code != 200 || answer["remaining"] != 0.0 || st.job.State != "insufficient_source_coverage" {
		t.Errorf("%d %v", code, answer)
	}
}

func TestDiscoveryPreview(t *testing.T) {
	st := &discoveryStore{}
	srv, call := discoveryServer(st)
	code, answer := call("POST", "/preview/v1", `{"work_id":"work-1","work_query":"wrong","allowed_source_types":["community_wiki"],"requested_domains":["entities"],
		"sources":[{"url":"https://a.example","source_type":"community_wiki","access_class":"public"},{"url":"https://b.example","source_type":"community_wiki","access_class":"public","policy_confirmed":true}]}`)
	if code != 200 || answer["db_write"] != false || answer["search_provider_required"] != false || st.job != nil {
		t.Fatalf("%d %v", code, answer)
	}
	// The title of the chosen work counts, not what was typed.
	if want := []any{map[string]any{"query": "Neutral Tale entities", "domain": "entities", "generated_by": "deterministic_scope_frontier"}}; !reflect.DeepEqual(answer["query_frontier"], want) {
		t.Errorf("queries %v", answer["query_frontier"])
	}
	if want := []any{
		map[string]any{"url": "https://a.example", "source_type": "community_wiki", "status": "manual_source_policy_confirmation_required"},
		map[string]any{"url": "https://b.example", "source_type": "community_wiki", "status": "ready_for_access_gate"},
	}; !reflect.DeepEqual(answer["source_diagnostics"], want) {
		t.Errorf("sources %v", answer["source_diagnostics"])
	}
	// A work cannot be chosen without the library.
	srv.Store = nil
	if code, _ := call("POST", "/preview/v1", `{"work_id":"work-1"}`); code != 500 {
		t.Errorf("no library: %d", code)
	}
}

func TestDiscoveryInputRules(t *testing.T) {
	source := store.SourceDiscoverySource{URL: "https://a.example", SourceType: "user_local", AccessClass: "public"}
	policy := store.SourceDiscoveryDomainPolicy{Domain: "a.example", SourceType: "user_local", AccessClass: "public"}
	for want, change := range map[string]func(*store.SourceDiscoveryInput){
		"":                                  func(*store.SourceDiscoveryInput) {},
		"work_query is required":            func(i *store.SourceDiscoveryInput) { i.WorkQuery = " " },
		"unsupported allowed source type":   func(i *store.SourceDiscoveryInput) { i.AllowedSourceTypes = []string{"user_local", "anything"} },
		"allowed_source_types is required":  func(i *store.SourceDiscoveryInput) { i.AllowedSourceTypes = nil },
		"requires a bare DNS domain":        func(i *store.SourceDiscoveryInput) { i.DomainPolicies[0].Domain = "https://a.example" },
		"every domain policy requires":      func(i *store.SourceDiscoveryInput) { i.DomainPolicies[0].Domain = " . " },
		"domain policy must use":            func(i *store.SourceDiscoveryInput) { i.DomainPolicies[0].SourceType = "community_wiki" },
		"approved source_type and":          func(i *store.SourceDiscoveryInput) { i.DomainPolicies[0].AccessClass = "" },
		"was not approved for this job":     func(i *store.SourceDiscoveryInput) { i.Sources[0].SourceType = "official_primary" },
		"every source requires access_clas": func(i *store.SourceDiscoveryInput) { i.Sources[0].AccessClass = " " },
	} {
		input := store.SourceDiscoveryInput{WorkQuery: "x", AllowedSourceTypes: []string{" user_local "}, Sources: []store.SourceDiscoverySource{source}, DomainPolicies: []store.SourceDiscoveryDomainPolicy{policy}}
		change(&input)
		if got := errorString(validateSourceDiscoveryInput(input)); (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestDiscoveryCreateWithoutSources(t *testing.T) {
	st := &discoveryStore{}
	_, call := discoveryServer(st)
	code, answer := call("POST", "/jobs/v1", `{"work_id":"work-1","continuity_id":"continuity-1","allowed_source_types":["user_local"]}`)
	if code != http.StatusCreated || answer["job_id"] != "job-1" || st.updates != 1 {
		t.Fatalf("%d %v", code, answer)
	}
	if staging := mapFromAny(st.job.Result["staging"]); staging["status"] != "completed" || staging["review_status"] != "pending" {
		t.Errorf("staging %v", staging)
	}
	if st.job.Input["work_query"] != "Neutral Tale" || st.job.Input["work_type"] != "novel" {
		t.Errorf("input %v", st.job.Input)
	}
	// The scope does not exist: the job stays, and tells that nothing was kept.
	code, answer = call("POST", "/jobs/v1", `{"work_id":"work-1","continuity_id":"another","allowed_source_types":["user_local"]}`)
	if staging := mapFromAny(mapFromAny(answer["result"])["staging"]); code != http.StatusCreated || staging["status"] != "failed" || staging["error"] == "" {
		t.Errorf("%d %v", code, answer)
	}
}

func TestDiscoveryAdmission(t *testing.T) {
	evidence := []any{map[string]any{"source_url": "https://wiki.example/a", "document_sha256": "a", "source_type": "community_wiki", "locator": map[string]any{"type": "p", "value": "1"}, "evidence_excerpt": "Mina reads."}}
	batch := map[string]any{"admission_preview": map[string]any{"eligible_batch": []any{map[string]any{"kind": "entity", "name": "Mina", "evidence_excerpt": "Mina reads.", "evidence_set": evidence, "independent_source_count": 2}}}}
	st := &discoveryStore{job: boundJob(batch)}
	_, call := discoveryServer(st)
	code, answer := call("POST", "/jobs/job-1/admit/v1", `{"work_id":"work-1","continuity_id":"continuity-1","confirm_evidence_validated_batch":true}`)
	if code != 200 || answer["status"] != "admitted" || mapFromAny(answer["counts"])["entities"] != 1.0 || len(st.entities) != 1 || answer["index_status"] == "completed" {
		t.Errorf("%d %v", code, answer)
	}
	if code, answer := call("POST", "/jobs/job-1/admit/v1", `{"work_id":"work-1","continuity_id":"another","confirm_evidence_validated_batch":true}`); code != 400 || len(st.entities) != 1 {
		t.Errorf("an unknown continuity: %d %v", code, answer)
	}
}

func TestDiscoveryAnalysisGoesOnAfterAFailure(t *testing.T) {
	words := []string{"alpha", "bravo", "charlie"}
	sections := []any{}
	for i, word := range words {
		sections = append(sections, section(i+1, "doc-"+word, strings.Repeat(word+" ", 1500))) // one of them fills a request
	}
	st := &discoveryStore{job: boundJob(map[string]any{"section_candidates": sections, "extraction_contract": sourceCandidateExtractionContract})}
	for _, word := range words {
		st.stored = append(st.stored, store.ReferenceDocument{DocumentID: "id-" + word, ContentHash: "doc-" + word})
	}
	srv, _ := discoveryServer(st)
	input, err := sourceDiscoveryInputFromJob(st.job)
	if err != nil {
		t.Fatal(err)
	}
	done := criticAnswer(`{"records":[],"follow_up_queries":[],"examined_source_refs":["s1"],"incomplete_source_refs":[]}`)
	analyse := func() (map[string]any, []map[string]any, error) {
		progress := []map[string]any{}
		got, err := srv.runSourceDiscoveryCorpusAnalysis(context.Background(), st, st, "job-1", input, discoveryCritic(t), func(p map[string]any) { progress = append(progress, p) })
		return got, progress, err
	}
	counts := func() string {
		e := mapFromAny(st.job.Result["extraction"])
		return fmt.Sprintln(e["status"], e["processed_sections"], e["remaining_sections"], e["llm_call_count"], e["processed_document_count"], e["remaining_document_count"])
	}

	// The first request works, the second fails, and so does the second pass.
	asked := answerWith(t, done, "lost", "lost")
	got, progress, err := analyse()
	if err == nil || !strings.Contains(err.Error(), "stopped after 1 of 3 sections") || !strings.Contains(err.Error(), "connection lost") || got != nil {
		t.Fatalf("a failure must be told: %v %v", got, err)
	}
	if len(*asked) != 3 || len(progress) != 1 || progress[0]["processed"] != 1 || progress[0]["remaining_sections"] != 2 {
		t.Errorf("%d requests, progress %v", len(*asked), progress)
	}
	if counts() != "failed 1 2 2 1 2\n" || len(st.parsed) != 1 {
		t.Errorf("after the failure: %s, parsed %v", counts(), st.parsed)
	}

	// Later only the two that are left are asked for.
	st.parsed = nil
	asked = answerWith(t, done, done)
	got, _, err = analyse()
	if err != nil || len(*asked) != 2 || got["status"] != "completed" || got["processed_sections"] != 2 || got["total_processed_sections"] != 3 || got["remaining_sections"] != 0 ||
		got["termination_reason"] != "coverage_saturation" || got["llm_call_count"] != int64(4) || got["analysis_passes"] != 1 {
		t.Errorf("%d requests: %v %v", len(*asked), got, err)
	}
	if raw := jsonText(t, (*asked)[0].body); strings.Contains(raw, "alpha") {
		t.Error("the finished section was sent again")
	}
	if want := []string{"id-alpha=parsed", "id-bravo=parsed", "id-charlie=parsed"}; !reflect.DeepEqual(st.parsed, want) {
		t.Errorf("parsed %v", st.parsed)
	}
	// Once more: there is nothing to do.
	asked = answerWith(t)
	if got, _, err := analyse(); err != nil || got["processed_sections"] != 0 || got["analysis_passes"] != 0 || len(*asked) != 0 {
		t.Errorf("%v %v", got, err)
	}
}

func jsonText(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestDiscoveryAnalysisThatFailsAtOnce(t *testing.T) {
	// The old contract does not count: the analysis starts anew, at 0.
	st := &discoveryStore{job: boundJob(map[string]any{"section_candidates": []any{section(1, "a", "one"), section(2, "a", "two")},
		"extraction": map[string]any{"processed_sections": 1, "accepted_candidates": 5, "aggregate": true}})}
	srv, _ := discoveryServer(st)
	input, _ := sourceDiscoveryInputFromJob(st.job)
	answerWith(t, "lost")
	job, err := srv.resumeSourceDiscoveryJob(context.Background(), st, st, st.copied(st.job), input, discoveryCritic(t))
	if err != nil || job.State != "insufficient_source_coverage" {
		t.Fatalf("%v %v", job, err)
	}
	e := mapFromAny(job.Result["extraction"])
	if fmt.Sprintln(e["status"], e["processed_sections"], e["remaining_sections"], e["remaining_document_count"], e["accepted_candidates"]) != "failed 0 2 1 <nil>\n" {
		t.Errorf("%v", e)
	}
	if job.Result["extraction_contract"] != sourceCandidateExtractionContract || mapFromAny(job.Result["reanalysis"])["offset_reset"] != true {
		t.Errorf("%v", job.Result)
	}
}

func TestDiscoveryAnalysisStops(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	hash := map[string]any{"observations": []any{map[string]any{"document_sha256": "a", "final_url": "https://wiki.example/a"}, map[string]any{}}}
	for name, tc := range map[string]struct {
		ctx    context.Context
		result map[string]any
		broken string
		want   error
	}{
		"cancelled":     {cancelled, nil, "", context.Canceled},
		"no job":        {context.Background(), nil, "get", errDiscoveryStore},
		"no documents":  {context.Background(), hash, "documents", errDiscoveryStore},
		"not saved":     {context.Background(), hash, "update", errDiscoveryStore},
		"not saved too": {context.Background(), map[string]any{"section_candidates": []any{section(1, "a", "x")}}, "update", errDiscoveryStore},
	} {
		st := &discoveryStore{job: boundJob(tc.result), broken: map[string]error{tc.broken: errDiscoveryStore},
			stored: []store.ReferenceDocument{{DocumentID: "id-a", ContentHash: "a", RawRetention: "full", RawText: "Mina reads."}}}
		srv, _ := discoveryServer(st)
		got, err := srv.runSourceDiscoveryCorpusAnalysis(tc.ctx, st, st, "job-1", store.SourceDiscoveryInput{WorkID: "work-1", ContinuityID: "continuity-1"}, completeTurnLLMConfig{}, func(map[string]any) {})
		if got != nil || !errors.Is(err, tc.want) {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	// Without a model the texts are only divided; that is told as unfinished.
	st := &discoveryStore{job: boundJob(hash), stored: []store.ReferenceDocument{
		{DocumentID: "id-a", ContentHash: "a", RawRetention: "full", RawText: "Mina reads."}, {ContentHash: "a", RawRetention: "none", RawText: "x"}, {ContentHash: "a", RawRetention: "full"}, {ContentHash: "z", RawRetention: "full", RawText: "x"}}}
	srv, _ := discoveryServer(st)
	got, err := srv.runSourceDiscoveryCorpusAnalysis(context.Background(), st, st, "job-1", store.SourceDiscoveryInput{WorkID: "work-1", ContinuityID: "continuity-1"}, completeTurnLLMConfig{}, func(map[string]any) {})
	if err != nil || got["termination_reason"] != "operational_limit_reached" || got["remaining_sections"] != 1 || got["llm_call_count"] != int64(0) {
		t.Errorf("%v %v", got, err)
	}
	if made := sliceMapFromAny(st.job.Result["section_candidates"]); len(made) != 1 || made[0]["source_url"] != "https://wiki.example/a" || made[0]["document_sha256"] != "a" {
		t.Errorf("sections %v", made)
	}
}

func TestDiscoveryCompleteRunsInTheBackground(t *testing.T) {
	st := &discoveryStore{job: boundJob(map[string]any{})}
	srv, call := discoveryServer(st)
	srv.AdminJobs = nil
	srv.updateRuntimeConfig(map[string]any{"criticProvider": "openai", "criticApiKey": "k", "criticEndpoint": "https://critic.example/v1", "criticModel": "m", "criticTimeout": 5})
	code, answer := call("POST", "/jobs/job-1/complete/v1", "{}")
	id := stringFromMap(answer, "job_id")
	if code != http.StatusAccepted || id == "" || answer["kind"] != "source_discovery_corpus_analysis" {
		t.Fatalf("%d %v", code, answer)
	}
	for revision := uint64(0); ; {
		now, changed, ok := srv.AdminJobs.observe(id, revision)
		if !ok {
			t.Fatal("the job is unknown")
		}
		if now["status"] == "completed" {
			if result := mapFromAny(now["result"]); result["source_job_id"] != "job-1" || result["remaining_sections"] != 0 {
				t.Errorf("result %v", result)
			}
			return
		}
		if now["status"] == "failed" {
			t.Fatalf("%v", now)
		}
		<-changed
	}
}
