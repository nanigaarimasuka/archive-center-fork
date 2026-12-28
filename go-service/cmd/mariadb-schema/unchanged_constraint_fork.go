package main

import (
	"context"
	"regexp"
	"strings"
	"unicode"
)

// The migrations drop and re-add the constraints of precise_memory_units so
// that an old database gets the current definition. Every ADD rewrites the
// table, and they run at each start: 16 rewrites, about a minute of a restart
// with 45,000 units. A pair whose constraint already has that definition is
// skipped, and still counted as run.
var (
	dropConstraintPattern = regexp.MustCompile(`(?is)^ALTER\s+TABLE\s+(\w+)\s+DROP\s+(?:FOREIGN\s+KEY|CONSTRAINT)\s+IF\s+EXISTS\s+(\w+)$`)
	addConstraintPattern  = regexp.MustCompile(`(?is)^ALTER\s+TABLE\s+(\w+)\s+ADD\s+(CONSTRAINT\s+(\w+)\s.+)$`)
)

// constraintPairIsCurrent reports whether statements[i] and the one after it
// drop a constraint and add it back exactly as the database has it now. When
// the database cannot tell, the answer is no and both statements run.
func constraintPairIsCurrent(ctx context.Context, db sqlExecer, statements []string, i int) bool {
	if i+1 >= len(statements) {
		return false
	}
	drop := dropConstraintPattern.FindStringSubmatch(strings.TrimSpace(statements[i]))
	add := addConstraintPattern.FindStringSubmatch(strings.TrimSpace(statements[i+1]))
	if drop == nil || add == nil || drop[1] != add[1] || drop[2] != add[3] {
		return false
	}
	var table, definition string
	if err := db.QueryRowContext(ctx, "SHOW CREATE TABLE "+drop[1]).Scan(&table, &definition); err != nil {
		return false
	}
	want := normalizeConstraint(add[2])
	for _, line := range strings.Split(definition, "\n") {
		if normalizeConstraint(strings.TrimSuffix(strings.TrimSpace(line), ",")) == want {
			return true
		}
	}
	return false
}

// normalizeConstraint drops the differences between a constraint as written in
// a migration and as the database prints it: spaces, backquotes and the case
// of keywords. Quoted values stay as they are.
func normalizeConstraint(definition string) string {
	var out strings.Builder
	quoted := false
	for _, r := range definition {
		switch {
		case r == '\'':
			quoted = !quoted
			out.WriteRune(r)
		case quoted:
			out.WriteRune(r)
		case r == '`' || unicode.IsSpace(r):
		default:
			out.WriteRune(unicode.ToLower(r))
		}
	}
	return out.String()
}
