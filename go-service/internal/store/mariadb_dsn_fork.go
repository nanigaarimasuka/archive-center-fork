package store

import (
	"strings"

	"github.com/go-sql-driver/mysql"
)

// mariaDBWithInlineArguments makes the driver put a query's arguments into
// its text. By default each query with arguments is prepared, executed and
// closed, which takes two round trips instead of one; saving or replaying a
// turn sends hundreds of small queries. The driver escapes the arguments, and
// still prepares a query that would be longer than the server accepts, which
// is why it asks the server for that limit.
//
// A DSN that names interpolateParams itself is left alone.
func mariaDBWithInlineArguments(dsn string) string {
	if strings.Contains(dsn, "interpolateParams=") {
		return dsn
	}
	config, err := mysql.ParseDSN(dsn)
	if err != nil {
		return dsn // sql.Open reports it
	}
	config.InterpolateParams = true
	if !strings.Contains(dsn, "maxAllowedPacket=") {
		config.MaxAllowedPacket = 0
	}
	return config.FormatDSN()
}
