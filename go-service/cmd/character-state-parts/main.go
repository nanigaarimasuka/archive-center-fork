// character-state-parts rewrites the stored states of characters so that they
// share what they repeat (see internal/store/character_state_parts_fork.go).
//
// New states are stored that way by themselves; this is for the ones saved
// before. With -full it writes everything out again, which a version of the
// backend that does not know the parts needs. Stop the backend for that.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func main() {
	full := flag.Bool("full", false, "Write the states out in full instead.")
	execute := flag.Bool("execute", false, "Actually change the database in AC_MARIADB_DSN.")
	flag.Parse()
	if !*execute {
		fmt.Println("nothing done: pass -execute to change the database in AC_MARIADB_DSN")
		return
	}
	rewritten, err := rewrite(context.Background(), os.Getenv("AC_MARIADB_DSN"), !*full)
	fmt.Printf("%d states rewritten\n", rewritten)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func rewrite(ctx context.Context, dsn string, withParts bool) (int, error) {
	opened, err := store.OpenMariaDB(dsn)
	if err != nil {
		return 0, err
	}
	states, ok := opened.(store.CharacterStatePartsMaintainer)
	if !ok {
		return 0, fmt.Errorf("the store %T has no character state parts", opened)
	}
	total := 0
	for last := int64(0); ; {
		next, rewritten, err := states.RewriteCharacterStates(ctx, last, 100, withParts)
		total += rewritten
		if err != nil || next == 0 {
			return total, err
		}
		last = next
	}
}
