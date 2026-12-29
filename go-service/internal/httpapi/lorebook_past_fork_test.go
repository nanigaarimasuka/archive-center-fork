package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

type lorebookPastStore struct {
	store.Store
	err   error
	calls []string
}

func (f *lorebookPastStore) ListLorebookReferencePast(_ context.Context, sessionID string) ([]store.LorebookReferencePast, error) {
	f.calls = append(f.calls, "list "+sessionID)
	return []store.LorebookReferencePast{{SnapshotID: "a", EntryCount: 2, Added: 1}}, f.err
}

func (f *lorebookPastStore) GetLorebookReferencePastEntries(_ context.Context, sessionID, snapshotID string) ([]store.LorebookReferenceEntryObservation, error) {
	f.calls = append(f.calls, "get "+sessionID+" "+snapshotID)
	return []store.LorebookReferenceEntryObservation{{Key: "k", ExtensionsJSON: "{}"}}, f.err
}

func (f *lorebookPastStore) DeleteLorebookReferencePast(_ context.Context, sessionID, snapshotID string) (int, error) {
	f.calls = append(f.calls, "delete "+sessionID+" "+snapshotID)
	return 3, f.err
}

func TestLorebookPastRoutes(t *testing.T) {
	const past = "/sessions/s/lorebook-reference/past"
	entry := `{"entry_ordinal":0,"source_kind":"","key":"k","second_key":"","comment":"","content":"","normalized_search_text":"","extensions_json":"{}"}`
	listed := `{"snapshot_id":"a","first_seen_at":"0001-01-01T00:00:00Z","last_seen_at":"0001-01-01T00:00:00Z","entry_count":2,"added":1,"changed":0,"removed":0}`
	for name, tc := range map[string]struct {
		method, path string
		err          error
		code         int
		body, call   string // body is the whole answer, or for an error its code
	}{
		"list":            {"GET", past, nil, 200, `{"items":[` + listed + `],"status":"ok"}`, "list s"},
		"read":            {"GET", past + "/a", nil, 200, `{"items":[` + entry + `],"snapshot_id":"a","status":"ok"}`, "get s a"},
		"delete one":      {"DELETE", past + "/a", nil, 200, `{"deleted":3,"status":"ok"}`, "delete s a"},
		"delete all":      {"DELETE", past, nil, 200, `{"deleted":3,"status":"ok"}`, "delete s "},
		"blank session":   {"DELETE", "/sessions/%20/lorebook-reference/past", nil, 400, CodeMissingParam, ""},
		"unknown":         {"GET", past + "/x", store.ErrNotFound, 404, "lorebook_reference_past_not_found", "get s x"},
		"the current one": {"DELETE", past + "/now", store.ErrLorebookReferenceInUse, 409, "lorebook_reference_in_use", "delete s now"},
		"database error":  {"DELETE", past, errors.New("connection lost"), 500, CodeInternalError, "delete s "},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &lorebookPastStore{err: tc.err}
			mux := http.NewServeMux()
			(&Server{Store: fake}).registerLorebookReferenceRoutes(mux)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
			got := strings.TrimSpace(rec.Body.String())
			if tc.code != 200 {
				var answer map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
					t.Fatal(err)
				}
				got, _ = answer["code"].(string)
			}
			if rec.Code != tc.code || got != tc.body || strings.Join(fake.calls, "|") != tc.call {
				t.Fatalf("code=%d calls=%q got=%s", rec.Code, fake.calls, got)
			}
		})
	}
}

func TestLorebookPastRoutesWithoutTheirStore(t *testing.T) {
	mux := http.NewServeMux()
	(&Server{}).registerLorebookReferenceRoutes(mux)
	for _, method := range []string{"GET", "DELETE"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, "/sessions/s/lorebook-reference/past", nil))
		if rec.Code != 503 || !strings.Contains(rec.Body.String(), "lorebook_reference_history_unavailable") {
			t.Fatalf("%s: %d %s", method, rec.Code, rec.Body.String())
		}
	}
}

func TestLorebookEntryOrigin(t *testing.T) {
	long := "module:" + strings.Repeat("x", 248)
	for in, want := range map[string]string{
		"": "", "character": "character", " chat ": "chat", "module:m-1": "module:m-1",
		"CHARACTER": "", "persona": "", "module": "", long: long, long + "x": "",
	} {
		if got := lorebookEntryOrigin(in); got != want {
			t.Errorf("lorebookEntryOrigin(%q) = %q, want %q", in, got, want)
		}
	}
}
