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

func TestUpsertSendsCompactEmbeddingsOnlyWhereTheServerReadsThem(t *testing.T) {
	for _, test := range []struct {
		name, checks string
		docs         int
		wantAsked    int
		want         string
	}{
		{"supported", `{"supports_base64_encoding":true}`, chromaCompactEmbeddingsFrom, 1, `"AACAPwAAIMA="`},
		{"unsupported", `{"max_batch_size":10}`, chromaCompactEmbeddingsFrom, 1, `[1,-2.5]`},
		{"few documents", `{"supports_base64_encoding":true}`, 1, 0, `[1,-2.5]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			asked, writes := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/pre-flight-checks"):
					asked++
					fmt.Fprint(w, test.checks)
				case strings.HasSuffix(r.URL.Path, "/upsert"):
					var body struct {
						Embeddings []json.RawMessage `json:"embeddings"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					if len(body.Embeddings) != test.docs || string(body.Embeddings[0]) != test.want {
						t.Errorf("sent %d embeddings, the first as %s, want %s", len(body.Embeddings), body.Embeddings[0], test.want)
					}
					writes++
					fmt.Fprint(w, `{}`)
				default:
					fmt.Fprint(w, `{"id":"c1","name":"docs"}`)
				}
			}))
			defer server.Close()
			store, err := NewChromaStore(server.URL, "docs", "/api/v2")
			if err != nil {
				t.Fatal(err)
			}
			docs := make([]VectorDocument, test.docs)
			for i := range docs {
				docs[i] = VectorDocument{ID: fmt.Sprint(i), Embedding: []float32{1, -2.5}}
			}
			for range 2 {
				if err := store.Upsert(context.Background(), "s", docs); err != nil {
					t.Fatal(err)
				}
			}
			if asked != test.wantAsked || writes != 2 {
				t.Fatalf("asked %d times for %d writes, want %d for 2", asked, writes, test.wantAsked)
			}
		})
	}
}
