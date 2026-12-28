package httpapi

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
)

// servePreparedTurn answers a prepare-turn request and adds to the answer what
// the finished run holds but the plugin is not sent, so that tests can check it.
func servePreparedTurn(t *testing.T, s *Server, rec *httptest.ResponseRecorder, req *http.Request) {
	t.Helper()
	plain := httptest.NewRecorder()
	run := s.prepareTurn(plain, req)
	rec.Code = plain.Code
	answer := map[string]any{}
	if err := json.Unmarshal(plain.Body.Bytes(), &answer); err != nil || plain.Code != http.StatusOK {
		rec.Body = plain.Body
		return
	}
	pack := maps.Clone(run.injectionPack)
	maps.Copy(pack, mapFromAny(answer["injection_pack"]))
	pack["counts"] = run.injectionPack["counts"]
	for key, value := range map[string]any{
		"injection_text":        nilIfEmpty(run.injectionText),
		"input_context_text":    nilIfEmpty(run.inputContextText),
		"injection_pack":        pack,
		"uncut_memory_plan":     run.injectionPack["memory_delivery_plan"],
		"vector_shadow":         run.vectorShadow,
		"supervisor_input_pack": run.supervisorInputPack,
		"critic_input_pack":     run.criticInputPack,
		"reference_recall":      run.referenceRecall,
		"primary_canon_base":    run.primaryCanonBase,
		"progression_ledger":    run.progressionLedger,
	} {
		answer[key] = value
	}
	raw, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	rec.Body.Write(raw)
}

// preparedTurnAnswer sends a prepare-turn request that must succeed.
func preparedTurnAnswer(t *testing.T, s *Server, body map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	servePreparedTurn(t, s, rec, httptest.NewRequest(http.MethodPost, "/prepare-turn", bytes.NewReader(raw)))
	answer := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("prepare-turn status=%d body=%s", rec.Code, rec.Body.String())
	}
	return answer
}
