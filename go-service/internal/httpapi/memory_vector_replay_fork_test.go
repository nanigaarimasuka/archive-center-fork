package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

type waitingVectorStore struct {
	store.Store
	waiting map[string]bool
}

func (s waitingVectorStore) ListWaitingVectorDocuments(context.Context, string) (map[string]bool, error) {
	return s.waiting, nil
}

// embeddingServer answers with one number per text, its length, and counts
// the texts it was asked for.
func embeddingServer(t *testing.T) (completeTurnEmbeddingConfig, *[]string) {
	t.Helper()
	asked := []string{}
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct{ Input any }
		_ = json.Unmarshal(body, &req)
		texts := stringsFromAny(req.Input)
		if text, ok := req.Input.(string); ok {
			texts = []string{text}
		}
		data := []map[string]any{}
		mu.Lock()
		defer mu.Unlock()
		for i, text := range texts {
			asked = append(asked, text)
			data = append(data, map[string]any{"index": i, "embedding": []float64{float64(len(text))}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "m", "data": data})
	}))
	t.Cleanup(server.Close)
	return completeTurnEmbeddingConfig{APIKey: "k", Endpoint: server.URL + "/v1/embeddings", Model: "m", Provider: "openai", TimeoutMs: 5000}, &asked
}

func TestStoredVectorsStayOnlyWhenNothingChanged(t *testing.T) {
	cfg, asked := embeddingServer(t)
	stored := func(id, text, model string) vector.VectorDocument {
		return vector.VectorDocument{ID: id, DocumentText: text, Metadata: map[string]any{
			"content_fingerprint": vectorContentFingerprint(text), "source_revision": "r1",
			"source_contract": "c", "index_identity": "i", "embedding_model": model,
		}}
	}
	mem := store.Memory{ID: 7, ChatSessionID: "sid", Embedding: "[0.5]", EmbeddingModel: "M"}
	docs := []vector.VectorDocument{
		stored("evidence:same", "text", "m"), stored("evidence:other-model", "text", "x"),
		stored("evidence:waiting", "text", "m"), stored(memoryVectorDocumentID("sid", mem), "summary", "m"),
	}
	s := &Server{Store: waitingVectorStore{waiting: map[string]bool{"evidence:waiting": true}}}
	ctx := s.withStoredVectors(context.Background(), "sid", cfg, docs, []store.Memory{mem})

	item := func(id, text, revision string) *store.MemoryVectorOutboxItem {
		doc := stored(id, text, "")
		doc.Metadata["source_revision"] = revision
		return &store.MemoryVectorOutboxItem{Operation: "upsert", DocumentID: id, DocumentJSON: mustCompactJSON(doc)}
	}
	for name, tc := range map[string]struct {
		item *store.MemoryVectorOutboxItem
		want bool
	}{
		"same text":       {item("evidence:same", "text", "r1"), true},
		"changed text":    {item("evidence:same", "other", "r1"), false},
		"changed source":  {item("evidence:same", "text", "r2"), false},
		"another model":   {item("evidence:other-model", "text", "r1"), false},
		"still waiting":   {item("evidence:waiting", "text", "r1"), false},
		"no vector there": {item("evidence:new", "text", "r1"), false},
		"delete stored":   {&store.MemoryVectorOutboxItem{Operation: "delete", DocumentID: "evidence:same"}, false},
		"delete waiting":  {&store.MemoryVectorOutboxItem{Operation: "delete", DocumentID: "evidence:waiting"}, false},
		"delete missing":  {&store.MemoryVectorOutboxItem{Operation: "delete", DocumentID: "evidence:new"}, true},
	} {
		if got := store.VectorSettled(ctx, tc.item); got != tc.want {
			t.Errorf("%s: unchanged = %v, want %v", name, got, tc.want)
		}
	}

	if got, _, err := embedMemoryText(ctx, cfg, "summary"); err != nil || got != "[0.5]" || len(*asked) != 0 {
		t.Fatalf("an unchanged memory was embedded again: %q %v, asked %d", got, err, len(*asked))
	}
	if got, _, err := embedMemoryText(ctx, cfg, "new summary"); err != nil || got == "[0.5]" || len(*asked) != 1 {
		t.Fatalf("a changed memory kept its embedding: %q %v, asked %d", got, err, len(*asked))
	}
}

func TestReplayEmbeddingsAheadOfTheTurns(t *testing.T) {
	cfg, asked := embeddingServer(t)
	candidates, texts := []adminCanonicalMemoryReplayCandidate{}, []string{}
	for turn := 1; turn <= 300; turn++ {
		result := mustCompactJSON(map[string]any{"turn_summary": "The travellers reached stop " + string(rune('a'+turn%26)) + mustCompactJSON(turn)})
		source := &store.MemorySourceRevision{
			SourceRevision: mustCompactJSON(turn), LogicalTurnID: "t", TurnIndex: turn, AssistantContent: "They travelled on.",
			DerivedAdmissionState: "committed", DerivedAdmissionVersion: store.MemoryAdmissionContract,
			DerivedExtractorVersion: completeTurnCriticPipelineVersion, DerivedIndexVersion: memoryAdmissionIndexVersion, DerivedResultJSON: result,
		}
		source.DerivedResultHash = memoryAdmissionResultHashFromCanonicalJSON(source.SourceRevision, result, source.DerivedAdmissionVersion, source.DerivedExtractorVersion, source.DerivedIndexVersion)
		candidates = append(candidates, adminCanonicalMemoryReplayCandidate{Source: source, RequiresEmbedding: true})
		texts = append(texts, replayMemoryText(context.Background(), source))
	}
	embedder := &replayEmbedder{cfg: cfg, stored: map[string]embeddedText{}}
	ctx, stop := context.WithCancel(context.WithValue(context.Background(), replayEmbedderContextKey{}, embedder))
	defer stop()
	embedder.prefetch(ctx, candidates)
	for i, text := range texts {
		embedder.save(i)
		if text == "" {
			t.Fatalf("turn %d has no text", i+1)
		}
		got, _, err := embedMemoryText(ctx, cfg, text)
		if values := parseFloat32JSONList(got); err != nil || len(values) != 1 || int(values[0]) != len(text) {
			t.Fatalf("turn %d: %q %v", i+1, got, err)
		}
	}
	if len(*asked) != len(texts) {
		t.Fatalf("asked for %d embeddings, want %d", len(*asked), len(texts))
	}
}
