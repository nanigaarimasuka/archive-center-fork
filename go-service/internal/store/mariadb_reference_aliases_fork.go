package store

import (
	"context"
	"strings"
)

// ReferenceWorkAliasReader reads the aliases of every entity of a work in one
// query. Each entity's aliases keep the order of ListReferenceEntityAliases.
type ReferenceWorkAliasReader interface {
	ListReferenceWorkEntityAliases(ctx context.Context, workID, continuityID string) (map[string][]ReferenceEntityAlias, error)
}

func (m *mariadbStore) ListReferenceWorkEntityAliases(ctx context.Context, workID, continuityID string) (map[string][]ReferenceEntityAlias, error) {
	if referenceRequired(workID, continuityID) != nil {
		return nil, ErrInvalidReference
	}
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	// The join picks aliases by their entity, as the one-by-one read does.
	rows, err := m.db.QueryContext(ctx, `
		SELECT alias.alias_id, alias.work_id, alias.continuity_id, alias.entity_id, alias.alias_text,
		       alias.normalized_alias, alias.language_code, alias.created_at
		FROM reference_entities entity
		JOIN reference_entity_aliases alias ON alias.entity_id = entity.entity_id
		WHERE entity.work_id = ? AND entity.continuity_id = ?
		ORDER BY alias.entity_id, alias.alias_text, alias.alias_id
	`, strings.TrimSpace(workID), strings.TrimSpace(continuityID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := map[string][]ReferenceEntityAlias{}
	for rows.Next() {
		var item ReferenceEntityAlias
		if err := rows.Scan(&item.AliasID, &item.WorkID, &item.ContinuityID, &item.EntityID,
			&item.AliasText, &item.NormalizedAlias, &item.LanguageCode, &item.CreatedAt); err != nil {
			return nil, err
		}
		items[item.EntityID] = append(items[item.EntityID], item)
	}
	return items, rows.Err()
}
