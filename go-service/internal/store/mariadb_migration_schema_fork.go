package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// sessionMigrationTableSchema is how a table looks in the database.
type sessionMigrationTableSchema struct {
	Columns    []string
	Generated  []string
	PrimaryKey []string
	// Indexed has the columns that an index begins with.
	Indexed map[string]bool
}

// readSessionMigrationSchemasTx asks for all tables of the database at once:
// asking for each table took three statements a table.
func readSessionMigrationSchemasTx(ctx context.Context, tx *sql.Tx) (map[string]*sessionMigrationTableSchema, error) {
	schemas := map[string]*sessionMigrationTableSchema{}
	read := func(what, query string, note func(schema *sessionMigrationTableSchema, column string, generated bool)) error {
		rows, err := tx.QueryContext(ctx, query)
		if err != nil {
			return fmt.Errorf("session migration %s: %w", what, err)
		}
		defer rows.Close()
		for rows.Next() {
			var table, column string
			var generated bool
			if err := rows.Scan(&table, &column, &generated); err != nil {
				return fmt.Errorf("session migration %s: %w", what, err)
			}
			if schemas[table] == nil {
				schemas[table] = &sessionMigrationTableSchema{Indexed: map[string]bool{}}
			}
			note(schemas[table], column, generated)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("session migration %s: %w", what, err)
		}
		return nil
	}
	if err := read("schema validation", `
		SELECT TABLE_NAME, COLUMN_NAME, EXTRA LIKE '%GENERATED%' OR TRIM(COALESCE(GENERATION_EXPRESSION, '')) <> ''
		FROM INFORMATION_SCHEMA.COLUMNS
		WHERE TABLE_SCHEMA = DATABASE()
		ORDER BY TABLE_NAME, ORDINAL_POSITION
	`, func(schema *sessionMigrationTableSchema, column string, generated bool) {
		schema.Columns = append(schema.Columns, column)
		if generated {
			schema.Generated = append(schema.Generated, column)
		}
	}); err != nil {
		return nil, err
	}
	if err := read("primary-key validation", `
		SELECT TABLE_NAME, COLUMN_NAME, FALSE
		FROM INFORMATION_SCHEMA.STATISTICS
		WHERE TABLE_SCHEMA = DATABASE() AND INDEX_NAME = 'PRIMARY'
		ORDER BY TABLE_NAME, SEQ_IN_INDEX
	`, func(schema *sessionMigrationTableSchema, column string, _ bool) {
		schema.PrimaryKey = append(schema.PrimaryKey, column)
	}); err != nil {
		return nil, err
	}
	if err := read("range-index validation", `
		SELECT DISTINCT TABLE_NAME, COLUMN_NAME, FALSE
		FROM INFORMATION_SCHEMA.STATISTICS
		WHERE TABLE_SCHEMA = DATABASE() AND SEQ_IN_INDEX = 1
	`, func(schema *sessionMigrationTableSchema, column string, _ bool) {
		schema.Indexed[column] = true
	}); err != nil {
		return nil, err
	}
	return schemas, nil
}

// sessionMigrationValidateSchema refuses a table that is not the one the plan
// was written for: a column the plan does not know would be lost.
func sessionMigrationValidateSchema(schemas map[string]*sessionMigrationTableSchema, plan SessionMigrationExecutionPlan) error {
	actual := schemas[plan.Table]
	if actual == nil {
		actual = &sessionMigrationTableSchema{}
	}
	if missing, extra, duplicates := sessionMigrationColumnSetDiff(actual.Columns, plan.Columns); len(missing) > 0 || len(extra) > 0 || len(duplicates) > 0 {
		return fmt.Errorf("session migration schema mismatch for %s: actual=%q manifest=%q missing=%q extra=%q duplicates=%q",
			plan.Table, strings.Join(actual.Columns, ","), strings.Join(plan.Columns, ","),
			strings.Join(missing, ","), strings.Join(extra, ","), strings.Join(duplicates, ","))
	}
	if missing, extra, duplicates := sessionMigrationColumnSetDiff(actual.Generated, plan.DatabaseGenerated); len(missing) > 0 || len(extra) > 0 || len(duplicates) > 0 {
		return fmt.Errorf("session migration generated-column mismatch for %s: actual=%q manifest=%q missing=%q extra=%q duplicates=%q",
			plan.Table, strings.Join(actual.Generated, ","), strings.Join(plan.DatabaseGenerated, ","),
			strings.Join(missing, ","), strings.Join(extra, ","), strings.Join(duplicates, ","))
	}
	if primary, want := strings.Join(actual.PrimaryKey, ","), strings.Join(plan.PrimaryKey, ","); primary != want {
		return fmt.Errorf("session migration primary-key mismatch for %s: actual=%q manifest=%q", plan.Table, primary, want)
	}
	if entry, ok := sessionMigrationManifestEntryByTable(plan.Table); ok && entry.Direct && !actual.Indexed[entry.SessionColumn] {
		return fmt.Errorf("session migration range-lock index missing for %s.%s", plan.Table, entry.SessionColumn)
	}
	return nil
}
