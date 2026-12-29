package store

import (
	"context"
	"database/sql"
	"errors"
)

// foundWhenUnchanged tells an UPDATE that found nothing from one that found the
// row with these values in it already: MariaDB counts 0 rows for both.
func (m *mariadbStore) foundWhenUnchanged(ctx context.Context, updated sql.Result, exists string, args ...any) error {
	if changed, err := updated.RowsAffected(); err != nil || changed > 0 {
		return err
	}
	var found int
	err := m.db.QueryRowContext(ctx, exists, args...).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
