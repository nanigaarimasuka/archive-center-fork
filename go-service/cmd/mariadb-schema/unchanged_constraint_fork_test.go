package main

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestApplyStatementsSkipsOnlyConstraintsThatAreCurrent(t *testing.T) {
	const drop = "ALTER TABLE units DROP CONSTRAINT IF EXISTS chk_kind"
	const add = "ALTER TABLE units\n    ADD CONSTRAINT chk_kind CHECK (kind IN ('event', 'State'))"
	table := func(check string) *sqlmock.Rows {
		return sqlmock.NewRows([]string{"Table", "Create Table"}).AddRow("units",
			"CREATE TABLE `units` (\n  `kind` varchar(80) NOT NULL,\n  CONSTRAINT `fk_kind` FOREIGN KEY (`kind`) REFERENCES `kinds` (`id`),\n  "+check+"\n) ENGINE=InnoDB")
	}
	for name, tc := range map[string]struct {
		check   string
		skipped int
	}{
		"current":         {"CONSTRAINT `chk_kind` CHECK (`kind` in ('event','State'))", 2},
		"older values":    {"CONSTRAINT `chk_kind` CHECK (`kind` in ('event'))", 0},
		"other case":      {"CONSTRAINT `chk_kind` CHECK (`kind` in ('event','state'))", 0},
		"other name only": {"CONSTRAINT `chk_old` CHECK (`kind` in ('event','State'))", 0},
	} {
		t.Run(name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			mock.ExpectQuery("SHOW CREATE TABLE units").WillReturnRows(table(tc.check))
			if tc.skipped == 0 {
				mock.ExpectExec("DROP CONSTRAINT").WillReturnResult(sqlmock.NewResult(0, 0))
				mock.ExpectExec("ADD CONSTRAINT").WillReturnResult(sqlmock.NewResult(0, 0))
			}
			mock.ExpectExec("SET NAMES").WillReturnResult(sqlmock.NewResult(0, 0))
			report := newReport("schema.sql", true)
			if err := applyStatements(context.Background(), db, []string{drop, add, "SET NAMES utf8mb4"}, report); err != nil {
				t.Fatal(err)
			}
			if report.StatementsRun != 3 || report.StatementsUnchanged != tc.skipped {
				t.Fatalf("run %d, unchanged %d", report.StatementsRun, report.StatementsUnchanged)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConstraintPairsOfTheMigrationsAreRecognized(t *testing.T) {
	files, _, err := loadMigrationStatements("../../../migrations")
	if err != nil {
		t.Fatal(err)
	}
	pairs := 0
	for _, statements := range [][]string{files, compatibilityMigrationStatements()} {
		for i := 0; i+1 < len(statements); i++ {
			drop, add := dropConstraintPattern.FindStringSubmatch(statements[i]), addConstraintPattern.FindStringSubmatch(statements[i+1])
			if drop != nil && add != nil && drop[2] == add[3] {
				pairs++
			}
		}
	}
	if pairs != 16 {
		t.Fatalf("recognized pairs = %d, want 16", pairs)
	}
}
