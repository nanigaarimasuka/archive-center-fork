package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// One INSERT of copied rows carries at most this many rows and bytes. The
// bytes stay well below MariaDB's default packet limit of 16 MB.
const (
	sessionMigrationCopyRows  = 200
	sessionMigrationCopyBytes = 4 << 20
)

// sessionMigrationCellScanner turns a database value into a cell without the
// extra copy that scanning into an `any` makes of each text. Used for one
// column of many rows, it keeps a single text for a run of equal values.
type sessionMigrationCellScanner struct{ cell sessionMigrationCell }

func (s *sessionMigrationCellScanner) Scan(value any) error {
	if text, ok := value.([]byte); ok && s.cell.Valid && string(text) == s.cell.Text {
		return nil
	}
	cell, err := sessionMigrationNormalizeDatabaseValue(value)
	s.cell = cell
	return err
}

// sessionMigrationPreparedRow is a source row and what its copy will hold.
type sessionMigrationPreparedRow struct {
	source, target sessionMigrationRow
	deferred       []sessionMigrationDeferredFK
}

// sessionMigrationCopiedFromDatabase reports whether a session copy may read a
// table's rows only when it copies them. Source revisions decide which other
// rows count, so they are read in full at the start.
func sessionMigrationCopiedFromDatabase(entry SessionMigrationManifestEntry) bool {
	return entry.Policy == SessionMigrationPolicyCopy && entry.Table != "memory_source_revisions"
}

// sessionMigrationKeysOnlyPlan reads the columns that the start of a copy looks
// at: keys, and what tells a starter turn or a missing projection receipt.
func sessionMigrationKeysOnlyPlan(entry SessionMigrationManifestEntry, plan SessionMigrationExecutionPlan) SessionMigrationExecutionPlan {
	wanted := append([]string{}, plan.PrimaryKey...)
	for _, generated := range plan.GeneratedKeys {
		wanted = append(wanted, generated.Column)
	}
	switch entry.Table {
	case "chat_logs":
		wanted = append(wanted, "turn_index", "role")
	case "memories":
		wanted = append(wanted, "turn_index", "evidence")
	}
	columns := []string{}
	for _, column := range plan.Columns {
		if slices.Contains(wanted, column) {
			columns = append(columns, column)
		}
	}
	plan.Columns = columns
	return plan
}

// sessionMigrationTableCopy copies the rows of one table in order. It gathers
// prepared rows and sends them as one INSERT, then hands each finished row to
// copied, in the order it got them.
type sessionMigrationTableCopy struct {
	tx              *sql.Tx
	migrationID     int64
	entry           SessionMigrationManifestEntry
	plan            SessionMigrationExecutionPlan
	targetSessionID string
	maps            *sessionMigrationKeyMaps
	copied          func(sessionMigrationPreparedRow) error

	waiting      []sessionMigrationPreparedRow
	waitingBytes int
}

func (c *sessionMigrationTableCopy) add(ctx context.Context, source sessionMigrationRow) error {
	// A body-tracking value may name earlier rows of its own table by id, and
	// those ids are known only once the rows are in.
	if source.Values["status_key"].Text == "body_tracking" {
		if err := c.flush(ctx); err != nil {
			return err
		}
	}
	row, err := sessionMigrationPrepareRow(c.entry, c.plan, source, c.targetSessionID, c.maps)
	if err != nil {
		return err
	}
	c.waiting = append(c.waiting, row)
	for _, cell := range row.target.Values {
		c.waitingBytes += len(cell.Text)
	}
	if len(c.waiting) < sessionMigrationCopyRows && c.waitingBytes < sessionMigrationCopyBytes {
		return nil
	}
	return c.flush(ctx)
}

func (c *sessionMigrationTableCopy) flush(ctx context.Context) error {
	rows := c.waiting
	c.waiting, c.waitingBytes = nil, 0
	if len(rows) == 0 {
		return nil
	}
	if err := sessionMigrationInsertPreparedRows(ctx, c.tx, c.migrationID, c.entry, c.plan, rows, c.maps); err != nil {
		return err
	}
	for _, row := range rows {
		if err := c.copied(row); err != nil {
			return err
		}
	}
	return nil
}

// sessionMigrationInsertStatement builds one INSERT for all rows.
func sessionMigrationInsertStatement(plan SessionMigrationExecutionPlan, rows []sessionMigrationPreparedRow) (string, []any) {
	names := []string{}
	columns := []string{}
	for _, column := range plan.Columns {
		if column == plan.PrimaryKey[0] && plan.PrimaryKeyMode == SessionMigrationKeyAutoIncrement ||
			sessionMigrationPlanDatabaseGenerated(plan, column) {
			continue
		}
		columns = append(columns, column)
		names = append(names, sessionMigrationQuoteIdentifier(column))
	}
	args := make([]any, 0, len(columns)*len(rows))
	for _, row := range rows {
		for _, column := range columns {
			if value := row.target.Values[column]; value.Valid {
				args = append(args, value.Text)
			} else {
				args = append(args, nil)
			}
		}
	}
	placeholders := "(" + strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",") + ")"
	return "INSERT INTO " + sessionMigrationQuoteIdentifier(plan.Table) + " (" + strings.Join(names, ",") + ") VALUES " +
		placeholders + strings.Repeat(","+placeholders, len(rows)-1), args
}

// sessionMigrationReadyForParity returns the hash of a table's source rows and
// shrinks the rows to the columns that the parity check still looks at. The
// other columns hold nearly all of the text, and a copy used to keep them in
// memory for every table until its end.
func sessionMigrationReadyForParity(entry SessionMigrationManifestEntry, plan SessionMigrationExecutionPlan, rows []sessionMigrationRow, sessionID string) string {
	hash := sessionMigrationCanonicalRowsHash(entry, plan, rows, sessionID, false, nil)
	needed := append([]string{}, plan.PrimaryKey...)
	for _, fk := range plan.ForeignKeys {
		needed = append(needed, fk.Column)
	}
	for _, semantic := range plan.SemanticReferences {
		needed = append(needed, semantic.Column, "status_key")
		if semantic.TypeColumn != "" {
			needed = append(needed, semantic.TypeColumn)
		}
	}
	for index, row := range rows {
		values := make(map[string]sessionMigrationCell, len(needed))
		for _, column := range needed {
			if cell, ok := row.Values[column]; ok {
				values[column] = cell
			}
		}
		rows[index].Values = values
	}
	return hash
}

// sessionMigrationCanonicalRowsHash hashes the rows' canonical texts in sorted
// order. Every text starts with the first column, a key that nearly always
// differs, so sorting by that column alone gives the same order without
// holding the text of a whole table in memory.
func sessionMigrationCanonicalRowsHash(
	entry SessionMigrationManifestEntry,
	plan SessionMigrationExecutionPlan,
	rows []sessionMigrationRow,
	sessionID string,
	target bool,
	keyMaps *sessionMigrationKeyMaps,
) string {
	first := plan
	first.Columns = plan.Columns[:min(1, len(plan.Columns))]
	starts := make([]string, len(rows))
	order := make([]int, len(rows))
	var text bytes.Buffer
	for index, row := range rows {
		text.Reset()
		sessionMigrationWriteCanonicalRow(&text, entry, first, row, target, keyMaps)
		starts[index], order[index] = text.String(), index
	}
	sort.Slice(order, func(i, j int) bool { return starts[order[i]] < starts[order[j]] })

	hash := sha256.New()
	add := func(encoded []byte) {
		hash.Write(encoded)
		hash.Write([]byte{0})
	}
	for from := 0; from < len(order); {
		to := from + 1
		for to < len(order) && starts[order[to]] == starts[order[from]] {
			to++
		}
		if to == from+1 {
			text.Reset()
			sessionMigrationWriteCanonicalRow(&text, entry, plan, rows[order[from]], target, keyMaps)
			add(text.Bytes())
		} else { // rows that share the first column sort by the rest
			encoded := make([]string, 0, to-from)
			for _, index := range order[from:to] {
				text.Reset()
				sessionMigrationWriteCanonicalRow(&text, entry, plan, rows[index], target, keyMaps)
				encoded = append(encoded, text.String())
			}
			sort.Strings(encoded)
			for _, row := range encoded {
				add([]byte(row))
			}
		}
		from = to
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

// SessionMigrationSourceKeyLister tells which row of the source session each
// expected vector of a copy stands for, by document id.
type SessionMigrationSourceKeyLister interface {
	ListSessionMigrationSourceKeys(ctx context.Context, migrationID int64) (map[string]string, error)
}

func (m *mariadbStore) ListSessionMigrationSourceKeys(ctx context.Context, migrationID int64) (map[string]string, error) {
	if err := m.ensureDB(); err != nil {
		return nil, err
	}
	rows, err := m.db.QueryContext(ctx, `
		SELECT document_id, source_row_id FROM session_migration_vector_expected_ids WHERE migration_id = ?
	`, migrationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := map[string]string{}
	for rows.Next() {
		var documentID, sourceKey string
		if err := rows.Scan(&documentID, &sourceKey); err != nil {
			return nil, err
		}
		keys[documentID] = sourceKey
	}
	return keys, rows.Err()
}

// sessionMigrationKeyJoin finds a copied row by its recorded key through the
// index of column. The recorded keys are texts, and comparing a number as text
// reads the whole table for every row.
func sessionMigrationKeyJoin(column string) string {
	if column == "id" {
		return "t.`id` = CAST(arm.target_key AS UNSIGNED)"
	}
	return "t." + sessionMigrationQuoteIdentifier(column) + " = arm.target_key"
}
