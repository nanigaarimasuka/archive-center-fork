package store

import (
	"context"
	"database/sql"
)

// inTransaction keeps what do wrote only if it returns no error.
func (m *mariadbStore) inTransaction(ctx context.Context, do func(tx *sql.Tx) error) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // Does nothing after the commit.
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// rowQueryer is a database or a transaction on it.
type rowQueryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// finishRows ends the reading of rows. An error means that the connection was
// lost and that there may be more rows than were read; Close alone does not say
// so.
func finishRows(rows *sql.Rows) error {
	err := rows.Err()
	if closed := rows.Close(); err == nil {
		err = closed
	}
	return err
}
