package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/store"
	"github.com/risulongmemory/archive-center-go/internal/vector"
)

// editedStore shows row 7 of session s and answers edits with err.
type editedStore struct {
	store.Store
	err    error
	edits  int
	audits int
}

func (s *editedStore) ListMemories(context.Context, string, int, int) ([]store.Memory, error) {
	return []store.Memory{{ID: 7, ChatSessionID: "s", SummaryJSON: "{}"}}, nil
}
func (s *editedStore) ListKGTriples(context.Context, string) ([]store.KGTriple, error) {
	return []store.KGTriple{{ID: 7, ChatSessionID: "s"}}, nil
}
func (s *editedStore) ListEvidence(context.Context, string) ([]store.DirectEvidence, error) {
	return []store.DirectEvidence{{ID: 7, ChatSessionID: "s"}}, nil
}
func (s *editedStore) SaveAuditLog(context.Context, *store.AuditLog) error { s.audits++; return nil }
func (s *editedStore) UpdateMemoryExplorerFields(context.Context, string, int64, store.MemoryExplorerPatch) error {
	s.edits++
	return s.err
}
func (s *editedStore) UpdateKGTripleExplorerFields(context.Context, string, int64, store.KGTripleExplorerPatch) error {
	s.edits++
	return s.err
}
func (s *editedStore) UpdateDirectEvidenceExplorerFields(context.Context, string, int64, store.DirectEvidenceExplorerPatch) error {
	s.edits++
	return s.err
}
func (s *editedStore) DeleteMemoryByID(context.Context, string, int64) error         { return s.err }
func (s *editedStore) DeleteDirectEvidenceByID(context.Context, string, int64) error { return s.err }
func (s *editedStore) DeleteKGTripleByID(context.Context, string, int64) error       { return s.err }
func (s *editedStore) DeleteCharacterByName(context.Context, string, string) error   { return s.err }

func TestExplorerEditAnswers(t *testing.T) {
	routes := map[string]string{
		"/explorer/memories/":        `"importance":0.5`,
		"/explorer/kg_triples/":      `"subject":"a"`,
		"/explorer/direct-evidence/": `"evidence_text":"a"`,
	}
	for path, field := range routes {
		send := func(st *editedStore, id, body string) *httptest.ResponseRecorder {
			cfg := config.Default()
			cfg.StoreMode = config.StoreModeMariaDBAuthority
			mux := http.NewServeMux()
			(&Server{Cfg: cfg, Store: st, Vector: vector.NewFakeVectorStore()}).RegisterRoutes(mux)
			answer := httptest.NewRecorder()
			mux.ServeHTTP(answer, httptest.NewRequest(http.MethodPatch, path+id, strings.NewReader(body)))
			return answer
		}
		good := `{"chat_session_id":" s ",` + field + `}`
		for _, test := range []struct {
			name, id, body string
			err            error
			status, edits  int
			text           string
		}{
			{"saved", "7", good, nil, 200, 1, ""},
			{"deleted since it was shown", "7", good, store.ErrNotFound, 404, 1, "Not Found"},
			{"no database", "7", good, store.ErrNotEnabled, 503, 1, "PATCH " + path},
			{"lost connection", "7", good, errors.New("connection lost"), 500, 1, "connection lost"},
			{"another row", "8", good, nil, 404, 0, "Not Found"},
			{"another session", "7", `{"chat_session_id":"t",` + field + `}`, nil, 404, 0, "Not Found"},
			{"no session", "7", `{` + field + `}`, nil, 400, 0, "chat_session_id"},
			{"session null", "7", `{"chat_session_id":null,` + field + `}`, nil, 400, 0, "chat_session_id"},
			{"session empty", "7", `{"chat_session_id":" ",` + field + `}`, nil, 400, 0, "chat_session_id"},
			{"session of another kind", "7", `{"chat_session_id":7,` + field + `}`, nil, 400, 0, "chat_session_id"},
			{"nothing to change", "7", `{"chat_session_id":"s"}`, nil, 400, 0, ""},
			{"null", "7", `null`, nil, 400, 0, ""},
			{"a list", "7", `[]`, nil, 400, 0, ""},
			{"broken", "7", `{`, nil, 400, 0, ""},
			{"empty", "7", ``, nil, 400, 0, ""},
			{"no number", "x", good, nil, 400, 0, ""},
			{"too large a number", "99999999999999999999", good, nil, 400, 0, ""},
		} {
			st := &editedStore{Store: store.NewNoopStore(), err: test.err}
			answer := send(st, test.id, test.body)
			if answer.Code != test.status || st.edits != test.edits || !strings.Contains(answer.Body.String(), test.text) {
				t.Errorf("%s %s: %d after %d edits, want %d after %d: %s", path, test.name, answer.Code, st.edits, test.status, test.edits, answer.Body)
			}
			if saved := test.status == 200; saved != (st.audits > 0) {
				t.Errorf("%s %s: %d entries in the audit log", path, test.name, st.audits)
			}
		}
	}
}
