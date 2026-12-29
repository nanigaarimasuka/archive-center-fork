package main

import (
	"context"
	"strings"
	"testing"
	"time"

	archiveStore "github.com/risulongmemory/archive-center-go/internal/store"
)

// Saving what is there already changes nothing and is no error.
func TestSavingTheSameAgainMariaDB(t *testing.T) {
	db, st := feedback43Database(t)
	ctx := context.Background()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	count := func(where string) (n int) {
		t.Helper()
		if err := db.QueryRow("SELECT COUNT(*) FROM " + where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	threads := st.(interface {
		SavePendingThread(context.Context, *archiveStore.PendingThread) error
	})
	thread := archiveStore.PendingThread{ChatSessionID: "s", ThreadKey: "k", Description: "d", Status: "open", SourceTurn: 1, Priority: 5, UpdatedAt: at}
	must(threads.SavePendingThread(ctx, &thread))
	must(threads.SavePendingThread(ctx, &thread))
	thread.Status, thread.ResolvedTurn = "resolved", 2
	must(threads.SavePendingThread(ctx, &thread))
	must(threads.SavePendingThread(ctx, &thread))
	if n := count("pending_threads WHERE status = 'resolved'"); n != 1 || count("pending_threads") != 1 {
		t.Fatalf("resolved=%d all=%d", n, count("pending_threads"))
	}
	// After it was resolved the same promise can be made again.
	thread.Status, thread.ResolvedTurn = "open", 0
	must(threads.SavePendingThread(ctx, &thread))
	if n := count("pending_threads WHERE status = 'open'"); n != 1 || count("pending_threads") != 2 {
		t.Fatalf("open=%d all=%d", n, count("pending_threads"))
	}

	log := func(content string) *archiveStore.ChatLog {
		return &archiveStore.ChatLog{ChatSessionID: "s", TurnIndex: 1, Role: " User ", Content: content, CreatedAt: at}
	}
	first, again := log("hello"), log("hello")
	must(st.SaveChatLog(ctx, first))
	must(st.SaveChatLog(ctx, again))
	if first.ID <= 0 || again.ID != first.ID || first.Role != "user" || count("chat_logs WHERE role = 'user' AND content = 'hello'") != 1 {
		t.Fatalf("first=%+v again=%+v", first, again)
	}
	if err := st.SaveChatLog(ctx, log("other")); err == nil || !strings.Contains(err.Error(), "conflict") || count("chat_logs WHERE content = 'hello'") != 1 {
		t.Fatalf("another text for the same turn: %v", err)
	}
}
