package compare

import (
	"time"
)

// Report holds the aggregate results of a parity run.
type Report struct {
	Timestamp   time.Time
	PythonBase  string
	GoBase      string
	Results     []Result
	SkipReasons map[string]string
}
