package vector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A session with more vectors than SQLite binds variables is read in pages,
// and a document two pages share is listed once.
func TestChromaListDocumentsReadsLongSessionsInPages(t *testing.T) {
	const stored = 35837
	offsets := []int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"id":"c1","name":"vectors"}`))
			return
		}
		var body struct {
			Limit  int            `json:"limit"`
			Offset int            `json:"offset"`
			Where  map[string]any `json:"where"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !strings.HasSuffix(r.URL.Path, "/get") || body.Limit <= 0 || body.Limit > 32766 || body.Where["chat_session_id"] != "long" {
			http.Error(w, "too many SQL variables", http.StatusInternalServerError)
			return
		}
		offsets = append(offsets, body.Offset)
		ids, docs := []string{}, []string{}
		metas := []map[string]any{}
		for i := body.Offset; i < body.Offset+body.Limit && i < stored; i++ {
			n := i
			if i == body.Offset && i > 0 {
				n = i - 1 // a row shifted between two pages
			}
			ids = append(ids, fmt.Sprintf("memory:%d", n))
			docs = append(docs, fmt.Sprintf("text %d", n))
			metas = append(metas, map[string]any{"chat_session_id": "long", "tier": "memory"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ids": ids, "documents": docs, "metadatas": metas})
	}))
	defer ts.Close()
	raw, err := NewChromaStore(ts.URL, "vectors", "/api/v2")
	if err != nil {
		t.Fatal(err)
	}
	docs, err := raw.(DocumentLister).ListDocuments(context.Background(), "long")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(offsets) != "[0 10000 20000 30000]" || len(docs) != stored-3 {
		t.Fatalf("offsets %v, %d documents", offsets, len(docs))
	}
	last := docs[len(docs)-1]
	if last.ID != "memory:35836" || last.DocumentText != "text 35836" || last.Tier != "memory" {
		t.Fatalf("last document = %+v", last)
	}
}
