package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	archiveStore "github.com/risulongmemory/archive-center-go/internal/store"
)

// everyTable fills all tables with made-up rows and can put them back.
type everyTable struct {
	t       *testing.T
	db      *sql.Conn
	names   []string
	inserts map[string][]string
	sums    map[string]string
}

func newEveryTable(t *testing.T, db *sql.DB) *everyTable {
	t.Helper()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	e := &everyTable{t: t, db: conn, inserts: map[string][]string{}}
	e.exec("SET foreign_key_checks = 0")
	e.exec("SET check_constraint_checks = 0")
	rows, err := conn.QueryContext(context.Background(), `SELECT c.table_name, c.column_name, c.data_type, c.column_type FROM information_schema.columns AS c
		JOIN information_schema.tables AS t ON t.table_schema = c.table_schema AND t.table_name = c.table_name AND t.table_type = 'BASE TABLE'
		WHERE c.table_schema = DATABASE() AND c.extra NOT LIKE '%GENERATED%' ORDER BY c.table_name, c.ordinal_position`)
	if err != nil {
		t.Fatal(err)
	}
	columns := map[string][]string{}
	values := map[string][3][]string{}
	for rows.Next() {
		var table, column, kind, full string
		if err := rows.Scan(&table, &column, &kind, &full); err != nil {
			t.Fatal(err)
		}
		if columns[table] == nil {
			e.names = append(e.names, table)
		}
		columns[table] = append(columns[table], "`"+column+"`")
		row := values[table]
		for i := range row {
			row[i] = append(row[i], everyValue(table, column, kind, full, i+1))
		}
		values[table] = row
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, table := range e.names {
		for _, row := range values[table] {
			e.inserts[table] = append(e.inserts[table], "INSERT IGNORE INTO `"+table+"` ("+strings.Join(columns[table], ",")+") VALUES ("+strings.Join(row, ",")+")")
		}
		e.fill(table)
	}
	e.sums = e.checksums()
	return e
}

// everyValue: the first row has "s1" and 1 everywhere, the second "s2" and 2,
// the third is another row of the first session.
func everyValue(table, column, kind, full string, row int) string {
	if value := map[string]string{
		"chat_logs.role": "user|user|assistant", "chat_logs.turn_index": "1|2|1",
		"canon_pack_installs.manifest_sha256":             strings.Repeat("a", 64),
		"precise_memory_units.source_span_start":          "0",
		"canon_pack_installs.lifecycle_status":            "inactive",
		"entity_identities.lifecycle_state":               "active",
		"entity_identity_surfaces.lifecycle_state":        "active",
		"memory_reprocessing_jobs.status":                 "leased",
		"memory_reprocessing_jobs.lease_until":            "2026-01-03 00:00:00",
		"memory_source_revisions.lifecycle_state":         "active",
		"memory_source_revisions.derived_admission_state": "pending",
		"memory_source_revisions.branch_state":            "observed",
		"memory_vector_outbox.lease_until":                "2026-01-03 00:00:00",
		"memory_vector_outbox.operation":                  "delete",
		"memory_vector_outbox.required_source_state":      "inactive",
		"memory_vector_outbox.status":                     "leased",
		"precise_memory_units.memory_kind":                "event",
		"source_discovery_jobs.job_state":                 "completed",
		"storylines.status":                               "active",
	}[table+"."+column]; value != "" {
		if rows := strings.Split(value, "|"); len(rows) == 3 { // Another one in each row.
			value = rows[row-1]
		}
		return "'" + value + "'"
	}
	switch kind {
	case "tinyint":
		return strconv.Itoa(row / 3)
	case "int", "bigint", "smallint", "mediumint":
		return strconv.Itoa(row)
	case "double", "float", "decimal":
		return "0.5"
	case "datetime", "timestamp":
		return "'2026-01-02 03:04:05'"
	case "date":
		return "'2026-01-02'"
	case "enum":
		return strings.Split(strings.TrimPrefix(full, "enum("), ",")[0]
	}
	if strings.HasSuffix(column, "_ids_json") || column == "enabled_modules_json" {
		return "'[]'"
	}
	if strings.Contains(column, "json") || strings.HasPrefix(column, "embedding") && column != "embedding_model" || strings.HasPrefix(column, "key_e") {
		return "'{}'"
	}
	if row == 3 && strings.HasSuffix(column, "session_id") {
		row = 1
	}
	return fmt.Sprintf("'s%d'", row)
}

func (e *everyTable) exec(statement string) {
	e.t.Helper()
	if _, err := e.db.ExecContext(context.Background(), statement); err != nil {
		e.t.Fatalf("%.200s: %v", statement, err)
	}
}

func (e *everyTable) fill(table string) {
	e.t.Helper()
	e.exec("DELETE FROM `" + table + "`")
	for _, insert := range e.inserts[table] {
		e.exec(insert)
	}
}

func (e *everyTable) checksums() map[string]string {
	e.t.Helper()
	rows, err := e.db.QueryContext(context.Background(), "CHECKSUM TABLE `"+strings.Join(e.names, "`,`")+"`")
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	sums := map[string]string{}
	for rows.Next() {
		var table string
		var sum sql.NullString
		if err := rows.Scan(&table, &sum); err != nil {
			e.t.Fatal(err)
		}
		sums[table[strings.Index(table, ".")+1:]] = sum.String
	}
	return sums
}

// changed says which tables differ from the start, and puts them back.
func (e *everyTable) changed() []string {
	e.t.Helper()
	var changed []string
	for table, sum := range e.checksums() {
		if sum != e.sums[table] {
			changed = append(changed, table)
			e.fill(table)
		}
	}
	slices.Sort(changed)
	return changed
}

// everyArgument is a value with something in every field.
func everyArgument(t reflect.Type, field string) reflect.Value {
	v := reflect.New(t).Elem()
	switch t.Kind() {
	case reflect.String:
		v.SetString("s1")
		if strings.HasSuffix(field, "JSON") || strings.HasPrefix(field, "Embedding") && field != "EmbeddingModel" || field == "Evidence" || strings.HasPrefix(field, "KeyE") {
			v.SetString("{}")
		}
	case reflect.Int, reflect.Int32, reflect.Int64:
		v.SetInt(1)
		if t == reflect.TypeFor[time.Duration]() {
			v.SetInt(int64(time.Minute))
		}
	case reflect.Float32, reflect.Float64:
		v.SetFloat(0.5)
	case reflect.Pointer:
		v.Set(reflect.New(t.Elem()))
		v.Elem().Set(everyArgument(t.Elem(), field))
	case reflect.Slice:
		v = reflect.Append(v, everyArgument(t.Elem(), field))
	case reflect.Map:
		v.Set(reflect.MakeMap(t))
	case reflect.Struct:
		if t == reflect.TypeFor[time.Time]() {
			return reflect.ValueOf(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
		}
		for i := range t.NumField() {
			if t.Field(i).IsExported() {
				v.Field(i).Set(everyArgument(t.Field(i).Type, t.Field(i).Name))
			}
		}
	}
	return v
}

// everyCallOf has the arguments of the calls that the usual ones do not get far
// with; what is not of the wanted type is made up.
func everyCallsOf(t *testing.T) map[string][][]any {
	later := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	texts, ok := archiveStore.MemoryTextTableByName("memories")
	if !ok {
		t.Fatal("no text table of memories")
	}
	edit := archiveStore.HistoricalTurnEdit{ChatSessionID: "s1", TurnIndex: 1, UserContent: "new", AssistantContent: "new", EditedAt: later}
	item := func(kind string) *archiveStore.ReferenceLibraryItemUpdate {
		update := everyArgument(reflect.TypeFor[*archiveStore.ReferenceLibraryItemUpdate](), "").Interface().(*archiveStore.ReferenceLibraryItemUpdate)
		update.Kind = kind
		return update
	}
	return map[string][][]any{
		"ClaimMemoryReprocessingJob":             {{"s1", later}},
		"ClaimMemoryVectorOperations":            {{"s1", later}},
		"ClaimMemoryVectorOperationsByOperation": {{"s1", later, time.Minute, "delete"}},
		"DeleteHierarchySummaryRange":            {{"chapter"}, {"arc"}, {"saga"}},
		"InvalidateSourceRevisions":              {{"s1", 1, "invalidated"}, {"s1", 1, "deleted"}, {"s1", 1, "superseded"}},
		"MemoryTextRowIDs":                       {{"s1", texts}},
		"VisitMemoryTextRows":                    {{"s1", texts, []int64{1}, func(archiveStore.MemoryTextRow) {}}},
		"ReplaceLogicalTurn":                     {{archiveStore.LogicalTurnReplacement{ChatSessionID: "s1", TurnIndex: 1, UserContent: "u", AssistantContent: "a", CreatedAt: later}}},
		"EnqueueMemoryReprocessingJob":           {{&archiveStore.MemoryReprocessingJob{IdempotencyKey: "new", ChatSessionID: "s1", SourceRevision: "s1", Status: "pending"}}},
		"EnqueueMemoryVectorOperation":           {{&archiveStore.MemoryVectorOutboxItem{OperationKey: "new", Operation: "delete", ChatSessionID: "s1", SourceRevision: "s1", DocumentID: "d", RequiredSourceState: "inactive", Status: "pending"}}},
		"CreateReferenceWork":                    {{&archiveStore.ReferenceWork{WorkID: "new", Title: "t"}}},
		"DeleteReferenceWork":                    {{"s1"}, {"s2"}},
		"SaveReferenceDocument":                  {{&archiveStore.ReferenceDocument{DocumentID: "new", WorkID: "s1", ContinuityID: "s1", ContentHash: "h", RawText: "t"}}},
		"SaveForkLineageRecord":                  {{archiveStore.ForkLineageRecord{ChatSessionID: "new", CopiedFromSessionID: "s1", ForkTurn: 1, ForkSourceRole: "user"}}},
		"SaveEntityIdentityLink":                 {{&archiveStore.EntityIdentityLink{LinkID: "new", ChatSessionID: "s1", SourceEntityID: "s1", TargetEntityID: "s3", LinkKind: "same", LinkState: "reviewed", EvidenceJSON: "{}", MappingRevision: 1, SourceContract: "c", SourceRevision: "s1"}}},
		"ReplaceHistoricalTurnText":              {{edit}},
		"ReviseHistoricalTurn":                   {{edit}},
		"RollbackCanonicalTail":                  {{archiveStore.LogicalTurnRollback{ChatSessionID: "s1", TurnIndex: 1, Reason: "r", CreatedAt: later}}},
		"SaveSourceDiscoveryJob":                 {{archiveStore.SourceDiscoveryInput{WorkQuery: "q"}, "created"}},
		"SetCanonPackLifecycle":                  {{"s1", "activate"}, {"s1", "deactivate"}, {"s1", "remove"}, {"s1", "rollback"}},
		"UpdateCaptureVerificationRepair":        {{int64(1), "verified", "", "{}", int64(1), true}, {int64(1), "degraded", "lost", "", int64(0), false}},
		"UpdateReferenceCandidateReview":         {{"s1", "timeline", "s1", "approved"}, {"s1", "entity", "s1", "rejected"}, {"s1", "claim", "s1", "pending"}},
		"UpdateReferenceLibraryItem":             {{item("timeline")}, {item("entity")}, {item("claim")}},
		"UpdateSessionMigrationVectorStatus":     {{int64(1), "done", 1, "[]"}},
		"UpdateSourceDiscoveryJob":               {{"s1", "failed"}},
		"UpdateStatusEffectState":                {{int64(1), "cleared", "{}", 1}},
	}
}

// Every call of the store with a real database: without arguments, and with
// each of its statements failing once.
func TestEveryStatementOfTheStoreFails(t *testing.T) {
	db, _ := feedback43Database(t)
	var name string
	if err := db.QueryRow("SELECT DATABASE()").Scan(&name); err != nil {
		t.Fatal(err)
	}
	cfg, err := mysql.ParseDSN(os.Getenv("AC_FEEDBACK_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	proxy := newFaultProxy(t, cfg.Addr)
	cfg.Addr, cfg.DBName, cfg.ParseTime = proxy.listener.Addr().String(), name, true
	st, err := archiveStore.OpenMariaDB(cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer st.(interface{ Close() error }).Close()
	tables := newEveryTable(t, db)
	calls := everyCallsOf(t)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	// Their result says for each row, or as a reason, what failed.
	reportsInside := map[string]bool{"UpdateMemoryTextRows": true, "PreviewSessionMigrationSourceCleanup": true, "PrepareSessionMigrationSourceCleanup": true}
	// The work is refused, and that it is stale is noted.
	notesRefusal := map[string]bool{"CompleteMemoryVectorOperation": true, "FailMemoryVectorOperation": true}
	// The revision it was made for is over after the first time.
	onlyOnce := map[string]bool{"UpdateReferenceWork": true}
	storeType := reflect.TypeOf(st)
	for i := range storeType.NumMethod() {
		name := storeType.Method(i).Name
		if name == "Close" {
			continue
		}
		method := reflect.ValueOf(st).Method(i)
		call := func(ctx context.Context, argument func(int, reflect.Type) reflect.Value) (err error) {
			defer func() {
				if panicked := recover(); panicked != nil {
					t.Errorf("%s: panic: %v", name, panicked)
				}
			}()
			var in []reflect.Value
			for i := range method.Type().NumIn() {
				if method.Type().In(i) == reflect.TypeFor[context.Context]() {
					in = append(in, reflect.ValueOf(ctx))
				} else {
					in = append(in, argument(i-1, method.Type().In(i)))
				}
			}
			do := method.Call
			if method.Type().IsVariadic() {
				do = method.CallSlice
			}
			if out := do(in); len(out) > 0 {
				err, _ = out[len(out)-1].Interface().(error)
			}
			return err
		}

		proxy.arm(0)
		_ = call(context.Background(), func(_ int, t reflect.Type) reflect.Value { return reflect.Zero(t) })
		if changed := tables.changed(); len(changed) > 0 && name != "ResetAll" {
			t.Errorf("%s without arguments changed %v", name, changed)
		}

		variants := calls[name]
		if variants == nil {
			variants = [][]any{nil}
		}
		for _, given := range variants {
			argument := func(i int, t reflect.Type) reflect.Value {
				if i < len(given) {
					return reflect.ValueOf(given[i])
				}
				return everyArgument(t, "")
			}
			statements := 0
			for failAt := 1; ; failAt++ {
				proxy.arm(failAt)
				err := call(context.Background(), argument)
				seen, failed := proxy.result()
				changed := tables.changed()
				if failed == "" {
					statements = len(seen)
					t.Logf("%s %.60v: statements=%d err=%v changed=%v", name, given, statements, err, changed)
					if err != nil && len(changed) > 0 && !notesRefusal[name] {
						t.Errorf("%s %.60v failed with %v but changed %v", name, given, err, changed)
					}
					break
				}
				failed = strings.Join(strings.Fields(failed), " ")
				if err == nil && !reportsInside[name] {
					t.Errorf("%s %.60v hides that statement %d failed: %.150s", name, given, failAt, failed)
				}
				if len(changed) > 0 {
					t.Errorf("%s %.60v kept %v when statement %d failed: %.150s", name, given, changed, failAt, failed)
				}
			}
			if statements == 0 {
				continue
			}
			proxy.arm(0)
			if err := call(canceled, argument); err == nil && !reportsInside[name] {
				t.Errorf("%s %.60v hides that it was canceled", name, given)
			}
			if changed := tables.changed(); len(changed) > 0 {
				t.Errorf("%s %.60v changed %v though canceled", name, given, changed)
			}
			if strings.HasPrefix(name, "Update") || strings.HasPrefix(name, "Set") || strings.HasPrefix(name, "Patch") {
				first := call(context.Background(), argument)
				if again := call(context.Background(), argument); first == nil && again != nil && !onlyOnce[name] {
					t.Errorf("%s %.60v works once, then: %v", name, given, again)
				}
				tables.changed()
			}
		}
	}
}
