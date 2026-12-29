package store

import (
	"context"
	"database/sql"

	"errors"

	"testing"
	"time"
)

func TestOpenAndCloseMariaDB(t *testing.T) {
	if got, err := OpenMariaDB(" "); got != nil || !errors.Is(err, ErrNotEnabled) {
		t.Errorf("without an address: %v, %v", got, err)
	}
	if got, err := OpenMariaDB("no address"); got != nil || err == nil {
		t.Errorf("a broken address: %v, %v", got, err)
	}
	given, err := OpenMariaDB("u@tcp(127.0.0.1:1)/d")
	if err != nil {
		t.Fatal(err)
	}
	opened := given.(*mariadbStore)
	if most := opened.db.Stats().MaxOpenConnections; most != 10 {
		t.Errorf("%d connections at most", most)
	}
	if err := opened.Close(); err != nil {
		t.Errorf("closing: %v", err)
	}
	if err := opened.Ping(context.Background()); err == nil {
		t.Error("answers after it was closed")
	}
	var none *mariadbStore
	for _, m := range []*mariadbStore{none, {}} {
		if err := m.Close(); err != nil {
			t.Errorf("closing nothing: %v", err)
		}
		if err := m.Ping(context.Background()); !errors.Is(err, ErrNotEnabled) {
			t.Errorf("asking nothing: %v", err)
		}
	}
	at := time.Unix(100, 0)
	if got := timeFromNull(sql.NullTime{Time: at}); !got.IsZero() {
		t.Errorf("no time became %v", got)
	}
	if got := timeFromNull(sql.NullTime{Time: at, Valid: true}); !got.Equal(at) {
		t.Errorf("the time became %v", got)
	}
}
