package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// migrationStore is a copy (number 7) of session "old" in session "new" whose
// methods fail as told. fail is asked by the name of each call.
type migrationStore struct {
	*sessionMigrationPreviewStore
	store.ReferenceLibraryStore
	fail      map[string]error
	runtimes  []store.SessionReferenceBinding
	canonical []store.CanonicalStateLayer
	stitched  *store.SessionStitchResult
	occupancy *store.SessionMigrationOccupancy
	released  error
	keys      map[string]string
	noLock    bool
}

func newMigrationStore() *migrationStore {
	st := &migrationStore{sessionMigrationPreviewStore: &sessionMigrationPreviewStore{Store: store.NewNoopStore()}, fail: map[string]error{}}
	st.memories = []store.Memory{{ID: 11, ChatSessionID: "new", TurnIndex: 1, SummaryJSON: publicMemoryJSON, Evidence: "Mina opens the gate."}}
	for _, id := range []string{"a", "b"} {
		st.vectorDocs = append(st.vectorDocs, store.SessionMigrationVectorDocument{ID: id, MigrationID: 7, Tier: "episode", ChatSessionID: "new", SourceTable: "episode_summaries", SourceRowID: id, DocumentText: "text " + id, EmbeddingJSON: "[1,2]", MigratedFromSessionID: "old"})
	}
	return st
}

const publicMemoryJSON = `{"turn_summary":"Mina opens the gate.","importance_score":7}`

func (st *migrationStore) ListChatLogs(ctx context.Context, sid string, from, to int) ([]store.ChatLog, error) {
	if err := st.fail["chat_logs"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.ListChatLogs(ctx, sid, from, to)
}

func (st *migrationStore) ListEffectiveInputs(ctx context.Context, sid string, from, to int) ([]store.EffectiveInput, error) {
	if err := st.fail["effective_input_logs"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.ListEffectiveInputs(ctx, sid, from, to)
}

func (st *migrationStore) ListMemories(ctx context.Context, sid string, from, to int) ([]store.Memory, error) {
	if err := st.fail["memories"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.ListMemories(ctx, sid, from, to)
}

func (st *migrationStore) ListEvidence(ctx context.Context, sid string) ([]store.DirectEvidence, error) {
	if err := st.fail["direct_evidence"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.ListEvidence(ctx, sid)
}

func (st *migrationStore) ListKGTriples(ctx context.Context, sid string) ([]store.KGTriple, error) {
	if err := st.fail["kg_triples"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.ListKGTriples(ctx, sid)
}

func (st *migrationStore) ListEpisodeSummaries(ctx context.Context, sid string, limit, from, to int) ([]store.EpisodeSummary, error) {
	if err := st.fail["episodes"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.ListEpisodeSummaries(ctx, sid, limit, from, to)
}

func (st *migrationStore) ListProtagonistEntityMemories(ctx context.Context, filter store.ProtagonistEntityMemoryFilter) ([]store.ProtagonistEntityMemory, error) {
	if err := st.fail["subjective_entity_memories"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.ListProtagonistEntityMemories(ctx, filter)
}

func (st *migrationStore) ListCanonicalStateLayers(_ context.Context, sid, _ string) ([]store.CanonicalStateLayer, error) {
	out := []store.CanonicalStateLayer{}
	for _, layer := range st.canonical {
		if layer.ChatSessionID == sid {
			out = append(out, layer)
		}
	}
	return out, st.fail["canonical"]
}

func (st *migrationStore) ListSessionReferenceBindings(_ context.Context, sid string, _ bool) ([]store.SessionReferenceBinding, error) {
	if sid != "old" {
		return nil, nil
	}
	return st.runtimes, st.fail["session_reference_bindings"]
}

func (st *migrationStore) GetSessionReferenceRuntime(_ context.Context, id string) (*store.SessionReferenceRuntime, error) {
	if err := st.fail["session_reference_runtime"]; err != nil {
		return nil, err
	}
	if id == "none" {
		return nil, store.ErrNotFound
	}
	return &store.SessionReferenceRuntime{}, nil
}

func (st *migrationStore) InspectSessionMigrationOccupancy(ctx context.Context, sid string) (store.SessionMigrationOccupancy, error) {
	if st.occupancy != nil {
		return *st.occupancy, st.fail["occupancy"]
	}
	out, _ := st.sessionMigrationPreviewStore.InspectSessionMigrationOccupancy(ctx, sid)
	return out, st.fail["occupancy"]
}

func (st *migrationStore) StitchSessions(_ context.Context, req store.SessionStitchRequest) (*store.SessionStitchResult, error) {
	if got := req.RebuildPublicProjection(publicMemoryJSON, "Mina opens the gate.") + "|" + req.RebuildPublicProjection("{}", ""); !strings.Contains(got, "Mina opens the gate.") || !strings.HasSuffix(got, "|") {
		return nil, errors.New("projection " + got)
	}
	return st.stitched, st.fail["stitch"]
}

func (st *migrationStore) GetSessionMigrationResumeContext(ctx context.Context, req store.SessionMigrationCompleteRequest) (*store.SessionMigrationResumeContext, error) {
	if err := st.fail["resume"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.GetSessionMigrationResumeContext(ctx, req)
}

func (st *migrationStore) GetSessionMigrationVectorParityContext(ctx context.Context, id int64) (*store.SessionMigrationVectorParityContext, error) {
	if err := st.fail["parity context"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.GetSessionMigrationVectorParityContext(ctx, id)
}

func (st *migrationStore) VerifySessionMigrationVectorParity(ctx context.Context, id int64, operation string, ids []string) (*store.SessionMigrationVectorParityResult, error) {
	if err := st.fail["parity"]; err != nil {
		return st.parityResult, err
	}
	if err := st.fail["parity "+operation]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.VerifySessionMigrationVectorParity(ctx, id, operation, ids)
}

func (st *migrationStore) ListSessionMigrationVectorDocuments(ctx context.Context, id int64) ([]store.SessionMigrationVectorDocument, error) {
	if err := st.fail["documents"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.ListSessionMigrationVectorDocuments(ctx, id)
}

func (st *migrationStore) UpdateSessionMigrationVectorStatus(ctx context.Context, id int64, status string, count int, errorsJSON string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_ = st.sessionMigrationPreviewStore.UpdateSessionMigrationVectorStatus(ctx, id, status, count, errorsJSON)
	return st.fail["status"]
}

func (st *migrationStore) ListSessionMigrationSourceKeys(context.Context, int64) (map[string]string, error) {
	return st.keys, st.fail["keys"]
}

func (st *migrationStore) PrepareSessionMigrationSourceLock(ctx context.Context, id int64, reason string) (*store.SessionMigrationLock, error) {
	if err := st.fail["prepare lock"]; err != nil {
		return nil, err
	}
	if st.noLock {
		return nil, nil
	}
	return st.sessionMigrationPreviewStore.PrepareSessionMigrationSourceLock(ctx, id, reason)
}

func (st *migrationStore) ReleaseSessionMigrationSourceLockFence(ctx context.Context, id int64, reason string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	st.lockReason = reason
	_ = st.sessionMigrationPreviewStore.ReleaseSessionMigrationSourceLockFence(ctx, id, reason)
	return st.released
}

func (st *migrationStore) GetSessionMigrationSourceLock(ctx context.Context, sid string) (*store.SessionMigrationLock, error) {
	if err := st.fail["lock"]; err != nil {
		return nil, err
	}
	if st.noLock {
		return nil, nil
	}
	return st.sessionMigrationPreviewStore.GetSessionMigrationSourceLock(ctx, sid)
}

func (st *migrationStore) PreviewSessionMigrationSourceCleanup(ctx context.Context, id int64) (*store.SessionMigrationCleanupPreview, error) {
	if err := st.fail["preview"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.PreviewSessionMigrationSourceCleanup(ctx, id)
}

func (st *migrationStore) RollbackSessionMigration(ctx context.Context, id int64, reason string) (*store.SessionMigrationRollbackResult, error) {
	if err := st.fail["rollback"]; err != nil {
		return nil, err
	}
	return st.sessionMigrationPreviewStore.RollbackSessionMigration(ctx, id, reason)
}

// migrationVectors fail as told; count is asked by the number of the call.
type migrationVectors struct {
	*sessionMigrationPreviewVector
	fail    map[string]error
	counted int
	stored  []vector.VectorDocument
	asked   []string
	limit   int // documents that can be written, when it is set
}

func newMigrationVectors() *migrationVectors {
	return &migrationVectors{sessionMigrationPreviewVector: &sessionMigrationPreviewVector{counts: map[string]int{}}, fail: map[string]error{}}
}

func (v *migrationVectors) Count(ctx context.Context, sid string) (int, error) {
	v.counted++
	if err := v.fail[fmt.Sprint("count ", v.counted)]; err != nil {
		return 0, err
	}
	return v.sessionMigrationPreviewVector.Count(ctx, sid)
}

func (v *migrationVectors) Upsert(ctx context.Context, sid string, docs []vector.VectorDocument) error {
	if v.limit > 0 && len(v.upsertDocs)+len(docs) > v.limit {
		return errBroken
	}
	return v.sessionMigrationPreviewVector.Upsert(ctx, sid, docs)
}

func (v *migrationVectors) DeleteDocuments(ctx context.Context, ids []string) error {
	if err := v.fail["delete"]; err != nil {
		return err
	}
	return v.sessionMigrationPreviewVector.DeleteDocuments(ctx, ids)
}

func (v *migrationVectors) ListDocuments(ctx context.Context, sid string) ([]vector.VectorDocument, error) {
	if err := v.fail["list"]; err != nil {
		return nil, err
	}
	return v.sessionMigrationPreviewVector.ListDocuments(ctx, sid)
}

func (v *migrationVectors) GetEmbeddedDocuments(_ context.Context, ids []string) ([]vector.VectorDocument, error) {
	v.asked = append(v.asked, ids...)
	return v.stored, v.fail["embedded"]
}

type migrationIDs struct {
	*migrationVectors
}

func (migrationIDs) ListDocumentIDs(context.Context, string) ([]string, error) {
	return []string{"a", "b"}, nil
}

// plainVectors can only do what every vector store can.
type plainVectors struct{ vector.VectorStore }

func migrationServer(st store.Store, vectors vector.VectorStore) (*Server, func(path, body string) (int, fields)) {
	srv := &Server{Cfg: config.Config{ChromaEndpoint: "http://127.0.0.1:1"}, Store: st, Vector: vectors}
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	return srv, func(path, body string) (int, fields) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/sessions/"+path, strings.NewReader(body)))
		answer := fields{}
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
			answer["not JSON"] = w.Body.String()
		}
		return w.Code, answer
	}
}

// outcome is how a step ended: its state, the reasons and the errors.
func outcome(code int, answer fields) string {
	if code != 200 {
		return fmt.Sprint(code, " ", answer["error"])
	}
	list := func(key string) string {
		out := []string{}
		for _, item := range sliceFromAny(answer[key]) {
			out = append(out, fmt.Sprint(item))
		}
		return strings.Join(out, ",")
	}
	return fmt.Sprint(answer["blocked"], " ", list("blocked_reasons"), " | ", list("errors"))
}

var migrationBlocker = &store.SessionMigrationBlockerError{Code: "lease_active", Phase: "x"}

func TestMigrationRoutesNeedAMigration(t *testing.T) {
	_, call := migrationServer(newMigrationStore(), newMigrationVectors())
	for _, path := range []string{"migrate-reindex", "migrate-lock-source", "migrate-rollback", "migrate-cleanup-source"} {
		for body, want := range map[string]string{"{": "unexpected EOF", "null": "migration_id must be positive", `{"migration_id": -1}`: "migration_id must be positive", `{"migration_id": "7"}`: "cannot unmarshal string"} {
			if code, answer := call(path, body); code != 400 || !strings.Contains(fmt.Sprint(answer["error"]), want) {
				t.Errorf("%s %s: %d %v", path, body, code, answer)
			}
		}
	}
	for _, path := range []string{"stitch", "migrate-preview", "migrate-complete"} {
		if code, _ := call(path, "{"); code != 400 {
			t.Errorf("%s: %d", path, code)
		}
	}
}

// Every step tells which part of the store it misses.
func TestMigrationStepsNeedTheStore(t *testing.T) {
	st := newMigrationStore()
	type vectorPart struct {
		store.Store
		store.SessionMigrationVectorStore
	}
	type lockPart struct {
		store.Store
		store.SessionMigrationSourceLockStore
	}
	type recoveryPart struct {
		store.Store
		store.SessionMigrationRecoveryStore
	}
	bare := store.NewNoopStore()
	for _, tc := range []struct {
		path, want string
		st         store.Store
	}{
		{"migrate-reindex", "session_migration_vector_store_unavailable", bare},
		{"migrate-reindex", "session_migration_vector_parity_store_unavailable", vectorPart{bare, st}},
		{"migrate-lock-source", "session_migration_source_lock_store_unavailable", bare},
		{"migrate-lock-source", "session_migration_source_lock_fence_store_unavailable", lockPart{bare, st}},
		{"migrate-rollback", "session_migration_recovery_store_unavailable", bare},
		{"migrate-rollback", "session_migration_vector_store_unavailable", recoveryPart{bare, st}},
		{"migrate-cleanup-source", "session_migration_recovery_store_unavailable", bare},
		{"migrate-cleanup-source", "session_migration_cleanup_prepare_store_unavailable", recoveryPart{bare, st}},
	} {
		_, call := migrationServer(tc.st, newMigrationVectors())
		if got := outcome(call(tc.path, `{"migration_id": 7, "confirm_source_cleanup": true}`)); got != "true "+tc.want+" | " {
			t.Errorf("%s: %s", tc.path, got)
		}
	}
	_, call := migrationServer(bare, nil)
	if code, answer := call("stitch", "{}"); code != 503 || answer["code"] != "session_stitch_store_unavailable" {
		t.Errorf("%d %v", code, answer)
	}
	if code, answer := call("migrate-complete", `{"source_session_id": "old", "target_session_id": "new"}`); code != 200 || !reflect.DeepEqual(answer["blocked_reasons"], []any{"session_migration_store_unavailable", "source_session_has_no_archive_data"}) {
		t.Errorf("%d %v", code, answer)
	}
	st.vectorDocs[0].ID = "a"
	for _, path := range []string{"migrate-reindex", "migrate-rollback", "migrate-cleanup-source"} {
		for want, change := range map[string]func(*Server){"vector_store_unavailable | ": func(s *Server) { s.Vector = nil }, "chroma_endpoint_not_configured | ": func(s *Server) { s.Cfg.ChromaEndpoint = " " }, "chroma_open_error | disk full": func(s *Server) { s.VectorOpenError = errBroken }} {
			srv, call := migrationServer(st, newMigrationVectors())
			change(srv)
			if got := outcome(call(path, `{"migration_id": 7, "confirm_source_cleanup": true}`)); got != "true "+want {
				t.Errorf("%s: %s, want %s", path, got, want)
			}
		}
	}
}

func TestMigrationReindex(t *testing.T) {
	// The request brings no embedding settings, so every new vector is refused.
	needed := func(st *migrationStore) { st.vectorDocs[1].EmbeddingJSON = "" }
	for name, tc := range map[string]struct {
		change func(st *migrationStore, v *migrationVectors)
		want   string
		status string
		saved  string // the status noted at the migration
	}{
		"all well": {func(*migrationStore, *migrationVectors) {}, "false  | ", "exact_id_parity_verified", ""},
		// Only a row of the memories has a text of its own.
		"another memory": {func(st *migrationStore, _ *migrationVectors) {
			st.vectorDocs[0].Tier, st.vectorDocs[1].SourceTable = "memory", "memories"
			st.fail["memories"] = errBroken
		}, "false  | ", "exact_id_parity_verified", ""},
		"others beside a memory": {func(st *migrationStore, _ *migrationVectors) {
			st.vectorDocs[0].Tier, st.vectorDocs[0].SourceTable, st.vectorDocs[0].SourceRowID = "memory", "memories", "11"
			st.vectorDocs[1].Tier = "memory"
		}, "true embedding_config_unavailable | ", "embedding_preflight_failed", ""},
		"no migration":       {func(st *migrationStore, _ *migrationVectors) { st.fail["parity context"] = store.ErrNotFound }, "true migration_not_found | ", "not_run", ""},
		"no context":         {func(st *migrationStore, _ *migrationVectors) { st.fail["parity context"] = errBroken }, "500 disk full", "<nil>", ""},
		"no documents":       {func(st *migrationStore, _ *migrationVectors) { st.fail["documents"] = errBroken }, "500 disk full", "<nil>", ""},
		"one twice":          {func(st *migrationStore, _ *migrationVectors) { st.vectorDocs[1].ID = " a " }, "true duplicate_or_empty_vector_candidate_id,vector_candidate_expected_id_mismatch | ", "candidate_parity_failed", ""},
		"no name":            {func(st *migrationStore, _ *migrationVectors) { st.vectorDocs[1].ID = " " }, "true duplicate_or_empty_vector_candidate_id,vector_candidate_expected_id_mismatch | ", "candidate_parity_failed", ""},
		"of another session": {func(st *migrationStore, _ *migrationVectors) { st.vectorDocs[1].ChatSessionID = "x" }, "true vector_candidate_target_session_mismatch,vector_candidate_expected_id_mismatch | ", "candidate_parity_failed", ""},
		"without text":       {func(st *migrationStore, _ *migrationVectors) { st.vectorDocs[1].DocumentText = " " }, "true vector_candidate_expected_id_mismatch | ", "candidate_parity_failed", ""},
		"no settings":        {func(st *migrationStore, _ *migrationVectors) { needed(st) }, "true embedding_config_unavailable | ", "embedding_preflight_failed", ""},
		"no memories": {func(st *migrationStore, _ *migrationVectors) {
			st.vectorDocs[0].Tier, st.vectorDocs[0].SourceTable = "memory", "memories"
			st.fail["memories"] = errBroken
		}, "500 disk full", "<nil>", ""},
		"unknown memory": {func(st *migrationStore, _ *migrationVectors) {
			st.vectorDocs[0].Tier, st.vectorDocs[0].SourceTable, st.vectorDocs[0].SourceRowID = "memory", "memories", "12"
		}, "true vector_candidate_expected_id_mismatch | ", "candidate_parity_failed", ""},
		"no memory number": {func(st *migrationStore, _ *migrationVectors) {
			st.vectorDocs[0].Tier, st.vectorDocs[0].SourceTable, st.vectorDocs[0].SourceRowID = "memory", "memories", "x"
			st.memories[0].ID = 0
		}, "true vector_candidate_expected_id_mismatch | ", "candidate_parity_failed", ""},
		"private memory": {func(st *migrationStore, _ *migrationVectors) {
			st.vectorDocs[0].Tier, st.vectorDocs[0].SourceTable, st.vectorDocs[0].SourceRowID = "memory", "memories", "11"
			st.memories[0].SummaryJSON = "{}"
		}, "true vector_candidate_expected_id_mismatch | ", "candidate_parity_failed", ""},
		"public memory": {func(st *migrationStore, _ *migrationVectors) {
			st.vectorDocs[0].Tier, st.vectorDocs[0].SourceTable, st.vectorDocs[0].SourceRowID = "memory", "memories", "11"
		}, "true embedding_config_unavailable | ", "embedding_preflight_failed", ""},
		"no first count": {func(_ *migrationStore, v *migrationVectors) { v.fail["count 1"] = errBroken }, "true target_chroma_count_unavailable | disk full", "not_run", ""},
		"no last count":  {func(_ *migrationStore, v *migrationVectors) { v.fail["count 2"] = errBroken }, "false  | disk full", "verification_count_failed", `vector_reindex_unverified 2 ["disk full"]`},
		"nor its status": {func(st *migrationStore, v *migrationVectors) {
			v.fail["count 2"], st.fail["status"] = errBroken, errors.New("gone")
		}, "false  | disk full,gone", "verification_count_failed", `vector_reindex_unverified 2 ["disk full"]`},
		"not written": {func(_ *migrationStore, v *migrationVectors) { v.limit = 1 }, "false  | disk full", "upsert_failed", `vector_reindex_failed 0 ["disk full"]`},
		"not listed":  {func(_ *migrationStore, v *migrationVectors) { v.fail["list"] = errBroken }, "false  | disk full", "exact_id_readback_failed", ""},
		"one missing": {func(_ *migrationStore, v *migrationVectors) {
			v.listDocuments = []vector.VectorDocument{{ID: "a"}, {ID: "z"}}
		}, "true vector_expected_id_parity_mismatch | ", "exact_id_parity_mismatch", ""},
		"not verified": {func(st *migrationStore, _ *migrationVectors) { st.fail["parity"] = errBroken }, "500 disk full", "<nil>", ""},
		"refused":      {func(st *migrationStore, _ *migrationVectors) { st.fail["parity"] = migrationBlocker }, "true lease_active | ", "lease_active", ""},
		"refused, told": {func(st *migrationStore, _ *migrationVectors) {
			st.fail["parity"] = migrationBlocker
			st.parityResult = &store.SessionMigrationVectorParityResult{ActualIDs: []string{"a"}, MissingIDs: []string{"b"}, UnexpectedIDs: []string{"z"}}
		}, "true lease_active | ", "lease_active", ""},
	} {
		t.Run(name, func(t *testing.T) {
			st, v := newMigrationStore(), newMigrationVectors()
			st.parityContext = &store.SessionMigrationVectorParityContext{MigrationID: 7, TargetSessionID: "new", ExpectedIDs: []string{"a", "b"}}
			tc.change(st, v)
			_, call := migrationServer(st, v)
			code, answer := call("migrate-reindex", `{"migration_id": 7}`)
			if got := outcome(code, answer); got != tc.want || fmt.Sprint(answer["verification_status"]) != tc.status {
				t.Errorf("%s, %v", got, answer["verification_status"])
			}
			saved := ""
			if st.vectorStatusCalled {
				saved = fmt.Sprint(st.vectorStatus, " ", st.vectorStatusCount, " ", st.vectorStatusErrors)
			}
			if saved != tc.saved {
				t.Errorf("noted %s", saved)
			}
			if ready := answer["ready_for_source_lock"] == true; ready != (name == "all well" || name == "another memory") {
				t.Errorf("ready: %v", ready)
			}
			switch name {
			case "all well":
				if answer["upserted"] != 2.0 || answer["target_vector_count_after"] != 2.0 || answer["actual_vector_ids"] != 2.0 || answer["embedding_call_attempted"] != false || !reflect.DeepEqual(v.upsertDocs[1], vector.VectorDocument{ID: "b", Embedding: []float32{1, 2}, Tier: "episode", ChatSessionID: "new", SourceTable: "episode_summaries", SourceRowID: "b", DocumentText: "text b", MigrationID: v.upsertDocs[1].MigrationID, MigratedFromSessionID: "old"}) {
					t.Errorf("%v %+v", answer, v.upsertDocs)
				}
			case "without text":
				if jsonText(t, answer["skipped_ids"]) != `["b"]` {
					t.Errorf("%v", answer)
				}
			case "one missing", "refused, told":
				if jsonText(t, answer["missing_vector_ids"]) != `["b"]` || jsonText(t, answer["unexpected_vector_ids"]) != `["z"]` {
					t.Errorf("%v", answer)
				}
			}
		})
	}
	st := newMigrationStore()
	_, call := migrationServer(st, plainVectors{newMigrationVectors()})
	if got := outcome(call("migrate-reindex", `{"migration_id": 7}`)); got != "true vector_document_list_unavailable | " {
		t.Errorf("%s", got)
	}
	_, call = migrationServer(st, migrationIDs{newMigrationVectors()})
	if code, answer := call("migrate-reindex", `{"migration_id": 7}`); answer["ready_for_source_lock"] != true {
		t.Errorf("%d %v", code, answer)
	}
	st.parityContext = &store.SessionMigrationVectorParityContext{MigrationID: 7, TargetSessionID: "new", ExpectedIDs: []string{"a", "c"}}
	_, call = migrationServer(st, newMigrationVectors())
	if code, answer := call("migrate-reindex", `{"migration_id": 7}`); jsonText(t, answer["missing_vector_ids"]) != `["c"]` || jsonText(t, answer["unexpected_vector_ids"]) != `["b"]` || answer["vector_write_attempted"] != false {
		t.Errorf("%d %v", code, answer)
	}
}

func embeddingOf(provider, model string) completeTurnEmbeddingConfig {
	return completeTurnEmbeddingConfig{Provider: provider, APIKey: "key", Endpoint: "https://embed.example/v1/embeddings", Model: model, TimeoutMs: 1000}
}

func migrationReindex(st *migrationStore, v vector.VectorStore, cfg completeTurnEmbeddingConfig) *sessionMigrationReindex {
	return &sessionMigrationReindex{Server: &Server{Store: st, Vector: v}, ctx: context.Background(), resp: &sessionMigrationReindexResponse{MigrationID: 7}, vectors: st, parity: st, targetSessionID: "new", candidates: st.vectorDocs, embedder: cfg}
}

func TestMigrationEmbedsWhatHasNoVector(t *testing.T) {
	const two = `200 {"model": "m-1", "data": [{"index": 0, "embedding": [3, 4]}, {"index": 1, "embedding": [5, 6]}]}`
	for _, tc := range map[string]struct {
		answer, reason string
	}{
		"embedded": {two, ""},
		"refused":  {`400 {"error": {"message": "no"}}`, "embedding_failed"},
		"empty":    {`200 {"data": [{"embedding": []}]}`, "embedding_result_invalid"},
	} {
		st, v := newMigrationStore(), newMigrationVectors()
		st.vectorDocs[0].EmbeddingJSON, st.vectorDocs[1].EmbeddingJSON = "", ""
		if tc.reason != "" {
			st.vectorDocs = st.vectorDocs[:1]
		}
		answerWith(t, tc.answer)
		reindex := migrationReindex(st, v, embeddingOf("openai", "m"))
		done := reindex.writeSessionMigrationVectors()
		if tc.reason == "" {
			if !done || reindex.resp.Upserted != 2 || !slices.Equal(v.upsertDocs[1].Embedding, []float32{5, 6}) || v.upsertDocs[0].Metadata["embedding_model"] != "m-1" || !reindex.resp.EmbeddingCallAttempted {
				t.Errorf("%+v %+v", reindex.resp, v.upsertDocs)
			}
		} else if done || reindex.resp.VerificationStatus != "embedding_failed" || !reindex.resp.Blocked || len(reindex.resp.Errors) != strings.Count(tc.reason, "failed") || !slices.Equal(reindex.resp.BlockedReasons, []string{tc.reason}) || len(v.upsertDocs) > 0 {
			t.Errorf("%+v", reindex.resp)
		}
	}
	// The vectors of the source session are used where they fit.
	st, v := newMigrationStore(), newMigrationVectors()
	st.vectorDocs[0].EmbeddingJSON, st.vectorDocs[1].EmbeddingJSON = "", ""
	st.keys = map[string]string{"a": "1", "b": "2"}
	v.stored = []vector.VectorDocument{{ID: "episode:old:1", DocumentText: "text a", Embedding: []float32{7, 8}, Metadata: map[string]any{"embedding_model": "m"}}, {ID: "episode:old:2", DocumentText: "text b", Embedding: []float32{9, 9}, Metadata: map[string]any{"embedding_model": "m"}}}
	if !migrationReindex(st, v, embeddingOf("openai", "m")).writeSessionMigrationVectors() || !slices.Equal(v.upsertDocs[1].Embedding, []float32{9, 9}) || !slices.Equal(v.asked, []string{"episode:old:1", "episode:old:2"}) {
		t.Errorf("%v %+v", v.asked, v.upsertDocs)
	}
	// Only what has a key and no vector is looked for.
	asking := newMigrationVectors()
	docs := []vector.VectorDocument{{ID: "a", Tier: "t", MigratedFromSessionID: "old", Embedding: []float32{1}}, {ID: "z", Tier: "t", MigratedFromSessionID: "old"}, {ID: "b", Tier: "t", MigratedFromSessionID: "old"}}
	(&Server{Vector: asking}).takeSourceSessionVectors(context.Background(), embeddingOf("openai", "m"), docs, st.keys)
	if !slices.Equal(asking.asked, []string{"t:old:2"}) {
		t.Errorf("asked %q", asking.asked)
	}
	for what, change := range map[string]func(*migrationStore, *migrationVectors){"no keys": func(st *migrationStore, _ *migrationVectors) { st.fail["keys"] = errBroken }, "no source": func(_ *migrationStore, v *migrationVectors) { v.fail["embedded"] = errBroken }} {
		v.upsertDocs = nil
		change(st, v)
		answerWith(t, two)
		if !migrationReindex(st, v, embeddingOf("openai", "m")).writeSessionMigrationVectors() || !slices.Equal(v.upsertDocs[1].Embedding, []float32{5, 6}) {
			t.Errorf("%s: %+v", what, v.upsertDocs)
		}
		st.fail, v.fail = map[string]error{}, map[string]error{}
	}
	// What was written before a failure is told, also when the request is gone.
	many := newMigrationStore()
	many.vectorDocs = nil
	for i := range 513 {
		many.vectorDocs = append(many.vectorDocs, store.SessionMigrationVectorDocument{ID: fmt.Sprint(i), ChatSessionID: "new", EmbeddingJSON: "[1]"})
	}
	v = newMigrationVectors()
	v.limit = 512
	reindex := migrationReindex(many, v, embeddingOf("openai", "m"))
	ctx, stop := context.WithCancel(context.Background())
	reindex.ctx = ctx
	if reindex.writeSessionMigrationVectors() || reindex.resp.Upserted != 512 || many.vectorStatusCount != 512 {
		t.Errorf("%d %d", reindex.resp.Upserted, many.vectorStatusCount)
	}
	v.limit = 0
	if again := migrationReindex(many, v, embeddingOf("openai", "m")); !again.writeSessionMigrationVectors() || again.resp.Upserted != 513 {
		t.Errorf("%d of all", again.resp.Upserted)
	}
	// After a failure nothing more is embedded.
	failing := newMigrationStore()
	failing.vectorDocs = slices.Clone(many.vectorDocs)
	failing.vectorDocs[0].EmbeddingJSON, failing.vectorDocs[512].EmbeddingJSON = "", ""
	failing.vectorDocs[0].DocumentText, failing.vectorDocs[512].DocumentText = "a", "b"
	answerWith(t, `400 {"error": {"message": "no"}}`)
	if again := migrationReindex(failing, newMigrationVectors(), embeddingOf("openai", "m")); again.writeSessionMigrationVectors() || again.resp.Upserted != 0 {
		t.Errorf("%d in spite of the failure", again.resp.Upserted)
	}
	stop()
	many.vectorStatusCalled = false
	if reindex.recordStatus("x"); !many.vectorStatusCalled {
		t.Error("a request that is gone leaves no status")
	}
}

func TestMigrationEmbedsAnswersThatAreNoVectors(t *testing.T) {
	docs := func() []vector.VectorDocument { return []vector.VectorDocument{{DocumentText: "a"}} }
	for answer, want := range map[string]string{`200 {"data": [{"index": 0, "embedding": [1]}]}`: "true  <nil>", `200 {"data": []}`: "true embedding_failed error", "lost": "true embedding_failed error"} {
		answerWith(t, answer)
		called, reason, err := embedVectorDocuments(context.Background(), embeddingOf("openai", "m"), docs())
		got := fmt.Sprint(called, " ", reason, " ", err)
		if err != nil {
			got = fmt.Sprint(called, " ", reason, " error")
		}
		if got != want {
			t.Errorf("%s: %s (%v)", answer, got, err)
		}
	}
	if called, reason, err := embedVectorDocuments(context.Background(), completeTurnEmbeddingConfig{}, []vector.VectorDocument{{Embedding: []float32{1}}}); called || reason != "" || err != nil {
		t.Errorf("%v %s %v", called, reason, err)
	}
}

// A provider that reads the documents of a turn together gets them so.
func TestMigrationContextualizedEmbedding(t *testing.T) {
	const one = `200 {"model": "voyage-context-3", "data": [{"index": 0, "data": [{"index": 0, "embedding": [1, 2]}]}]}`
	cfg := embeddingOf("voyageai", "voyage-context-3")
	for _, tc := range []struct {
		name    string
		answers []string
		want    string
	}{
		{"both", []string{one, one}, "true false []"},
		{"turn lost", []string{`400 {"detail": "no"}`}, "false true [embedding_failed]"},
		{"other lost", []string{one, `400 {"detail": "no"}`}, "false true [embedding_failed]"},
	} {
		st := newMigrationStore()
		st.vectorDocs[0].ContextTurnKnown, st.vectorDocs[0].ContextTurnIndex = true, 3
		answerWith(t, tc.answers...)
		reindex := migrationReindex(st, newMigrationVectors(), cfg)
		goOn, err := reindex.embedContextualized()
		if got := fmt.Sprint(goOn, " ", reindex.resp.Blocked, " ", reindex.resp.BlockedReasons); got != tc.want || err != nil {
			t.Errorf("%s: %s %v %v", tc.name, got, err, reindex.resp.Errors)
		}
		if tc.name == "both" && (len(reindex.contextualized["a"]) != 2 || len(reindex.contextualized["b"]) != 2) {
			t.Errorf("%v", reindex.contextualized)
		}
	}
	reindex := migrationReindex(newMigrationStore(), nil, cfg)
	reindex.candidates = nil
	if goOn, err := reindex.embedContextualized(); !goOn || err != nil || reindex.resp.EmbeddingCallAttempted {
		t.Errorf("%v %v", goOn, err)
	}
	st, v := newMigrationStore(), newMigrationVectors()
	reindex = migrationReindex(st, v, cfg)
	reindex.contextualized = map[string][]float32{"a": {1}, "b": {2}}
	if !reindex.writeSessionMigrationVectors() || !slices.Equal(v.upsertDocs[1].Embedding, []float32{2}) {
		t.Errorf("%+v", v.upsertDocs)
	}
}

func TestMigrationLocksTheSource(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(st *migrationStore, srv *Server)
		want   string
		freed  string // why the lock was taken back
	}{
		"locked":       {func(*migrationStore, *Server) {}, "false  | ", ""},
		"was locked":   {func(st *migrationStore, _ *Server) { st.noLock = true }, "false  | ", ""},
		"refused":      {func(st *migrationStore, _ *Server) { st.fail["prepare lock"] = migrationBlocker }, "true lease_active | ", ""},
		"not prepared": {func(st *migrationStore, _ *Server) { st.fail["prepare lock"] = errBroken }, "500 disk full", ""},
		"no vectors":   {func(_ *migrationStore, srv *Server) { srv.Vector = nil }, "true current_vector_store_unavailable | ", "session migration blocked: current_vector_store_unavailable: phase=current_revalidation"},
		"no fence":     {func(_ *migrationStore, srv *Server) { srv.Vector = newMigrationVectors() }, "true current_vector_mutation_fence_unavailable | ", "session migration blocked: current_vector_mutation_fence_unavailable: phase=current_revalidation"},
		"no list": {func(_ *migrationStore, srv *Server) {
			srv.Vector = vector.NewMutationFencedStore(plainVectors{newMigrationVectors()})
		}, "true current_vector_document_list_unavailable | ", "session migration blocked: current_vector_document_list_unavailable: phase=current_revalidation"},
		"no migration":       {func(st *migrationStore, _ *Server) { st.fail["parity context"] = store.ErrNotFound }, "true migration_not_found | ", store.ErrNotFound.Error()},
		"not verified":       {func(st *migrationStore, _ *Server) { st.fail["parity"] = errBroken }, "500 disk full", "disk full"},
		"other vectors":      {func(st *migrationStore, _ *Server) { st.parityResult = &store.SessionMigrationVectorParityResult{} }, "true current_vector_id_drift | ", "session migration blocked: current_vector_id_drift: phase=source_lock"},
		"refused in words":   {func(st *migrationStore, _ *Server) { st.lockErr = errors.New("lock blocked: busy") }, "true lock blocked: busy | ", "lock blocked: busy"},
		"not locked":         {func(st *migrationStore, _ *Server) { st.lockErr = errBroken }, "500 disk full", "disk full"},
		"nor freed":          {func(st *migrationStore, _ *Server) { st.lockErr, st.released = errBroken, errors.New("gone") }, "500 disk full\ngone", "disk full"},
		"refused, not freed": {func(st *migrationStore, _ *Server) { st.lockErr, st.released = migrationBlocker, errors.New("gone") }, "true source_lock_fence_release_failed,lease_active | gone", migrationBlocker.Error()},
		"nothing to free":    {func(st *migrationStore, _ *Server) { st.lockErr, st.noLock = errBroken, true }, "500 disk full", ""},
	} {
		t.Run(name, func(t *testing.T) {
			st, v := newMigrationStore(), newMigrationVectors()
			v.listDocuments = []vector.VectorDocument{{ID: "a"}, {ID: "b"}}
			srv, call := migrationServer(st, vector.NewMutationFencedStore(v))
			tc.change(st, srv)
			code, answer := call("migrate-lock-source", `{"migration_id": 7, "reason": "why"}`)
			if got := outcome(code, answer); got != tc.want {
				t.Errorf("%s", got)
			}
			if st.lockReleaseCalled != (tc.freed != "") || tc.freed != "" && st.lockReason != tc.freed {
				t.Errorf("freed: %v %q", st.lockReleaseCalled, st.lockReason)
			}
			if tc.want == "false  | " {
				if want := (fields{"migration_id": 7.0, "source_session_id": "char_59_cid_source", "target_session_id": "char_59_cid_target", "locked": true, "lock_status": "migrated_away", "reason": "why", "locked_at": "2026-06-18T00:00:00Z"}); !reflect.DeepEqual(answer["lock"], map[string]any(want)) || answer["ready_for_live"] != true || answer["source_locked"] != true {
					t.Errorf("%v", answer)
				}
			}
		})
	}
	// The source is freed also when nobody waits for the answer any more.
	st := newMigrationStore()
	srv, _ := migrationServer(st, vector.NewMutationFencedStore(newMigrationVectors()))
	st.lockErr = errBroken
	ctx, stop := context.WithCancel(context.Background())
	stop()
	srv.handleSessionMigrateLockSource(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(`{"migration_id": 7}`)).WithContext(ctx))
	if !st.lockReleaseCalled {
		t.Error("the source stays locked")
	}
	st = newMigrationStore()
	type part struct {
		store.Store
		store.SessionMigrationSourceLockStore
	}
	srv.Store = part{st, st}
	if _, err := srv.sessionMigrationRevalidateCurrentTargetWithVector(ctx, 7, "x", newMigrationVectors()); sessionMigrationBlockerCode(err) != "current_vector_parity_store_unavailable" {
		t.Errorf("%v", err)
	}
	srv.Store = st
	if _, err := srv.sessionMigrationRevalidateCurrentTargetWithVector(ctx, 7, "x", nil); sessionMigrationBlockerCode(err) != "current_vector_store_unavailable" {
		t.Errorf("%v", err)
	}
	broken := newMigrationVectors()
	broken.fail["list"] = errBroken
	if _, err := srv.sessionMigrationRevalidateCurrentTargetWithVector(ctx, 7, "x", broken); err != errBroken {
		t.Errorf("%v", err)
	}
}

func TestMigrationLockOfASession(t *testing.T) {
	st := newMigrationStore()
	st.activeLock = &store.SessionMigrationLock{SourceSessionID: "old", Locked: true}
	srv := &Server{Store: st}
	ctx := context.Background()
	if lock, err := srv.sessionMigrationSourceLock(ctx, " old "); lock != st.activeLock || err != nil {
		t.Errorf("%v %v", lock, err)
	}
	none := func(what string, srv *Server, sid string) {
		if lock, err := srv.sessionMigrationSourceLock(ctx, sid); lock != nil || err != nil {
			t.Errorf("%s: %v %v", what, lock, err)
		}
	}
	none("no name", srv, " ")
	none("another", srv, "x")
	st.activeLock.SourceSessionID = ""
	none("a nameless one", srv, " ")
	st.activeLock.SourceSessionID = "old"
	none("no store", &Server{}, "old")
	none("other store", &Server{Store: struct{ store.Store }{st}}, "old")
	st.fail["lock"] = store.ErrNotEnabled
	none("not enabled", srv, "old")
	st.fail["lock"] = errBroken
	if _, err := srv.sessionMigrationSourceLock(ctx, "old"); err != errBroken {
		t.Errorf("%v", err)
	}
	delete(st.fail, "lock")
	st.noLock = true
	none("no lock", srv, "old")
}

func TestMigrationRollback(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(st *migrationStore, v *migrationVectors)
		want    string
		deleted int
	}{
		"rolled back":     {func(*migrationStore, *migrationVectors) {}, "false  | ", 4},
		"without vectors": {func(st *migrationStore, _ *migrationVectors) { st.vectorDocs = nil }, "false  | ", 0},
		"no migration":    {func(st *migrationStore, _ *migrationVectors) { st.fail["preview"] = store.ErrNotFound }, "true migration_not_found | ", 0},
		"no status":       {func(st *migrationStore, _ *migrationVectors) { st.fail["preview"] = errBroken }, "500 disk full", 0},
		// The copy is all there is now: nothing of it may be deleted.
		"source cleaned": {func(st *migrationStore, _ *migrationVectors) {
			st.cleanupPreview = &store.SessionMigrationCleanupPreview{Status: "source_cleaned", SourceSessionID: "old", TargetSessionID: "new"}
		}, "true migration_source_already_cleaned | ", 0},
		"cleanup done": {func(st *migrationStore, _ *migrationVectors) {
			st.cleanupPreview = &store.SessionMigrationCleanupPreview{Status: "cleanup_completed", SourceSessionID: "old", TargetSessionID: "new"}
		}, "true migration_source_already_cleaned | ", 0},
		"no documents":     {func(st *migrationStore, _ *migrationVectors) { st.fail["documents"] = errBroken }, "500 disk full", 0},
		"not deleted":      {func(_ *migrationStore, v *migrationVectors) { v.fail["delete"] = errBroken }, "false  | disk full", 0},
		"refused":          {func(st *migrationStore, _ *migrationVectors) { st.fail["rollback"] = migrationBlocker }, "true lease_active | ", 4},
		"refused in words": {func(st *migrationStore, _ *migrationVectors) { st.fail["rollback"] = errors.New("rollback blocked: x") }, "true rollback blocked: x | ", 4},
		"rows left":        {func(st *migrationStore, _ *migrationVectors) { st.fail["rollback"] = errBroken }, "500 disk full", 4},
	} {
		t.Run(name, func(t *testing.T) {
			st, v := newMigrationStore(), newMigrationVectors()
			tc.change(st, v)
			_, call := migrationServer(st, v)
			code, answer := call("migrate-rollback", `{"migration_id": 7, "reason": " why "}`)
			if got := outcome(code, answer); got != tc.want || len(v.deleteDocumentIDs) != tc.deleted {
				t.Errorf("%s, %d deleted", got, len(v.deleteDocumentIDs))
			}
			if done := tc.want == "false  | "; (answer["rolled_back"] == true) != done || st.rollbackCalled != done || done && (st.rollbackReason != "why" || answer["target_vector_documents_deleted"] != float64(tc.deleted) || mapFromAny(answer["rows_deleted"])["chat_logs"] != 2.0) {
				t.Errorf("%v", answer)
			}
		})
	}
	_, call := migrationServer(newMigrationStore(), plainVectors{newMigrationVectors()})
	if got := outcome(call("migrate-rollback", `{"migration_id": 7}`)); got != "true vector_document_delete_unavailable | " {
		t.Errorf("%s", got)
	}
	// Nothing to delete needs no vector store.
	st := newMigrationStore()
	st.vectorDocs = nil
	_, call = migrationServer(st, nil)
	if code, answer := call("migrate-rollback", `{"migration_id": 7}`); outcome(code, answer) != "false  | " || answer["rolled_back"] != true || answer["vector_write_attempted"] != false {
		t.Errorf("%d %v", code, answer)
	}
	ids := sessionMigrationUniqueVectorIDs([]store.SessionMigrationVectorDocument{{ID: " a ", Tier: "t", SourceRowID: "1"}, {ID: "t:1"}, {ID: " ", Tier: "t"}, {ID: "b", SourceRowID: "2"}})
	if !slices.Equal(ids, []string{"a", "t:1", "b"}) {
		t.Errorf("%q", ids)
	}
}

func TestMigrationCleanup(t *testing.T) {
	const confirmed = `{"migration_id": 7, "confirm_source_cleanup": true, "reason": " why "}`
	finalize, prepare := "parity "+store.SessionMigrationProofOperationCleanupFinalize, "parity "+store.SessionMigrationProofOperationCleanupPrepare
	for name, tc := range map[string]struct {
		change  func(st *migrationStore, v *migrationVectors)
		want    string
		deleted bool
	}{
		"cleaned":      {func(*migrationStore, *migrationVectors) {}, "false  | ", true},
		"no migration": {func(st *migrationStore, _ *migrationVectors) { st.fail["preview"] = store.ErrNotFound }, "true migration_not_found | ", false},
		"no preview":   {func(st *migrationStore, _ *migrationVectors) { st.fail["preview"] = errBroken }, "500 disk full", false},
		"not ready": {func(st *migrationStore, _ *migrationVectors) {
			st.cleanupPreview = &store.SessionMigrationCleanupPreview{BlockedReasons: []string{"unlocked"}}
		}, "true unlocked | ", false},
		"copy refused": {func(st *migrationStore, _ *migrationVectors) { st.fail[prepare] = migrationBlocker }, "true lease_active | ", false},
		"copy unknown": {func(st *migrationStore, _ *migrationVectors) { st.fail[prepare] = errBroken }, "500 disk full", false},
		"copy differs": {func(st *migrationStore, _ *migrationVectors) {
			st.parityResult = &store.SessionMigrationVectorParityResult{}
		}, "true current_vector_id_drift | ", false},
		"gone":         {func(st *migrationStore, _ *migrationVectors) { st.cleanupPrepareErr = store.ErrNotFound }, "true migration_not_found | ", false},
		"not prepared": {func(st *migrationStore, _ *migrationVectors) { st.cleanupPrepareErr = errBroken }, "500 disk full", false},
		"prepared, not ready": {func(st *migrationStore, _ *migrationVectors) {
			st.cleanupPrepare = &store.SessionMigrationCleanupPreview{}
		}, "true  | ", false},
		"vectors kept":          {func(_ *migrationStore, v *migrationVectors) { v.deleteErr = errBroken }, "false  | disk full", true},
		"not marked":            {func(st *migrationStore, _ *migrationVectors) { st.cleanupVectorErr = errBroken }, "true source_vector_cleanup_mark_failed_recovery_required | disk full", true},
		"copy refused at end":   {func(st *migrationStore, _ *migrationVectors) { st.fail[finalize] = migrationBlocker }, "true lease_active | " + migrationBlocker.Error(), true},
		"copy unknown at end":   {func(st *migrationStore, _ *migrationVectors) { st.fail[finalize] = errBroken }, "true current_state_revalidation_failed_recovery_required | disk full", true},
		"rows gone":             {func(st *migrationStore, _ *migrationVectors) { st.cleanupErr = store.ErrNotFound }, "true migration_not_found | ", true},
		"rows refused in words": {func(st *migrationStore, _ *migrationVectors) { st.cleanupErr = errors.New("cleanup blocked: x") }, "true cleanup blocked: x | ", true},
		"rows left":             {func(st *migrationStore, _ *migrationVectors) { st.cleanupErr = errBroken }, "true source_cleanup_finalize_failed_recovery_required | disk full", true},
	} {
		t.Run(name, func(t *testing.T) {
			st, v := newMigrationStore(), newMigrationVectors()
			v.counts["char_59_cid_source"] = 5
			v.listDocuments = []vector.VectorDocument{{ID: "a"}, {ID: "b"}}
			tc.change(st, v)
			_, call := migrationServer(st, vector.NewMutationFencedStore(v))
			code, answer := call("migrate-cleanup-source", confirmed)
			if got := outcome(code, answer); got != tc.want || v.deleteCalled != tc.deleted {
				t.Errorf("%s, deleted: %v", got, v.deleteCalled)
			}
			if done := name == "cleaned"; (answer["source_cleaned"] == true) != done || done && (st.cleanupReason != "why" || answer["source_vectors"] != 5.0 || answer["cleanup_prepared"] != true || v.deleteSessionID != "char_59_cid_source") {
				t.Errorf("%v", answer)
			}
		})
	}
	st, v := newMigrationStore(), newMigrationVectors()
	v.fail["count 1"] = errBroken
	_, call := migrationServer(st, v)
	if code, answer := call("migrate-cleanup-source", `{"migration_id": 7}`); code != 200 || answer["dry_run"] != true || jsonText(t, answer["warnings"]) != `["source_chroma_count_unavailable: disk full"]` {
		t.Errorf("%d %v", code, answer)
	}
	if got := outcome(call("migrate-cleanup-source", confirmed)); got != "true current_vector_mutation_fence_unavailable | " {
		t.Errorf("%s", got)
	}
}

func TestMigrationPreviewCounts(t *testing.T) {
	filled := func() *migrationStore {
		st := newMigrationStore()
		st.vectorDocs = nil
		st.memories = []store.Memory{{ChatSessionID: "old"}, {ChatSessionID: "old"}}
		st.chatLogs = []store.ChatLog{{ChatSessionID: "old"}}
		st.effectiveInputs = []store.EffectiveInput{{ChatSessionID: "old"}, {ChatSessionID: "old"}, {ChatSessionID: "old"}}
		st.evidence = []store.DirectEvidence{{ChatSessionID: "old"}}
		st.triples = []store.KGTriple{{ChatSessionID: "old"}, {ChatSessionID: "old"}}
		st.episodes = []store.EpisodeSummary{{ChatSessionID: "old"}}
		st.subjective = []store.ProtagonistEntityMemory{{SourceChatSessionID: "old"}}
		st.runtimes = []store.SessionReferenceBinding{{BindingID: "one"}, {BindingID: "none"}, {BindingID: "two"}}
		return st
	}
	count := map[string]string{"chat_logs": "chat_logs", "effective_input_logs": "effective_inputs", "memories": "memories", "direct_evidence": "direct_evidence", "kg_triples": "kg_triples", "episodes": "episodes",
		"subjective_entity_memories": "subjective_entity_memories", "session_reference_bindings": "reference_bindings", "session_reference_runtime": "reference_runtimes"}
	all := fields{"chat_logs": 1.0, "effective_inputs": 3.0, "memories": 2.0, "direct_evidence": 1.0, "kg_triples": 2.0, "episodes": 1.0, "subjective_entity_memories": 1.0, "reference_bindings": 3.0, "reference_runtimes": 2.0, "chroma_vectors": 0.0, "canonical_total": 10.0, "canonical_and_subjective_total": 11.0, "replaceable_starter_only": false}
	const body = `{"source_session_id": " old ", "target_session_id": "new"}`
	_, call := migrationServer(filled(), newMigrationVectors())
	if code, answer := call("migrate-preview", body); code != 200 || !reflect.DeepEqual(answer["counts"], map[string]any(all)) || answer["blocked"] != false || answer["mode"] != "copy_then_lock_source" {
		t.Errorf("%d %v", code, answer)
	}
	for kind, field := range count {
		st := filled()
		st.fail[kind] = errBroken
		for _, path := range []string{"migrate-preview", "migrate-complete"} {
			_, call := migrationServer(st, newMigrationVectors())
			if got := outcome(call(path, body)); got != "500 "+kind+" read failed: disk full" {
				t.Errorf("%s: %s", kind, got)
			}
		}
		// Rows this store does not keep hide none of the others.
		st.fail[kind] = store.ErrNotEnabled
		_, call := migrationServer(st, newMigrationVectors())
		_, answer := call("migrate-preview", body)
		counts := mapFromAny(answer["counts"])
		for other, want := range all {
			if strings.HasPrefix(other, "canonical_") || field == "reference_bindings" && other == "reference_runtimes" {
				continue
			}
			if other == field {
				want = 0.0
			}
			if counts[other] != want {
				t.Errorf("without %s: %d of %s, want %v", kind, counts[other], other, want)
			}
		}
	}
	if counts, err := (&Server{}).sessionMigrationPreviewCounts(context.Background(), "old"); counts != (sessionMigrationPreviewCounts{}) || err != nil {
		t.Errorf("%v %v", counts, err)
	}
	// Only a greeting of the bot may be written over.
	for name, tc := range map[string]struct {
		logs     []store.ChatLog
		memories int
		want     bool
	}{
		"greeting": {[]store.ChatLog{{Role: " Assistant "}}, 0, true}, "of the user": {[]store.ChatLog{{Role: "user"}}, 0, false}, "later": {[]store.ChatLog{{Role: "assistant", TurnIndex: 1}}, 0, false},
		"two": {[]store.ChatLog{{Role: "assistant"}, {Role: "assistant"}}, 0, false}, "with a memory": {[]store.ChatLog{{Role: "assistant"}}, 1, false}, "a memory": {nil, 1, false}, "nothing": {nil, 0, false},
	} {
		st := newMigrationStore()
		st.memories = make([]store.Memory, tc.memories)
		for i := range st.memories {
			st.memories[i].ChatSessionID = "old"
		}
		for _, log := range tc.logs {
			log.ChatSessionID = "old"
			st.chatLogs = append(st.chatLogs, log)
		}
		srv := &Server{Store: st}
		if counts, err := srv.sessionMigrationPreviewCounts(context.Background(), "old"); counts.ReplaceableStarterOnly != tc.want || err != nil {
			t.Errorf("%s: %+v %v", name, counts, err)
		}
	}
	st := filled()
	_, call = migrationServer(st, newMigrationVectors())
	st.occupancy = &store.SessionMigrationOccupancy{}
	if _, answer := call("migrate-preview", body); jsonText(t, answer["target_table_counts"]) != "{}" || jsonText(t, answer["blocked_artifacts"]) != "{}" || answer["target_empty"] != true {
		t.Errorf("%v", answer)
	}
	st.fail["occupancy"] = errBroken
	if got := outcome(call("migrate-preview", body)); got != "500 disk full" {
		t.Errorf("%s", got)
	}
	// The target is read after the source.
	st.fail = map[string]error{}
	target := &targetUnreadable{st}
	_, call = migrationServer(target, newMigrationVectors())
	if got := outcome(call("migrate-preview", body)); got != "500 chat_logs read failed: disk full" {
		t.Errorf("%s", got)
	}
}

type targetUnreadable struct{ *migrationStore }

func (st *targetUnreadable) ListChatLogs(ctx context.Context, sid string, from, to int) ([]store.ChatLog, error) {
	if sid == "new" {
		return nil, errBroken
	}
	return st.migrationStore.ListChatLogs(ctx, sid, from, to)
}

func TestMigrationPreviewReasons(t *testing.T) {
	st, v := newMigrationStore(), newMigrationVectors()
	st.memories = nil
	srv, call := migrationServer(st, v)
	_, answer := call("migrate-preview", `{"mode": "move"}`)
	if got := jsonText(t, []any{answer["blocked_reasons"], answer["warnings"]}); got != `[["source_session_id_required","target_session_id_required","unsupported_mode"],["supported_modes: copy_then_lock_source,copy_keep_source"]]` {
		t.Errorf("%s", got)
	}
	_, answer = call("migrate-preview", `{"source_session_id": "x", "target_session_id": " x ", "mode": "copy_keep_source"}`)
	if got := jsonText(t, answer["blocked_reasons"]); got != `["source_target_must_differ","source_session_has_no_archive_data"]` || answer["source_exists"] != false {
		t.Errorf("%s %v", got, answer["source_exists"])
	}
	st.memories = []store.Memory{{ChatSessionID: "old"}}
	if _, answer = call("migrate-preview", `{"source_session_id": "old", "target_session_id": "new"}`); answer["source_exists"] != true {
		t.Errorf("%v", answer)
	}
	st.memories = nil
	v.counts = map[string]int{"old": 3, "new": 2}
	st.occupancy = &store.SessionMigrationOccupancy{DirectTableCounts: map[string]int{"session_reference_bindings": 4}, BlockingTables: map[string]int{"session_reference_bindings": 4, "memory_vector_outbox": 1}, ReplaceableStarterOnly: true}
	_, answer = call("migrate-preview", `{"source_session_id": "old", "target_session_id": "new"}`)
	if got := jsonText(t, []any{answer["blocked_reasons"], answer["warnings"], answer["target_empty"], mapFromAny(answer["target_counts"])["reference_bindings"], mapFromAny(answer["counts"])["chroma_vectors"]}); got !=
		`[["source_session_has_no_archive_data","target_session_not_empty","target_reference_bindings_not_empty","target_background_jobs_not_empty","target_chroma_vectors_not_empty"],["target_starter_turn_zero_will_be_replaced","source_vectors_exist_without_canonical_rows"],false,4,3]` {
		t.Errorf("%s", got)
	}
	v.fail["count 1"], v.fail["count 2"], v.counted = errBroken, errBroken, 0
	srv.Cfg.ChromaEndpoint, srv.VectorOpenError = "", errors.New("closed")
	chroma := srv.sessionMigrationPreviewChroma(context.Background(), "old", "new")
	if want := []string{"chroma_endpoint_not_configured: complete migration will require ChromaDB", "chroma_open_error: closed", "source_chroma_count_unavailable: disk full", "target_chroma_count_unavailable: disk full"}; chroma.Status != "unavailable" || !slices.Equal(chroma.Errors, want) {
		t.Errorf("%+v", chroma)
	}
	srv.Vector = nil
	if chroma = srv.sessionMigrationPreviewChroma(context.Background(), "old", "new"); chroma.CountAttempted || chroma.Status != "unavailable" || len(chroma.Errors) != 3 {
		t.Errorf("%+v", chroma)
	}
}

func TestMigrationCompletes(t *testing.T) {
	t.Setenv("ARCHIVE_CENTER_DATA_DIR", t.TempDir())
	const body = `{"source_session_id": "old", "target_session_id": "new", "operator_note": " note "}`
	source := func() *migrationStore {
		st := newMigrationStore()
		st.memories[0].ChatSessionID = "old"
		return st
	}
	st := source()
	st.fail["resume"] = errBroken
	_, call := migrationServer(st, vector.NewMutationFencedStore(newMigrationVectors()))
	if got := outcome(call("migrate-complete", body)); got != "500 disk full" {
		t.Errorf("%s", got)
	}
	st = source()
	_, call = migrationServer(st, vector.NewMutationFencedStore(newMigrationVectors()))
	if code, answer := call("migrate-complete", body); code != 200 || answer["blocked"] != false || st.completeRequest.OperatorNote != "note" || !strings.Contains(st.completeRequest.RebuildPublicProjection(publicMemoryJSON, "Mina opens the gate."), "Mina opens the gate.") || st.completeRequest.RebuildPublicProjection("{}", "") != "" {
		t.Errorf("%d %v", code, answer)
	}
	st.completeErr = errBroken
	if got := outcome(call("migrate-complete", body)); got != "500 disk full" {
		t.Errorf("%s", got)
	}
	st.completeErr = &store.SessionMigrationBlockerError{Code: "row_changed", Table: "memories", Count: 3}
	if _, answer := call("migrate-complete", body); outcome(200, answer) != "true row_changed | " || jsonText(t, answer["blocked_artifacts"]) != `{"memories":3}` || answer["migration_id"] != 0.0 {
		t.Errorf("%v", answer)
	}
	if got := jsonText(t, func() any { _, answer := call("migrate-complete", body); return answer["warnings"] }()); strings.Contains(got, "resume_current_state_revalidated") {
		t.Errorf("%s", got)
	}
	// A reason that names no rows leaves the found ones as they are.
	for _, blocker := range []store.SessionMigrationBlockerError{{Code: "x", Table: "memories"}, {Code: "x", Count: 3}} {
		st.completeErr = &blocker
		if _, answer := call("migrate-complete", body); outcome(200, answer) != "true x | " || jsonText(t, answer["blocked_artifacts"]) != "{}" {
			t.Errorf("%+v: %v", blocker, answer["blocked_artifacts"])
		}
	}
	// A copy that was started before goes on, if its target is as it was.
	for name, tc := range map[string]struct {
		change func(*migrationStore)
		want   string
	}{
		"goes on":      {func(*migrationStore) {}, "false  | "},
		"no parity":    {func(st *migrationStore) { st.fail["parity"] = errBroken }, "500 disk full"},
		"other target": {func(st *migrationStore) { st.parityResult = &store.SessionMigrationVectorParityResult{} }, "true current_vector_id_drift | "},
		"refused":      {func(st *migrationStore) { st.completeErr = migrationBlocker }, "true lease_active | "},
	} {
		st := source()
		st.memories = nil
		st.resumeContext = &store.SessionMigrationResumeContext{MigrationID: 7, SourceSessionID: "old", TargetSessionID: "new", Mode: "copy_then_lock_source", Status: "source_cleaned"}
		st.occupancy = &store.SessionMigrationOccupancy{BlockingTables: map[string]int{"session_reference_bindings": 1, "memory_reprocessing_jobs": 1}}
		v := newMigrationVectors()
		v.counts["new"], v.listDocuments = 2, []vector.VectorDocument{{ID: "a"}, {ID: "b"}}
		tc.change(st)
		_, call := migrationServer(st, vector.NewMutationFencedStore(v))
		code, answer := call("migrate-complete", body)
		if got := outcome(code, answer); got != tc.want || answer["blocked"] == true && (answer["migration_id"] != 7.0 || answer["migration_status"] != "source_cleaned") {
			t.Errorf("%s: %s %v", name, got, answer)
		}
	}
	if sessionMigrationExpectedOnResume("source_session_has_no_archive_data", "copied") || sessionMigrationExpectedOnResume("unsupported_mode", "source_cleaned") {
		t.Error("expected")
	}
	// The copy stands even if the settings beside the database cannot be copied.
	path, err := bodyTrackingSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	st = source()
	_, call = migrationServer(st, vector.NewMutationFencedStore(newMigrationVectors()))
	if code, answer := call("migrate-complete", body); code != 200 || answer["blocked"] != false || !strings.HasPrefix(fmt.Sprint(sliceFromAny(answer["warnings"])[0]), "body_tracking_settings_copy_failed: ") {
		t.Errorf("%d %v", code, answer)
	}
}

func TestStitchKeepsTheBodySettings(t *testing.T) {
	t.Setenv("ARCHIVE_CENTER_DATA_DIR", t.TempDir())
	st := newMigrationStore()
	st.stitched = &store.SessionStitchResult{TargetSessionID: "new", Segments: []store.SessionStitchSegment{{SessionID: "one"}, {SessionID: "without"}, {SessionID: "two"}}, EntityIDMap: map[string]string{"a": "A", "b": "A", "c": "C"}}
	srv, call := migrationServer(st, nil)
	path, err := bodyTrackingSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	if code, answer := call("stitch", "{}"); code != 200 || answer["target_session_id"] != "new" {
		t.Errorf("%d %v", code, answer)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("settings out of nothing: %v", err)
	}
	character := func(id, name string) bodyCharacterConfig {
		c := defaultBodyCharacterConfig()
		c.EntityID, c.CharacterName = id, name
		return c
	}
	first, err := srv.saveBodyTrackingConfig("one", bodyTrackingConfig{Characters: []bodyCharacterConfig{character("a", "Mina early"), character("x", "Other")}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := srv.saveBodyTrackingConfig("two", bodyTrackingConfig{Characters: []bodyCharacterConfig{character("b", "Mina late"), character("c", "Cid")}})
	if err != nil {
		t.Fatal(err)
	}
	if code, answer := call("stitch", "{}"); code != 200 {
		t.Fatalf("%d %v", code, answer)
	}
	got, err := srv.loadBodyTrackingConfig("new")
	names := []string{}
	for _, c := range got.Characters {
		names = append(names, c.EntityID+" "+c.OriginEntityID+" "+c.CharacterName)
	}
	if want := []string{"A b Mina late", "x x Other", "C c Cid"}; err != nil || !slices.Equal(names, want) || got.SimulationSeed != second.SimulationSeed || first.SimulationSeed == second.SimulationSeed {
		t.Errorf("%q %v", names, err)
	}
	// Settings the target has already are the user's.
	if _, err := srv.saveBodyTrackingConfig("new", bodyTrackingConfig{Characters: []bodyCharacterConfig{character("mine", "Mine")}}); err != nil {
		t.Fatal(err)
	}
	before, _ := srv.loadBodyTrackingConfig("new")
	call("stitch", "{}")
	if got, _ = srv.loadBodyTrackingConfig("new"); got.Characters[0].EntityID != "mine" || !reflect.DeepEqual(got, before) {
		t.Errorf("%+v", got)
	}
	st.fail["stitch"] = errBroken
	if code, answer := call("stitch", "{}"); code != 500 || answer["code"] != "session_stitch_failed" || answer["error"] != "disk full" {
		t.Errorf("%d %v", code, answer)
	}
	delete(st.fail, "stitch")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, answer := call("stitch", "{}"); code != 500 || answer["code"] != "session_stitch_settings_failed" {
		t.Errorf("%d %v", code, answer)
	}
}

func TestMigrationReport(t *testing.T) {
	st := newMigrationStore()
	srv := &Server{Store: st}
	ctx := context.Background()
	st.memories = []store.Memory{{ChatSessionID: "old", TurnIndex: 1}, {ChatSessionID: "old", TurnIndex: 2}, {ChatSessionID: "new", TurnIndex: 2}}
	st.canonical = []store.CanonicalStateLayer{{ChatSessionID: "old", LayerType: "scene"}, {ChatSessionID: "new", LayerType: "scene"}}
	st.evidence = []store.DirectEvidence{
		{ID: 1, ChatSessionID: "old", SourceHash: "h1", Tombstoned: true}, {ID: 2, ChatSessionID: "old", SourceHash: " h2 ", SupersededByID: 1}, {ID: 3, ChatSessionID: "old", SourceHash: "h3", SupersededByID: 99}, {ID: 4, ChatSessionID: "old"}, {ID: 5, ChatSessionID: "old", SourceHash: "h5"}, {ID: 6, ChatSessionID: "old", SourceHash: "h4"},
		{ID: 11, ChatSessionID: "new", SourceHash: "h1"}, {ID: 12, ChatSessionID: "new", SourceHash: "h2"}, {ID: 13, ChatSessionID: "new", SourceHash: "h3"}, {ID: 14, ChatSessionID: "new"}, {ID: 15, ChatSessionID: "new", SourceHash: "h4"},
	}
	report, err := srv.buildSessionMigrationReport(ctx, "old", "new")
	if err != nil {
		t.Fatal(err)
	}
	merge, dedupe := report["merge_report"].(map[string]any), report["dedupe_report"].(map[string]any)
	actions := []string{}
	for _, row := range merge["candidates"].([]map[string]any) {
		actions = append(actions, fmt.Sprint(row["source_record_id"], ">", row["target_record_id"], " ", row["action"], " ", row["unresolved_superseded_by_id"]))
	}
	if want := []string{"1>11 propagate_tombstone_then_drop_duplicate <nil>", "2>12 propagate_supersede_then_drop_duplicate <nil>", "3>13 block_unresolved_superseded_duplicate 99", "6>15 drop_duplicate <nil>"}; !slices.Equal(actions, want) {
		t.Errorf("%q", actions)
	}
	if got := fmt.Sprint(merge["tombstone_propagations"], merge["supersede_propagations"], merge["unresolved_superseded_blocks"], dedupe["memory_duplicate_source_turn"], dedupe["canonical_layer_collisions"], report["gate_status"], report["gate_reasons"], report["move_candidates"], report["source_counts"]); got !=
		"1 1 1 1 1blocked[unresolved_superseded_duplicate] 4 map[canonical_state_layers:1 chat_logs:0 direct_evidence_records:6 kg_triples:0 memories:2]" {
		t.Errorf("%s", got)
	}
	st.evidence = st.evidence[:2]
	if report, _ = srv.buildSessionMigrationReport(ctx, "old", "new"); report["gate_status"] != "ready" || fmt.Sprint(report["gate_reasons"]) != "[source_hash_source_turn_session_origin_gate_ready]" {
		t.Errorf("%v", report)
	}
	// Any of the four is something to move.
	for kind, only := range map[string]*migrationStore{"logs": newMigrationStore(), "evidence": newMigrationStore(), "memories": newMigrationStore(), "canonical": newMigrationStore(), "triples": newMigrationStore()} {
		only.memories = nil
		want := "ready 1"
		switch kind {
		case "logs":
			only.chatLogs = []store.ChatLog{{ChatSessionID: "old"}}
		case "evidence":
			only.evidence = []store.DirectEvidence{{ChatSessionID: "old"}}
		case "memories":
			only.memories = []store.Memory{{ChatSessionID: "old"}}
		case "canonical":
			only.canonical = []store.CanonicalStateLayer{{ChatSessionID: "old"}}
			want = "ready 0"
		case "triples":
			only.triples = []store.KGTriple{{ChatSessionID: "old"}, {ChatSessionID: "old"}}
			want = "blocked 2"
		}
		report, err := (&Server{Store: only}).buildSessionMigrationReport(ctx, "old", "new")
		if got := fmt.Sprint(report["gate_status"], " ", report["move_candidates"]); got != want || err != nil {
			t.Errorf("%s: %s %v", kind, got, err)
		}
	}
	report, _ = srv.buildSessionMigrationReport(ctx, "none", "new")
	if fmt.Sprint(report["gate_reasons"]) != "[source_session_empty]" {
		t.Errorf("%v", report)
	}
	for _, kind := range []string{"chat_logs", "direct_evidence", "memories", "kg_triples", "canonical"} {
		st.fail = map[string]error{kind: errBroken}
		if report, err := srv.buildSessionMigrationReport(ctx, "old", "new"); report != nil || err != errBroken {
			t.Errorf("%s: %v %v", kind, report, err)
		}
	}
	st.fail = map[string]error{"canonical": store.ErrNotEnabled}
	if _, err := srv.buildSessionMigrationReport(ctx, "old", "new"); err != nil {
		t.Errorf("%v", err)
	}
	st.fail = map[string]error{}
	srv.Store = &targetUnreadable{st}
	if _, err := srv.buildSessionMigrationReport(ctx, "old", "new"); err != errBroken {
		t.Errorf("%v", err)
	}
}
