package store

import (
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestInlineArgumentsKeepTheRestOfTheDSN(t *testing.T) {
	config, err := mysql.ParseDSN(mariaDBWithInlineArguments("user:p@ss/w:rd@tcp(127.0.0.1:3307)/archive_center?parseTime=true&charset=utf8mb4&loc=UTC"))
	if err != nil {
		t.Fatal(err)
	}
	if !config.InterpolateParams || config.MaxAllowedPacket != 0 {
		t.Errorf("inline arguments are off: %+v", config)
	}
	if config.User != "user" || config.Passwd != "p@ss/w:rd" || config.Addr != "127.0.0.1:3307" || config.DBName != "archive_center" || !config.ParseTime {
		t.Error("the connection changed")
	}
	for _, dsn := range []string{"user@tcp(h)/d?interpolateParams=false", "not a dsn"} {
		if got := mariaDBWithInlineArguments(dsn); got != dsn {
			t.Errorf("%q became %q", dsn, got)
		}
	}
}
