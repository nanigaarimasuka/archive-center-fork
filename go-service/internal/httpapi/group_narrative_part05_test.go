package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/vector"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

type narrativeFakeVectorStore struct {
	deleteCalled    bool
	deleteSessionID string
	deleteErr       error
}

func (f *narrativeFakeVectorStore) Search(ctx context.Context, sessionID string, vec []float32, limit int, filter string) ([]vector.VectorDocument, error) {
	return nil, vector.ErrNotEnabled
}

func (f *narrativeFakeVectorStore) Upsert(ctx context.Context, sessionID string, docs []vector.VectorDocument) error {
	return vector.ErrNotEnabled
}

func (f *narrativeFakeVectorStore) DeleteSession(ctx context.Context, sessionID string) error {
	f.deleteCalled = true
	f.deleteSessionID = sessionID
	return f.deleteErr
}

func (f *narrativeFakeVectorStore) Rebuild(ctx context.Context, sessionID string) error {
	return vector.ErrNotEnabled
}

func (f *narrativeFakeVectorStore) Health(ctx context.Context) (vector.HealthSnapshot, error) {
	return vector.HealthSnapshot{Status: "ok"}, nil
}

func (f *narrativeFakeVectorStore) Count(ctx context.Context, sessionID string) (int, error) {
	return 0, vector.ErrNotEnabled
}

func (f *narrativeFakeVectorStore) Close(ctx context.Context) error { return nil }

type drainingSessionDeleteStore struct {
	*narrativeFakeStore
	deleteStarted chan struct{}
}

func (f *drainingSessionDeleteStore) DeleteSession(ctx context.Context, sid string) error {
	close(f.deleteStarted)
	return f.narrativeFakeStore.DeleteSession(ctx, sid)
}

func TestSessionDeleteRejectsNonManualRequestsWithoutMutation(t *testing.T) {
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	fake := &narrativeFakeStore{}
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	for _, path := range []string{
		"/sessions/sess-auto",
		"/sessions/sess-auto?req_source=risu_plugin_chat_delete",
	} {
		req := httptest.NewRequest(http.MethodDelete, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("path=%s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
	if fake.deleteSessionCalled {
		t.Fatal("non-manual session delete reached the store")
	}
}

func TestSessionDeleteShadowNoMutation(t *testing.T) {
	mux := http.NewServeMux()
	srv := setupTestServer()
	srv.Store = &narrativeFakeStore{}
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodDelete, "/sessions/sess-shadow?req_source=timeline_manual_delete", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["deleted"] != false {
		t.Errorf("deleted = %v, want false", resp["deleted"])
	}
	if resp["mutation_enabled"] != false {
		t.Errorf("mutation_enabled = %v, want false", resp["mutation_enabled"])
	}
}

func TestSessionDeleteLiveExecutes(t *testing.T) {
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority

	fake := &narrativeFakeStore{}
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil
	vs := &narrativeFakeVectorStore{}
	srv.Vector = vs

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodDelete, "/sessions/sess-live?req_source=timeline_manual_delete", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !fake.deleteSessionCalled {
		t.Error("DeleteSession was not called")
	}
	if !vs.deleteCalled {
		t.Error("Vector DeleteSession was not called")
	}
	if vs.deleteSessionID != "sess-live" {
		t.Errorf("vector deleteSessionID = %s, want sess-live", vs.deleteSessionID)
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["deleted"] != true {
		t.Errorf("deleted = %v, want true", resp["deleted"])
	}
	if resp["mutation_enabled"] != true {
		t.Errorf("mutation_enabled = %v, want true", resp["mutation_enabled"])
	}
	vc, ok := resp["vector_cleanup"].(map[string]any)
	if !ok {
		t.Fatalf("vector_cleanup is not an object, got %T", resp["vector_cleanup"])
	}
	if vc["attempted"] != true {
		t.Errorf("vector_cleanup.attempted = %v, want true", vc["attempted"])
	}
	if vc["ok"] != true {
		t.Errorf("vector_cleanup.ok = %v, want true", vc["ok"])
	}
	if len(fake.auditLogs) == 0 {
		t.Fatal("expected session_delete audit log")
	}
	var audit *store.AuditLog
	for i := range fake.auditLogs {
		if fake.auditLogs[i].EventType == "session_delete" {
			audit = &fake.auditLogs[i]
			break
		}
	}
	if audit == nil {
		t.Fatalf("session_delete audit missing from %#v", fake.auditLogs)
	}
	if audit.ChatSessionID != "sess-live" {
		t.Fatalf("chat_session_id = %q, want sess-live", audit.ChatSessionID)
	}
	if audit.TargetType != "session" {
		t.Fatalf("target_type = %q, want session", audit.TargetType)
	}
}

func TestSessionDeleteDrainsAcceptedFinalWorkerBeforeDeleting(t *testing.T) {
	const sid = "sess-delete-drain"
	base := &narrativeFakeStore{}
	fake := &drainingSessionDeleteStore{
		narrativeFakeStore: base,
		deleteStarted:      make(chan struct{}),
	}
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil
	srv.SourceAcceptances = newCompleteTurnSourceAcceptanceLedger()
	decision := completeTurnSourceAcceptanceDecision{
		Enabled: true, Accepted: true, Revision: "revision-delete-drain",
	}
	srv.SourceAcceptances.current[sourceAcceptanceStateKey(sid, 1)] = completeTurnSourceAcceptanceState{
		SessionID: sid, TurnIndex: 1, Revision: decision.Revision,
		ObservedAtMS: 1000, Lifecycle: "active_final",
	}
	workerCtx, releaseWorker := srv.completeTurnSourceAcceptanceProcessingContext(
		context.Background(), decision, sid, 1,
	)

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	req := httptest.NewRequest(http.MethodDelete, "/sessions/"+sid+"?req_source=timeline_manual_delete", nil)
	rec := httptest.NewRecorder()
	handlerDone := make(chan struct{})
	go func() {
		defer close(handlerDone)
		mux.ServeHTTP(rec, req)
	}()

	select {
	case <-workerCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("session delete did not cancel the in-flight accepted-final worker")
	}
	select {
	case <-fake.deleteStarted:
		t.Fatal("DeleteSession started before the canceled complete-turn worker drained")
	default:
	}

	releaseWorker()
	select {
	case <-handlerDone:
	case <-time.After(time.Second):
		t.Fatal("session delete did not resume after the complete-turn worker drained")
	}
	if rec.Code != http.StatusOK || !base.deleteSessionCalled {
		t.Fatalf("delete response=%d body=%s called=%v", rec.Code, rec.Body.String(), base.deleteSessionCalled)
	}
	srv.SourceAcceptances.mu.Lock()
	invalidation := srv.SourceAcceptances.invalidations[sid]
	srv.SourceAcceptances.mu.Unlock()
	if invalidation.FromTurn != 1 || invalidation.ObservedAtMS <= 1000 {
		t.Fatalf("post-delete source acceptance fence=%+v", invalidation)
	}
	hasInvalidationAudit := false
	for i := range base.auditLogs {
		if base.auditLogs[i].EventType == sourceAcceptanceInvalidationEvent {
			hasInvalidationAudit = true
			break
		}
	}
	if !hasInvalidationAudit {
		t.Fatalf("durable source acceptance invalidation audit missing: %#v", base.auditLogs)
	}
}

func TestSessionDeleteLiveVectorWarning(t *testing.T) {
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority

	fake := &narrativeFakeStore{}
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil
	vs := &narrativeFakeVectorStore{deleteErr: vector.ErrNotEnabled}
	srv.Vector = vs

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodDelete, "/sessions/sess-vec-warn?req_source=timeline_manual_delete", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp["status"] != "ok" {
		t.Errorf("status = %v, want ok", resp["status"])
	}
	vc, ok := resp["vector_cleanup"].(map[string]any)
	if !ok {
		t.Fatalf("vector_cleanup is not an object, got %T", resp["vector_cleanup"])
	}
	if vc["ok"] != true {
		t.Errorf("vector_cleanup.ok = %v, want true", vc["ok"])
	}
	if vc["warning"] != "vector store is not enabled" {
		t.Errorf("vector_cleanup.warning = %v, want 'vector store is not enabled'", vc["warning"])
	}
}

func TestSessionDeleteLiveStoreError(t *testing.T) {
	cfg := config.Default()
	cfg.StoreMode = config.StoreModeMariaDBAuthority

	fake := &narrativeFakeStore{deleteSessionErr: errors.New("db failure")}
	srv := NewServer(cfg)
	srv.Store = fake
	srv.StoreOpenError = nil

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodDelete, "/sessions/sess-err?req_source=timeline_manual_delete", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}
