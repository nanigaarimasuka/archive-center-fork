package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// Test 20: POST /search excludes chat_log_count and effective_input_count (Python 0.8 parity)
func TestSearchExcludesChatLogAndEffectiveInputCounts(t *testing.T) {
	ts, _ := time.Parse(time.RFC3339, "2026-01-15T12:00:00Z")
	fake := &memoryFakeStore{
		chatLogs: []store.ChatLog{
			{ID: 1, ChatSessionID: "sess-src", TurnIndex: 1, Role: "user", Content: "hi", CreatedAt: ts},
			{ID: 2, ChatSessionID: "sess-src", TurnIndex: 2, Role: "assistant", Content: "hello", CreatedAt: ts},
		},
		effectiveInput: &store.EffectiveInput{ID: 1, ChatSessionID: "sess-src", TurnIndex: 1, EffectiveInput: "greet"},
	}
	cfg := config.Default()
	srv := NewServer(cfg)
	srv.Store = fake

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := `{"user_input":"hello","chat_session_id":"sess-src","top_k":5}`
	req := httptest.NewRequest(http.MethodPost, "/search", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := resp["chat_log_count"]; ok {
		t.Errorf("chat_log_count should not be present in Python-compatible response")
	}
	if _, ok := resp["effective_input_count"]; ok {
		t.Errorf("effective_input_count should not be present in Python-compatible response")
	}
}

// fakeVectorStore implements vector.VectorStore for chroma-shadow R1 tests.
type fakeVectorStore struct {
	healthSnapshot vector.HealthSnapshot
	healthErr      error
	countResult    int
	countErr       error
	searchResults  []vector.VectorDocument
	memoryResults  []vector.VectorDocument
	searchErr      error
	searchMu       sync.Mutex // prepare-turn recall searches run concurrently
	searchCalls    int
	searchLimit    int
	searchFilter   string
	searchFilters  []string
	searchVector   []float32
	deleteDocIDs   []string
	deleteDocErr   error
}

func (f *fakeVectorStore) Search(ctx context.Context, sessionID string, v []float32, limit int, filter string) ([]vector.VectorDocument, error) {
	f.searchMu.Lock()
	defer f.searchMu.Unlock()
	f.searchCalls++
	f.searchLimit = limit
	f.searchFilter = filter
	f.searchFilters = append(f.searchFilters, filter)
	f.searchVector = append([]float32(nil), v...)
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	if strings.Contains(filter, `tier == "memory"`) && f.memoryResults != nil {
		return f.memoryResults, nil
	}
	if f.searchResults != nil {
		return f.searchResults, nil
	}
	return nil, vector.ErrNotEnabled
}

func (f *fakeVectorStore) Upsert(ctx context.Context, sessionID string, docs []vector.VectorDocument) error {
	return vector.ErrNotEnabled
}

func (f *fakeVectorStore) DeleteSession(ctx context.Context, sessionID string) error {
	return vector.ErrNotEnabled
}

func (f *fakeVectorStore) DeleteDocuments(ctx context.Context, ids []string) error {
	f.deleteDocIDs = append(f.deleteDocIDs, ids...)
	return f.deleteDocErr
}

func (f *fakeVectorStore) Rebuild(ctx context.Context, sessionID string) error {
	return vector.ErrNotEnabled
}

func (f *fakeVectorStore) Health(ctx context.Context) (vector.HealthSnapshot, error) {
	return f.healthSnapshot, f.healthErr
}

func (f *fakeVectorStore) Count(ctx context.Context, sessionID string) (int, error) {
	return f.countResult, f.countErr
}

func (f *fakeVectorStore) Close(ctx context.Context) error {
	return nil
}

func TestExplorerPatchMemoryWritesAuditAndChangedAt(t *testing.T) {
	fake := &memoryFakeStore{
		memories: []store.Memory{
			{
				ID:            42,
				ChatSessionID: "sess-edit",
				TurnIndex:     2,
				SummaryJSON:   `{"summary":"old"}`,
				Importance:    0.3,
				PlaceWing:     "old-wing",
				PlaceRoom:     "old-room",
				CreatedAt:     time.Date(2026, 5, 30, 1, 2, 3, 0, time.UTC),
			},
		},
	}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := []byte(`{"chat_session_id":"sess-edit","summary_json":"{\"summary\":\"new\"}","importance":0.91,"archive_wing":"A","archive_room":"R"}`)
	req := httptest.NewRequest(http.MethodPatch, "/explorer/memories/42", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(fake.updatedMemory) != 1 {
		t.Fatalf("updatedMemory len = %d, want 1", len(fake.updatedMemory))
	}
	if got := fake.memories[0].Importance; got != 0.91 {
		t.Fatalf("importance = %.2f, want 0.91", got)
	}
	if len(fake.auditLogs) == 0 {
		t.Fatal("expected manual_edit audit log")
	}
	audit := fake.auditLogs[0]
	if audit.EventType != "manual_edit" || audit.TargetType != "memory" || audit.TargetID != 42 {
		t.Fatalf("unexpected audit: %#v", audit)
	}
	if !strings.Contains(audit.DetailsJSON, "changed_at") || !strings.Contains(audit.DetailsJSON, "updated_fields") {
		t.Fatalf("audit details missing history fields: %s", audit.DetailsJSON)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["audit_written"] != true || resp["changed_at"] == "" {
		t.Fatalf("response missing audit/changed_at: %#v", resp)
	}
	if resp["status"] != "partial_error" || mapFromAny(resp["vector_sync"])["reason"] != "durable_vector_sync_unavailable" {
		t.Fatalf("canonical edit must remain explicit when vector sync is unavailable: %#v", resp)
	}
}

type explorerManualEditVectorStore struct {
	*memoryFakeStore
	sources []store.MemorySourceRevision
	queued  []*store.MemoryVectorOutboxItem
}

func (f *explorerManualEditVectorStore) ListActiveSourceRevisions(context.Context, string, int, int) ([]store.MemorySourceRevision, error) {
	return append([]store.MemorySourceRevision(nil), f.sources...), nil
}

func (f *explorerManualEditVectorStore) EnqueueMemoryVectorOperation(_ context.Context, item *store.MemoryVectorOutboxItem) (bool, error) {
	copyItem := *item
	f.queued = append(f.queued, &copyItem)
	return true, nil
}

func (f *explorerManualEditVectorStore) ClaimMemoryVectorOperations(context.Context, string, time.Time, time.Duration) ([]*store.MemoryVectorOutboxItem, error) {
	return nil, nil
}

func (f *explorerManualEditVectorStore) CompleteMemoryVectorOperation(context.Context, int64, string, time.Time) error {
	return nil
}

func (f *explorerManualEditVectorStore) FailMemoryVectorOperation(context.Context, int64, string, time.Time, time.Time, bool, string) error {
	return nil
}

func TestExplorerPatchMemoryQueuesEditedSearchDocument(t *testing.T) {
	base := &memoryFakeStore{memories: []store.Memory{{
		ID: 42, ChatSessionID: "sess-edit", TurnIndex: 2,
		SummaryJSON: `{"turn_summary":"old memory"}`, Importance: 0.3,
	}}}
	fake := &explorerManualEditVectorStore{
		memoryFakeStore: base,
		sources: []store.MemorySourceRevision{{
			ChatSessionID: "sess-edit", TurnIndex: 2,
			SourceRevision: "revision-2", LifecycleState: "active", DerivedAdmissionState: "committed",
		}},
	}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodPatch, "/explorer/memories/42", bytes.NewReader([]byte(
		`{"chat_session_id":"sess-edit","summary_json":"{\"turn_summary\":\"corrected memory\"}"}`,
	)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(fake.queued) != 1 {
		t.Fatalf("queued vector operations = %d, want 1", len(fake.queued))
	}
	queued := fake.queued[0]
	if queued.Operation != "upsert" || queued.Status != "needs_embedding" || queued.EmbeddingReady ||
		queued.RequiredSourceState != "active" || queued.SourceRevision != "revision-2" ||
		queued.DocumentID != "memory:sess-edit:42" {
		t.Fatalf("queued vector operation = %#v", queued)
	}
	var document vector.VectorDocument
	if err := json.Unmarshal([]byte(queued.DocumentJSON), &document); err != nil {
		t.Fatalf("decode vector document: %v", err)
	}
	if !strings.Contains(document.DocumentText, "corrected memory") || strings.Contains(document.DocumentText, "old memory") {
		t.Fatalf("vector document text = %q", document.DocumentText)
	}
	if document.Metadata["source_revision"] != "revision-2" ||
		document.Metadata["index_identity"] != store.MemoryPublicProjectionIndex {
		t.Fatalf("vector document metadata = %#v", document.Metadata)
	}
	if err := verifyMemoryVectorUpsertReadback(queued, document, []vector.VectorDocument{document}); err != nil {
		t.Fatalf("edited vector document does not satisfy outbox readback contract: %v", err)
	}
	var response map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	vectorSync := mapFromAny(response["vector_sync"])
	if response["status"] != "ok" || vectorSync["ok"] != true || vectorSync["queued"] != true {
		t.Fatalf("response = %#v", response)
	}
}

func TestExplorerPatchMemoryRejectsInvalidSummaryJSON(t *testing.T) {
	fake := &memoryFakeStore{
		memories: []store.Memory{
			{ID: 42, ChatSessionID: "sess-edit", SummaryJSON: `{"summary":"old"}`},
		},
	}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := []byte(`{"chat_session_id":"sess-edit","summary_json":"{\"summary\": "}`)
	req := httptest.NewRequest(http.MethodPatch, "/explorer/memories/42", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if len(fake.updatedMemory) != 0 {
		t.Fatalf("invalid summary_json should not update memory, got %d updates", len(fake.updatedMemory))
	}
	if len(fake.auditLogs) != 0 {
		t.Fatalf("invalid summary_json should not write audit, got %d logs", len(fake.auditLogs))
	}
	if !strings.Contains(rec.Body.String(), "summary_json") {
		t.Fatalf("error body should name summary_json: %s", rec.Body.String())
	}
}

func TestExplorerPatchMemoryRejectsForeignSession(t *testing.T) {
	fake := &memoryFakeStore{
		memories: []store.Memory{{ID: 42, ChatSessionID: "other-session", Importance: 0.3}},
	}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	req := httptest.NewRequest(http.MethodPatch, "/explorer/memories/42", bytes.NewReader([]byte(`{"chat_session_id":"sess-edit","importance":0.91}`)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	if len(fake.updatedMemory) != 0 {
		t.Fatalf("foreign session should not update memory, got %d updates", len(fake.updatedMemory))
	}
	if len(fake.auditLogs) != 0 {
		t.Fatalf("foreign session should not write audit, got %d logs", len(fake.auditLogs))
	}
}

func TestExplorerPatchMemoryShadowGuardOutsideWriteMode(t *testing.T) {
	srv := NewServer(config.Default())
	srv.Store = &memoryFakeStore{}

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	req := httptest.NewRequest(http.MethodPatch, "/explorer/memories/42", bytes.NewReader([]byte(`{"chat_session_id":"sess-edit","importance":0.91}`)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
}

func TestExplorerPatchKGTripleWritesAuditAndChangedAt(t *testing.T) {
	fake := &memoryFakeStore{
		kgTriples: []store.KGTriple{
			{ID: 7, ChatSessionID: "sess-edit", Subject: "old-a", Predicate: "old-p", Object: "old-b"},
		},
	}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := []byte(`{"chat_session_id":"sess-edit","subject":"new-a","predicate":"new-p","object":"new-b","valid_from":2,"valid_to":null}`)
	req := httptest.NewRequest(http.MethodPatch, "/explorer/kg_triples/7", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(fake.updatedKG) != 1 {
		t.Fatalf("updatedKG len = %d, want 1", len(fake.updatedKG))
	}
	if got := fake.kgTriples[0].Predicate; got != "new-p" {
		t.Fatalf("predicate = %q, want new-p", got)
	}
	if fake.kgTriples[0].ValidFrom != 2 {
		t.Fatalf("valid_from = %#v, want 2", fake.kgTriples[0].ValidFrom)
	}
	if len(fake.auditLogs) == 0 {
		t.Fatal("expected manual_edit audit log")
	}
	audit := fake.auditLogs[0]
	if audit.EventType != "manual_edit" || audit.TargetType != "kg_triple" || audit.TargetID != 7 {
		t.Fatalf("unexpected audit: %#v", audit)
	}
	if !strings.Contains(audit.DetailsJSON, "changed_at") || !strings.Contains(audit.DetailsJSON, "updated_fields") {
		t.Fatalf("audit details missing history fields: %s", audit.DetailsJSON)
	}
}

func TestExplorerPatchEvidenceReviewWritesAuditAndChangedAt(t *testing.T) {
	fake := &memoryFakeStore{
		evidenceItems: []store.DirectEvidence{
			{
				ID:                  9,
				ChatSessionID:       "sess-edit",
				ArchiveState:        "candidate",
				CaptureVerification: "pending",
				CommittedGate:       "none",
			},
		},
	}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	body := []byte(`{"chat_session_id":"sess-edit","capture_verification":"verified","review_note":"manual check"}`)
	req := httptest.NewRequest(http.MethodPatch, "/explorer/direct-evidence/9/review", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(fake.updatedEvidence) != 1 {
		t.Fatalf("updatedEvidence len = %d, want 1", len(fake.updatedEvidence))
	}
	if got := fake.evidenceItems[0].CaptureVerification; got != "verified" {
		t.Fatalf("capture_verification = %q, want verified", got)
	}
	if len(fake.auditLogs) == 0 {
		t.Fatal("expected manual_edit audit log")
	}
	audit := fake.auditLogs[0]
	if audit.EventType != "manual_edit" || audit.TargetType != "direct_evidence" || audit.TargetID != 9 {
		t.Fatalf("unexpected audit: %#v", audit)
	}
	if !strings.Contains(audit.DetailsJSON, "changed_at") || !strings.Contains(audit.DetailsJSON, "manual check") {
		t.Fatalf("audit details missing history fields: %s", audit.DetailsJSON)
	}
}

func TestExplorerPatchEvidenceTextTrimsAuditsAndQueuesVector(t *testing.T) {
	base := &memoryFakeStore{evidenceItems: []store.DirectEvidence{{
		ID: 9, ChatSessionID: "sess-edit", EvidenceKind: "dialogue",
		EvidenceText: "old evidence", TurnAnchor: 4, SourceTurnStart: 4, SourceTurnEnd: 4,
		ArchiveState: "committed", CaptureVerification: "verified",
	}}}
	fake := &explorerManualEditVectorStore{
		memoryFakeStore: base,
		sources: []store.MemorySourceRevision{{
			ChatSessionID: "sess-edit", TurnIndex: 4,
			SourceRevision: "revision-4", LifecycleState: "active", DerivedAdmissionState: "committed",
		}},
	}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodPatch, "/explorer/direct-evidence/9", bytes.NewReader([]byte(
		`{"chat_session_id":"sess-edit","evidence_text":"  corrected evidence  "}`,
	)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := fake.evidenceItems[0].EvidenceText; got != "corrected evidence" {
		t.Fatalf("evidence_text = %q, want trimmed corrected evidence", got)
	}
	if len(fake.queued) != 1 {
		t.Fatalf("queued vector operations = %d, want 1", len(fake.queued))
	}
	queued := fake.queued[0]
	if queued.Operation != "upsert" || queued.Status != "needs_embedding" || queued.EmbeddingReady ||
		queued.DocumentID != "evidence:sess-edit:9" || queued.SourceRevision != "revision-4" {
		t.Fatalf("queued vector operation = %#v", queued)
	}
	var document vector.VectorDocument
	if err := json.Unmarshal([]byte(queued.DocumentJSON), &document); err != nil {
		t.Fatalf("decode vector document: %v", err)
	}
	if !strings.Contains(document.DocumentText, "corrected evidence") || strings.Contains(document.DocumentText, "old evidence") {
		t.Fatalf("vector document text = %q", document.DocumentText)
	}
	if len(fake.auditLogs) != 1 || !strings.Contains(fake.auditLogs[0].DetailsJSON, `"evidence_text":"old evidence"`) ||
		!strings.Contains(fake.auditLogs[0].DetailsJSON, "corrected evidence") {
		t.Fatalf("audit does not retain previous and updated evidence text: %#v", fake.auditLogs)
	}
	var response map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response["status"] != "ok" || mapFromAny(response["vector_sync"])["queued"] != true {
		t.Fatalf("response = %#v", response)
	}
	fields, _ := response["updated_fields"].([]any)
	if len(fields) != 1 || fields[0] != "evidence_text" {
		t.Fatalf("updated_fields = %#v", response["updated_fields"])
	}
}

func TestExplorerPatchEvidenceTextRejectsBlankValue(t *testing.T) {
	fake := &memoryFakeStore{evidenceItems: []store.DirectEvidence{{
		ID: 9, ChatSessionID: "sess-edit", EvidenceText: "old evidence",
	}}}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodPatch, "/explorer/direct-evidence/9", bytes.NewReader([]byte(
		`{"chat_session_id":"sess-edit","evidence_text":"   "}`,
	)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if len(fake.updatedEvidence) != 0 || len(fake.auditLogs) != 0 {
		t.Fatalf("blank evidence_text mutated state: updates=%d audits=%d", len(fake.updatedEvidence), len(fake.auditLogs))
	}
	if got := fake.evidenceItems[0].EvidenceText; got != "old evidence" {
		t.Fatalf("evidence_text changed to %q", got)
	}
}
