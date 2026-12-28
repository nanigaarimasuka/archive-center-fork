package store

import (
	"context"
	"strings"
)

// referenceKnowerBatch is how many claims one query reads the knowers of.
const referenceKnowerBatch = 500

// fillReferenceClaimKnowers sets who knows each claim. Libraries hold
// thousands of claims and every prepared turn lists them, so the knowers are
// read for many claims at once rather than with a query for each.
func (m *mariadbStore) fillReferenceClaimKnowers(ctx context.Context, items []ReferenceClaim) error {
	knowers := map[string][]string{}
	for start := 0; start < len(items); start += referenceKnowerBatch {
		batch := items[start:min(start+referenceKnowerBatch, len(items))]
		args := make([]any, 0, len(batch))
		for _, item := range batch {
			args = append(args, strings.TrimSpace(item.ClaimID))
		}
		if err := m.readReferenceClaimKnowers(ctx, args, knowers); err != nil {
			return err
		}
	}
	for i := range items {
		items[i].KnowerEntityIDs = append([]string{}, knowers[strings.TrimSpace(items[i].ClaimID)]...)
	}
	return nil
}

func (m *mariadbStore) readReferenceClaimKnowers(ctx context.Context, claimIDs []any, knowers map[string][]string) error {
	rows, err := m.db.QueryContext(ctx, `
		SELECT claim_id, entity_id FROM reference_claim_knowers
		WHERE claim_id IN (?`+strings.Repeat(",?", len(claimIDs)-1)+`)
		ORDER BY claim_id, entity_id
	`, claimIDs...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var claimID, entityID string
		if err := rows.Scan(&claimID, &entityID); err != nil {
			return err
		}
		knowers[claimID] = append(knowers[claimID], entityID)
	}
	return rows.Err()
}
