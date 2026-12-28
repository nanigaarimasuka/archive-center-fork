package httpapi

import (
	"context"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// loadPageRows replaces the rows of a page that were listed without their
// text by the full rows, in the same order. list is the function that listed
// them. A row deleted in between is left out.
func loadPageRows[T any](ctx context.Context, page []T, id func(T) int64, list func(context.Context) ([]T, error)) ([]T, error) {
	if len(page) == 0 {
		return page, nil
	}
	ids := make([]int64, len(page))
	for i, row := range page {
		ids[i] = id(row)
	}
	rows, err := list(store.WithRowIDs(ctx, ids))
	if err != nil {
		return nil, err
	}
	full := make(map[int64]T, len(rows))
	for _, row := range rows {
		full[id(row)] = row
	}
	out := make([]T, 0, len(page))
	for _, id := range ids {
		if row, ok := full[id]; ok {
			out = append(out, row)
		}
	}
	return out, nil
}
