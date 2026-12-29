package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
)

// validAdmission is a turn whose extraction may be saved; change it before its
// hash is made.
func validAdmission(change func(*MemoryAdmission)) *MemoryAdmission {
	a := &MemoryAdmission{
		ContractVersion: MemoryAdmissionContract, ChatSessionID: "s", SourceRevision: "r", TurnIndex: 3,
		DerivationVersion: "d", ExtractorVersion: "e", IndexVersion: "i", ResultJSON: `{"turn_summary":"x"}`,
		Memory:       &Memory{ChatSessionID: "s", TurnIndex: 3},
		Evidence:     []*DirectEvidence{nil, {ChatSessionID: "s", SourceTurnStart: 3, SourceTurnEnd: 3, CaptureStage: "critic_extract"}},
		PreciseUnits: []*PreciseMemoryUnit{nil, {ChatSessionID: "s", SourceRevision: "r", SourceTurnStart: 3, SourceTurnEnd: 3}},
		CreatedAt:    time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	if change != nil {
		change(a)
	}
	a.ResultHash = memoryAdmissionExpectedResultHash(a)
	return a
}

func TestValidateMemoryAdmission(t *testing.T) {
	const (
		invalid  = "invalid memory admission"
		memory   = "memory admission projection identity mismatch"
		evidence = "evidence admission projection identity mismatch"
		precise  = "precise memory admission projection identity mismatch"
	)
	for name, test := range map[string]struct {
		change func(*MemoryAdmission)
		want   string
	}{
		"valid":                     {nil, ""},
		"nothing but the turn":      {func(a *MemoryAdmission) { a.Memory, a.Evidence, a.PreciseUnits = nil, nil, nil }, ""},
		"other contract":            {func(a *MemoryAdmission) { a.ContractVersion = "v0" }, invalid},
		"no session":                {func(a *MemoryAdmission) { a.ChatSessionID = " " }, invalid},
		"no revision":               {func(a *MemoryAdmission) { a.SourceRevision = "" }, invalid},
		"turn zero":                 {func(a *MemoryAdmission) { a.TurnIndex = 0 }, invalid},
		"turn below zero":           {func(a *MemoryAdmission) { a.TurnIndex = -1 }, invalid},
		"no derivation":             {func(a *MemoryAdmission) { a.DerivationVersion = "" }, invalid},
		"no extractor":              {func(a *MemoryAdmission) { a.ExtractorVersion = "" }, invalid},
		"no index":                  {func(a *MemoryAdmission) { a.IndexVersion = "\t" }, invalid},
		"no result":                 {func(a *MemoryAdmission) { a.ResultJSON = "" }, invalid},
		"broken result":             {func(a *MemoryAdmission) { a.ResultJSON = "{" }, invalid},
		"result is null":            {func(a *MemoryAdmission) { a.ResultJSON = "null" }, invalid},
		"result is a list":          {func(a *MemoryAdmission) { a.ResultJSON = "[]" }, invalid},
		"memory of another session": {func(a *MemoryAdmission) { a.Memory.ChatSessionID = "t" }, memory},
		"memory of another turn":    {func(a *MemoryAdmission) { a.Memory.TurnIndex = 4 }, memory},
		"evidence elsewhere":        {func(a *MemoryAdmission) { a.Evidence[1].ChatSessionID = "t" }, evidence},
		"evidence starts earlier":   {func(a *MemoryAdmission) { a.Evidence[1].SourceTurnStart = 2 }, evidence},
		"evidence ends later":       {func(a *MemoryAdmission) { a.Evidence[1].SourceTurnEnd = 4 }, evidence},
		"evidence of another stage": {func(a *MemoryAdmission) { a.Evidence[1].CaptureStage = "manual" }, evidence},
		"unit elsewhere":            {func(a *MemoryAdmission) { a.PreciseUnits[1].ChatSessionID = "t" }, precise},
		"unit of another revision":  {func(a *MemoryAdmission) { a.PreciseUnits[1].SourceRevision = "q" }, precise},
		"unit starts earlier":       {func(a *MemoryAdmission) { a.PreciseUnits[1].SourceTurnStart = 2 }, precise},
		"unit ends later":           {func(a *MemoryAdmission) { a.PreciseUnits[1].SourceTurnEnd = 4 }, precise},
	} {
		if got := errorText(validateMemoryAdmission(validAdmission(test.change))); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
	if got := errorText(validateMemoryAdmission(nil)); got != invalid {
		t.Errorf("nil: %q", got)
	}
	for hash, want := range map[string]string{"": invalid, "short": invalid, strings.Repeat("0", 64): "memory admission result hash mismatch"} {
		a := validAdmission(nil)
		a.ResultHash = hash
		if got := errorText(validateMemoryAdmission(a)); got != want {
			t.Errorf("hash %q: %q, want %q", hash, got, want)
		}
	}
	if got := memoryAdmissionExpectedResultHash(nil); got != "" {
		t.Errorf("hash of nothing: %q", got)
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestMemoryVectorDocumentMetadata(t *testing.T) {
	chunks := []string{"before", "text"}
	got := memoryVectorDocumentMetadata(" r ", " c ", " i ", "text", " model ", chunks, 1)
	want := map[string]any{"source_revision": "r", "source_contract": "c", "index_identity": "i",
		"content_fingerprint": "982d9e3eb996f559e633f4d194def3761d909f5a3b647d1a851fead67c32c9d1",
		"embedding_model":     "model", "contextualized_embedding_inputs": []string{"before", "text"}, "contextualized_embedding_index": 1}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	chunks[0] = "changed later"
	if got["contextualized_embedding_inputs"].([]string)[0] != "before" {
		t.Error("the metadata shares the chunks of its caller")
	}
	if bare := memoryVectorDocumentMetadata("r", "c", "i", "text", " ", nil, 1); len(bare) != 4 {
		t.Errorf("without a model and chunks: %v", bare)
	}
	if got := mustJSON(math.NaN()); got != "[]" {
		t.Errorf("what has no JSON is an empty list, not %q", got)
	}
}

func TestWaitMemoryAdmissionTransactionRetry(t *testing.T) {
	start := time.Now()
	if err := waitMemoryAdmissionTransactionRetry(context.Background(), 2); err != nil || time.Since(start) < 50*time.Millisecond {
		t.Errorf("waited %v, %v; want 50 ms", time.Since(start), err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitMemoryAdmissionTransactionRetry(canceled, 1000); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

// Without a transaction there is nothing to save in, so what is wrong with a
// vector must be found before the database is asked.
func TestEnqueueAdmissionVectorsRefuses(t *testing.T) {
	for name, test := range map[string]struct {
		vector MemoryAdmissionVector
		want   string
	}{
		"unknown kind":       {MemoryAdmissionVector{ArtifactType: "dream"}, `unsupported admission vector artifact "dream"`},
		"no kind":            {MemoryAdmissionVector{}, `unsupported admission vector artifact ""`},
		"memory not saved":   {MemoryAdmissionVector{ArtifactType: "memory"}, "admission vector source row is missing"},
		"evidence not saved": {MemoryAdmissionVector{ArtifactType: "evidence", EvidenceText: "x"}, "admission vector source row is missing"},
	} {
		n, err := enqueueAdmissionVectorsTx(context.Background(), nil, validAdmission(func(a *MemoryAdmission) { a.Vectors = []MemoryAdmissionVector{test.vector} }), 0, nil)
		if n != 0 || errorText(err) != test.want {
			t.Errorf("%s: %d, %v, want %q", name, n, err, test.want)
		}
	}
	nan := validAdmission(func(a *MemoryAdmission) {
		a.Vectors = []MemoryAdmissionVector{{ArtifactType: "memory", Embedding: []float32{float32(math.NaN())}}}
	})
	var unsupported *json.UnsupportedValueError
	if n, err := enqueueAdmissionVectorsTx(context.Background(), nil, nan, 1, nil); n != 0 || !errors.As(err, &unsupported) {
		t.Errorf("a vector that is no number: %d, %v", n, err)
	}
	refresh := WithMemoryAdmissionVectorReplay(context.Background(), true, false)
	for name, item := range map[string]*MemoryVectorOutboxItem{"nil": nil, "no key": {OperationKey: " "}, "broken": {OperationKey: "k", DocumentJSON: "{"}} {
		if queued, err := enqueueAdmissionVectorOperation(refresh, nil, item); queued || err == nil {
			t.Errorf("%s: %v, %v", name, queued, err)
		}
	}
}

func TestCommitMemoryAdmissionFailures(t *testing.T) {
	deadlock := &mysql.MySQLError{Number: 1213, Message: "deadlock"}
	gone := errors.New("connection lost")
	columns := []string{"lifecycle_state", "derived_admission_state", "derived_admission_version", "derived_extractor_version", "derived_index_version", "derived_result_hash"}
	admission := validAdmission(nil)
	hash := admission.ResultHash
	for name, test := range map[string]struct {
		expect func(sqlmock.Sqlmock)
		is     error
		want   string
	}{
		"deadlock three times, the result is kept": {func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin().WillReturnError(deadlock)
			mock.ExpectBegin().WillReturnError(deadlock)
			mock.ExpectBegin().WillReturnError(deadlock)
			mock.ExpectExec("UPDATE memory_source_revisions").WillReturnResult(sqlmock.NewResult(0, 1))
		}, deadlock, "Error 1213: deadlock"},
		"other failures are not tried again": {func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin().WillReturnError(gone)
			mock.ExpectExec("UPDATE memory_source_revisions").WillReturnResult(sqlmock.NewResult(0, 1))
		}, gone, "connection lost"},
		"kept before": {func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin().WillReturnError(gone)
			mock.ExpectExec("UPDATE memory_source_revisions").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("SELECT lifecycle_state").WithArgs("s", "r", 3).WillReturnRows(sqlmock.NewRows(columns).AddRow("active", "committed", "d", "e", "i", hash))
		}, gone, "connection lost"},
		"another result was kept": {func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin().WillReturnError(gone)
			mock.ExpectExec("UPDATE memory_source_revisions").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("SELECT lifecycle_state").WillReturnRows(sqlmock.NewRows(columns).AddRow("active", "committed", "d", "e", "i", "other"))
		}, gone, "connection lost; stage successful critic result: memory admission result staging conflict"},
		"the turn was replaced": {func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin().WillReturnError(gone)
			mock.ExpectExec("UPDATE memory_source_revisions").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("SELECT lifecycle_state").WillReturnRows(sqlmock.NewRows(columns).AddRow("superseded", "pending", "d", "e", "i", hash))
		}, gone, "connection lost; stage successful critic result: " + ErrSourceRevisionStale.Error()},
		"the turn is gone": {func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin().WillReturnError(gone)
			mock.ExpectExec("UPDATE memory_source_revisions").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("SELECT lifecycle_state").WillReturnError(sql.ErrNoRows)
		}, gone, "connection lost; stage successful critic result: " + ErrSourceRevisionStale.Error()},
		"cannot be kept": {func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin().WillReturnError(gone)
			mock.ExpectExec("UPDATE memory_source_revisions").WillReturnError(errors.New("still lost"))
		}, gone, "connection lost; stage successful critic result: still lost"},
		"unknown whether it was kept": {func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin().WillReturnError(gone)
			mock.ExpectExec("UPDATE memory_source_revisions").WillReturnResult(sqlmock.NewErrorResult(errors.New("no count")))
		}, gone, "connection lost; stage successful critic result: no count"},
		// A lost connection does not mean that the turn was replaced.
		"cannot be looked up": {func(mock sqlmock.Sqlmock) {
			mock.ExpectBegin().WillReturnError(gone)
			mock.ExpectExec("UPDATE memory_source_revisions").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("SELECT lifecycle_state").WillReturnError(errors.New("lost again"))
		}, gone, "connection lost; stage successful critic result: lost again"},
	} {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		test.expect(mock)
		result, err := (&mariadbStore{db: db}).CommitMemoryAdmission(context.Background(), admission)
		if !errors.Is(err, test.is) || errorText(err) != test.want || !reflect.DeepEqual(result, MemoryAdmissionResult{}) {
			t.Errorf("%s:\ngot  %+v, %v\nwant %s", name, result, err, test.want)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		db.Close()
	}

	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	mock.ExpectBegin().WillReturnError(deadlock)
	if _, err := (&mariadbStore{db: db}).CommitMemoryAdmission(ctx, admission); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("given up while waiting for the next try: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Error(err)
	}
	if _, err := (&mariadbStore{db: db}).CommitMemoryAdmission(context.Background(), nil); errorText(err) != "invalid memory admission" {
		t.Errorf("nil: %v", err)
	}
}
