package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"strconv"
)

// memoryVectorKeyAfterReversal gives an upsert or a delete a new operation
// key when the opposite operation on its document came after the outbox row
// that already holds its key. Precise memory keys do not change with content,
// so a unit retired (its vector deleted), desired again (upserted) and
// retired once more would otherwise find its old, completed row and never
// change the vector: the upsert would leave it deleted, the delete would
// fail as superseded by the upsert. The new key is derived from the latest
// such opposite operation, so replaying the same state finds the same row.
// It returns "" when none came after existingID.
func memoryVectorKeyAfterReversal(ctx context.Context, exec memoryDerivationSQLExecutor, item *MemoryVectorOutboxItem, existingID int64) (string, error) {
	if item == nil {
		return "", nil
	}
	var opposite, tag string
	switch item.Operation {
	case "upsert":
		opposite, tag = "delete", "|after-delete|"
	case "delete":
		opposite, tag = "upsert", "|after-upsert|"
	default:
		return "", nil
	}
	var reversalID sql.NullInt64
	if err := exec.QueryRowContext(ctx, `
		SELECT MAX(id)
		FROM memory_vector_outbox
		WHERE chat_session_id = ? AND document_id = ? AND operation = ? AND id > ?
	`, item.ChatSessionID, item.DocumentID, opposite, existingID).Scan(&reversalID); err != nil {
		return "", err
	}
	if !reversalID.Valid {
		return "", nil
	}
	sum := sha256.Sum256([]byte(item.OperationKey + tag + strconv.FormatInt(reversalID.Int64, 10)))
	return hex.EncodeToString(sum[:]), nil
}
