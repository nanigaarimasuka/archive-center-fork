package store

import (
	"context"
	"strings"
)

// UnsourcedStatusEventLister lists the change events of a status that do not
// name the source revision they came from, as older versions wrote them.
type UnsourcedStatusEventLister interface {
	ListUnsourcedStatusChangeEvents(ctx context.Context, chatSessionID, statusKey string) ([]StatusChangeEvent, error)
}

// ListUnsourcedStatusChangeEvents returns, in ListStatusChangeEvents's order,
// the events without a revision. Usually there are none, among thousands of
// events that each hold a state. Evidence that cannot be read counts as
// without one.
func (m *mariadbStore) ListUnsourcedStatusChangeEvents(ctx context.Context, chatSessionID, statusKey string) ([]StatusChangeEvent, error) {
	return m.queryStatusChangeEvents(ctx, ` AND status_key = ?
		AND COALESCE(TRIM(JSON_VALUE(evidence_json, '$.source_revision')), '') = ''
		ORDER BY created_at DESC, id DESC`, chatSessionID, strings.TrimSpace(statusKey))
}
