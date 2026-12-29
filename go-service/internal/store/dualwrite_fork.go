package store

import (
	"context"
	"fmt"
)

// What a side of a dual-write store may be able to do beyond Store, where no
// other interface says so.
type (
	canUpdateMemoryImportance interface {
		UpdateMemoryImportance(ctx context.Context, chatSessionID string, memoryID int64, importance float64) error
	}
	canSaveEntity interface {
		SaveEntity(ctx context.Context, e *Entity) error
	}
	canSaveTrust interface {
		SaveTrust(ctx context.Context, t *Trust) error
	}
	canSaveStoryline interface {
		SaveStoryline(ctx context.Context, s *Storyline) error
	}
	canPatchStoryline interface {
		PatchStoryline(ctx context.Context, storylineID int64, updates map[string]any) ([]string, error)
	}
	canPatchStorylineTrust interface {
		PatchStorylineTrust(ctx context.Context, storylineID int64, updates map[string]any) ([]string, error)
	}
	canDeleteStoryline interface {
		DeleteStoryline(ctx context.Context, storylineID int64) error
	}
	canSaveWorldRule interface {
		SaveWorldRule(ctx context.Context, w *WorldRule) error
	}
	canSaveCharacterState interface {
		SaveCharacterState(ctx context.Context, c *CharacterState) error
	}
	canSavePendingThread interface {
		SavePendingThread(ctx context.Context, p *PendingThread) error
	}
	canPatchPendingThread interface {
		PatchPendingThread(ctx context.Context, hookID int64, updates map[string]any) ([]string, error)
	}
	canPatchPendingThreadTrust interface {
		PatchPendingThreadTrust(ctx context.Context, hookID int64, updates map[string]any) ([]string, error)
	}
	canDeletePendingThread interface {
		DeletePendingThread(ctx context.Context, hookID int64) error
	}
	canSaveActiveState interface {
		SaveActiveState(ctx context.Context, a *ActiveState) error
	}
	canSaveCanonicalStateLayer interface {
		SaveCanonicalStateLayer(ctx context.Context, item *CanonicalStateLayer) error
	}
	canDeleteEpisodeSummary interface {
		DeleteEpisodeSummary(ctx context.Context, episodeID int64) error
	}
	canDeleteEpisodeSummariesInRange interface {
		DeleteEpisodeSummariesInRange(ctx context.Context, sid string, fromTurn, toTurn int) (int64, error)
	}
)

// dualSide is a side as I, if it can do that and has it switched on.
func dualSide[I any](side Store) (I, bool) {
	able, ok := side.(I)
	if !ok {
		return able, false
	}
	on := true
	switch any((*I)(nil)).(type) {
	case *PreciseMemoryWriter:
		if side, ok := side.(PreciseMemoryWriteAvailability); ok {
			on = side.PreciseMemoryWritesEnabled()
		}
	case *MemoryAdmissionWriter:
		if side, ok := side.(MemoryAdmissionWriteAvailability); ok {
			on = side.MemoryAdmissionWritesEnabled()
		}
	case *SourceRevisionStore, *MemoryReprocessingJobStore, *MemoryVectorOutboxStore:
		if side, ok := side.(MemoryDerivationLifecycleAvailability); ok {
			on = side.MemoryDerivationLifecycleEnabled()
		}
	}
	return able, on
}

func dualCan[I any](d *dualWriteStore) bool {
	_, primary := dualSide[I](d.primary)
	_, shadow := dualSide[I](d.shadow)
	return primary || shadow
}

// dualRead asks the primary only.
func dualRead[I, T any](d *dualWriteStore, read func(I) (T, error)) (T, error) {
	if primary, ok := dualSide[I](d.primary); ok {
		return read(primary)
	}
	var none T
	return none, ErrNotEnabled
}

// dualReadEither asks the primary, or the shadow when the primary cannot.
func dualReadEither[I, T any](d *dualWriteStore, read func(I) (T, error)) (T, error) {
	if primary, ok := dualSide[I](d.primary); ok {
		return read(primary)
	}
	if shadow, ok := dualSide[I](d.shadow); ok {
		return read(shadow)
	}
	var none T
	return none, ErrNotEnabled
}

// dualFinishEither reports to the side that dualReadEither got the work from.
func dualFinishEither[I any](d *dualWriteStore, finish func(I) error) error {
	_, err := dualReadEither(d, withoutValue(finish))
	return err
}

// dualWriteValue writes to the primary, then to the shadow. Nothing is written
// when the primary cannot or fails; a failure of the shadow is only recorded.
func dualWriteValue[I, T any](d *dualWriteStore, write func(I) (T, error)) (T, error) {
	return dualSave(d, write, func(shadow I, _ T) error {
		_, err := write(shadow)
		return err
	})
}

func dualWrite[I any](d *dualWriteStore, write func(I) error) error {
	_, err := dualWriteValue(d, withoutValue(write))
	return err
}

// dualSave is dualWriteValue for a shadow that stores what the primary saved.
func dualSave[I, T any](d *dualWriteStore, save func(I) (T, error), saveCopy func(shadow I, saved T) error) (T, error) {
	var none T
	primary, ok := dualSide[I](d.primary)
	if !ok {
		return none, ErrNotEnabled
	}
	saved, err := save(primary)
	if err != nil {
		return none, err
	}
	if shadow, ok := dualSide[I](d.shadow); ok {
		if err := saveCopy(shadow, saved); err != nil {
			d.recordShadowErr(err)
		}
	}
	return saved, nil
}

// dualWriteEitherValue writes to the shadow alone when the primary cannot. Its
// failure is still only recorded.
func dualWriteEitherValue[I, T any](d *dualWriteStore, write func(I) (T, error)) (T, error) {
	if _, ok := dualSide[I](d.primary); ok {
		return dualWriteValue(d, write)
	}
	result, err := dualWriteReportingValue(d, write)
	if dualCan[I](d) {
		err = nil
	}
	return result, err
}

func dualWriteEither[I any](d *dualWriteStore, write func(I) error) error {
	_, err := dualWriteEitherValue(d, withoutValue(write))
	return err
}

// dualWriteReportingValue is dualWriteEitherValue that also returns the failure
// of a shadow that is written alone.
func dualWriteReportingValue[I, T any](d *dualWriteStore, write func(I) (T, error)) (T, error) {
	if _, ok := dualSide[I](d.primary); ok {
		return dualWriteValue(d, write)
	}
	var none T
	shadow, ok := dualSide[I](d.shadow)
	if !ok {
		return none, ErrNotEnabled
	}
	result, err := write(shadow)
	if err != nil {
		d.recordShadowErr(err)
		return none, err
	}
	return result, nil
}

func dualWriteReporting[I any](d *dualWriteStore, write func(I) error) error {
	_, err := dualWriteReportingValue(d, withoutValue(write))
	return err
}

func withoutValue[I any](do func(I) error) func(I) (struct{}, error) {
	return func(side I) (struct{}, error) { return struct{}{}, do(side) }
}

// dualWriteRollback deletes from both sides, naming the side that failed.
func (d *dualWriteStore) dualWriteRollback(label string, remove func(RollbackStore) error) error {
	return dualWriteEither(d, func(side RollbackStore) error {
		name := "shadow"
		if primary, ok := d.primary.(RollbackStore); ok && primary == side {
			name = "primary"
		}
		if err := remove(side); err != nil {
			return fmt.Errorf("%s %s: %w", label, name, err)
		}
		return nil
	})
}

func (d *dualWriteStore) EntityIdentityWritesEnabled() bool {
	return dualCan[EntityIdentityWriter](d)
}

func (d *dualWriteStore) PreciseMemoryWritesEnabled() bool {
	return dualCan[PreciseMemoryWriter](d)
}

func (d *dualWriteStore) MemoryAdmissionWritesEnabled() bool {
	return dualCan[MemoryAdmissionWriter](d)
}

func (d *dualWriteStore) MemoryDerivationLifecycleEnabled() bool {
	return dualCan[SourceRevisionStore](d)
}

func (d *dualWriteStore) WithdrawMemoryVectorOperations(ctx context.Context, operationKeys []string, reason string) (int, error) {
	return dualReadEither(d, func(s MemoryVectorOperationWithdrawer) (int, error) {
		return s.WithdrawMemoryVectorOperations(ctx, operationKeys, reason)
	})
}

func (d *dualWriteStore) CountMemoryVectorOperationStates(ctx context.Context, operationKeys []string) (map[string]int, error) {
	return dualReadEither(d, func(s MemoryVectorOperationStateCounter) (map[string]int, error) {
		return s.CountMemoryVectorOperationStates(ctx, operationKeys)
	})
}
