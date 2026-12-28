package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestRowSelectionBuildsTheQuery(t *testing.T) {
	ctx := context.Background()
	if got := rowSelectionFromContext(ctx).columns(memoryColumns, memoryLongColumns...); got != memoryColumns {
		t.Fatalf("a plain list changed: %s", got)
	}
	names := func(list string) map[string]int {
		counts := map[string]int{}
		for _, name := range strings.Split(list, ",") {
			counts[strings.TrimSpace(name)]++
		}
		return counts
	}
	all := names(memoryColumns)
	outline := names(rowSelectionFromContext(WithRowOutline(ctx)).columns(memoryColumns, memoryLongColumns...))
	if outline["''"] != 3 || outline["summary_json"] != 0 || outline["embedding_model"] != 1 {
		t.Fatalf("outline = %v", outline)
	}
	for columns, long := range map[string][]string{kgTripleColumns: kgTripleLongColumns, episodeColumns: episodeLongColumns} {
		left := names(rowSelectionFromContext(WithRowOutline(ctx)).columns(columns, long...))
		if left["''"] != len(long) || left["id"] != 1 || left["created_at"] != 1 {
			t.Fatalf("outline of %q = %v", columns, left)
		}
	}
	slim := names(rowSelectionFromContext(WithoutEmbeddings(ctx)).columns(memoryColumns, memoryLongColumns...))
	if slim["''"] != 1 || slim["embedding"] != 0 || slim["summary_json"] != 1 || len(slim) != len(all) {
		t.Fatalf("without embeddings = %v", slim)
	}
	marked := rowSelectionFromContext(WithEmbeddingMark(ctx)).columns(memoryColumns, memoryLongColumns...)
	if want := strings.Replace(memoryColumns, " embedding,", " LEFT(LTRIM(embedding), 1),", 1); marked != want {
		t.Fatalf("marked columns = %q", marked)
	}
	where, args := rowSelectionFromContext(WithRowIDs(ctx, []int64{7, 9})).where([]any{"s"})
	if where != " AND id IN (?,?)" || len(args) != 3 || args[2] != int64(9) {
		t.Fatalf("where = %q args = %v", where, args)
	}
	if where, _ := rowSelectionFromContext(WithRowIDs(ctx, []int64{})).where(nil); where != " AND FALSE" {
		t.Fatalf("no ids must match no row: %q", where)
	}
	where, args = rowSelectionFromContext(WithAuditTarget(ctx, "turn", 5)).where([]any{"s"})
	if where != " AND target_type = ? AND target_id = ?" || len(args) != 3 || args[1] != "turn" || args[2] != int64(5) {
		t.Fatalf("where = %q args = %v", where, args)
	}
	column, args := rowSelectionFromContext(WithAuditDetailsOf(ctx, "review", "trace")).auditDetailsColumn()
	if column != "IF(event_type IN (?, ?), details_json, '')" || len(args) != 2 || args[1] != "trace" {
		t.Fatalf("details = %q args = %v", column, args)
	}
	if column, _ := rowSelectionFromContext(WithRowOutline(ctx)).auditDetailsColumn(); column != "''" {
		t.Fatalf("an outline reads no details: %q", column)
	}
	if column, _ := rowSelectionFromContext(ctx).auditDetailsColumn(); column != "details_json" {
		t.Fatalf("a plain list changed: %q", column)
	}
	if where, args := rowSelectionFromContext(WithoutAssistantReplies(ctx)).where([]any{"s"}); where != " AND role <> 'assistant'" || len(args) != 1 {
		t.Fatalf("where = %q args = %v", where, args)
	}
}

func TestDeleteCoalescingSkipsAFinishedQueue(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(`SELECT MIN\(id\)`).WithArgs("session").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(nil))
	count, err := (&mariadbStore{db: db}).CoalesceInactiveMemoryVectorDeleteOperations(context.Background(), "session", time.Now())
	if err != nil || count != 0 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
