package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Replaying the stored result of many turns looks up and saves the same names
// again for each of them. This file lets such a replay remember the names it
// looked up and save the names of one turn in one transaction.

// identityNameMemory is how long a replay trusts a name it looked up. Its own
// writes are noticed at once; this bounds what a turn saved or deleted next
// to it can leave outdated.
const identityNameMemory = 5 * time.Second

// EntityIdentityReplayer is implemented by stores that can make a replay's
// name lookups and writes cheaper.
type EntityIdentityReplayer interface {
	// WithIdentityReplay returns the context for replaying several turns, one
	// after another.
	WithIdentityReplay(ctx context.Context) context.Context
	// SaveTurnIdentities runs save with a context whose name lookups and
	// writes share one transaction. If a write or the commit fails, nothing is
	// kept and the error is returned.
	SaveTurnIdentities(ctx context.Context, save func(ctx context.Context)) error
}

type identityReplayContextKey struct{}

// identityReplay is used by one goroutine at a time.
type identityReplay struct {
	names map[string]rememberedName
	// tx is the transaction of the turn being saved, writeErr its first
	// failed write.
	tx       *sql.Tx
	writeErr error
	// checked is the source revision tx found active and locked.
	checked string
}

type rememberedName struct {
	identity ResolvedEntityIdentity
	err      error
	readAt   time.Time
}

func identityReplayFrom(ctx context.Context) *identityReplay {
	replay, _ := ctx.Value(identityReplayContextKey{}).(*identityReplay)
	return replay
}

func (m *mariadbStore) WithIdentityReplay(ctx context.Context) context.Context {
	return context.WithValue(ctx, identityReplayContextKey{}, &identityReplay{names: map[string]rememberedName{}})
}

func (m *mariadbStore) SaveTurnIdentities(ctx context.Context, save func(ctx context.Context)) error {
	if save == nil {
		return ErrInvalidRecord
	}
	replay := identityReplayFrom(ctx)
	if replay == nil || replay.tx != nil {
		save(ctx)
		return nil
	}
	if err := m.ensureDB(); err != nil {
		return err
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	replay.tx, replay.writeErr, replay.checked = tx, nil, ""
	defer func() {
		replay.tx = nil
		_ = tx.Rollback()
	}()
	save(ctx)
	if err = replay.writeErr; err == nil {
		err = tx.Commit()
	}
	if err != nil {
		// Names of rows that were not kept may have been remembered.
		clear(replay.names)
	}
	return err
}

// identityQuerier runs the queries of a name lookup.
type identityQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// identityReader reads names inside the turn's transaction, if ctx has one, so
// that a lookup sees the names the turn has just saved.
func (m *mariadbStore) identityReader(ctx context.Context) identityQuerier {
	if replay := identityReplayFrom(ctx); replay != nil && replay.tx != nil {
		return replay.tx
	}
	return m.db
}

// rememberName answers a name lookup from what the replay under ctx has read,
// or by calling read.
func rememberName(ctx context.Context, key string, read func() (ResolvedEntityIdentity, error)) (ResolvedEntityIdentity, error) {
	replay := identityReplayFrom(ctx)
	if replay == nil {
		return read()
	}
	if known, ok := replay.names[key]; ok && time.Since(known.readAt) < identityNameMemory {
		return known.identity, known.err
	}
	readAt := time.Now()
	identity, err := read()
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrReviewedEntityIdentityAmbiguous) {
		replay.names[key] = rememberedName{identity, err, readAt}
	}
	return identity, err
}

// write saves a row in the turn's transaction, for a source that must be active.
func (r *identityReplay) write(ctx context.Context, sid, revision string, write func(memoryDerivationSQLExecutor) error) error {
	if r.writeErr != nil {
		// The database may have ended the transaction with the failed write
		// already; a row written now could stay on its own.
		return r.writeErr
	}
	if r.checked != revision {
		if err := lockActiveEntitySource(ctx, r.tx, sid, revision); err != nil {
			r.writeErr = err
			return err
		}
		r.checked = revision
	}
	if err := write(r.tx); err != nil {
		r.writeErr = err
		return err
	}
	return nil
}

// surfaceNameKey is what a replay remembers the lookup of a surface under.
func surfaceNameKey(sid, normalizedSurface string) string {
	return strings.TrimSpace(sid) + "\x1f" + strings.TrimSpace(normalizedSurface)
}

// surfaceSaved forgets the names a saved surface can change. Only surfaces and
// links decide a lookup; a surface that was there already (MariaDB does not
// report 1 row for it) or that shows the entity the name stands for under the
// same display name once more changes nothing.
func (r *identityReplay) surfaceSaved(item *EntityIdentitySurface, saved sql.Result) {
	if r == nil {
		return
	}
	if added, err := saved.RowsAffected(); err == nil && added != 1 {
		return
	}
	known, ok := r.names[surfaceNameKey(item.ChatSessionID, item.NormalizedSurface)]
	if ok && known.err == nil && known.identity.StableEntityID == item.StableEntityID && item.SurfaceKind == "display_name" {
		return
	}
	// The database also matches other spellings of the name, so forget all.
	r.forgetNames()
}

func (r *identityReplay) forgetNames() {
	if r != nil {
		clear(r.names)
	}
}
