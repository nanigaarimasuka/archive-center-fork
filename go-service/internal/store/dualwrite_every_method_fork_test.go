package store

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// dualRule says what a dual-write store does with a call.
type dualRule struct {
	methods string
	// Who may answer: the first is always preferred.
	shadowAnswers bool // the shadow answers when the primary cannot
	// For a write, the other side gets it too.
	write bool
	// What happens when only the shadow can, and it fails.
	returnsShadowFailure bool
	// The shadow stores what the primary answered, not what was sent.
	shadowGetsSaved bool
	// The error of the primary carries the name of the call.
	labelled bool
}

var dualRules = []dualRule{
	{methods: `ListChatLogs ListMemories ListEvidence ListKGTriples ListAuditLogs ListCriticFeedback ListCharacterEvents
		ListSessions ListStorylines ListWorldRules ListInheritedWorldRules ListCharacterStates ListPendingThreads ListActiveStates
		ListCanonicalStateLayers ListEpisodeSummaries GetEffectiveInput GetResumePack GetCharacterState GetEpisodeSummary Stats
		ListConsequenceRecords ListPsychologyBranches ListForkLineageRecords ListThemeOffscreenCarries ListCaptureVerifications
		ListStatusSchemaProposals ListStatusSchemaDefinitions ListStatusCurrentValues ListStatusChangeEvents ListStatusEffects
		ListMemoriesRange ListEvidenceRange ListKGTriplesRange ListCharacterStatesCurrentBefore ListActiveStatesRange
		ListCanonicalStateLayersRange ListCharacterStateHistory ListCharacterPerspectiveMemoryUnits ListActiveInteractionMemoryUnits
		ListGeneralVectorPreciseMemoryUnits GetStatusChangeEventBySourceRevision GetLatestCurrentProjectionStatusChangeEvent
		LatestSessionTurnIndex LatestTimelineTurnIndex GetGuidancePlanState GetWorldlineTopologySnapshot GetStatusSchemaProposal
		GetStatusSchemaDefinitionByKey ReadSessionStateSnapshot`},
	{methods: `ListActiveEntityIdentities ListActiveEntityIdentitySurfaces ListReviewedEntityIdentityLinks ClaimMemoryVectorOperations
		ClaimMemoryVectorOperationsByOperation ListReversibleStatusCurrentValues ListLatestReversibleCurrentProjectionEvents
		CompleteMemoryReprocessingJob FailMemoryReprocessingJob CompleteMemoryVectorOperation CompleteMemoryVectorMaterializedOperation
		FailMemoryVectorOperation ListActiveSourceRevisions ListSourceRevisions ListBodyRepairArtifacts ResolveReviewedCanonicalEntityID
		ResolveUniqueActiveEntityIDBySurface CountSessionQueues CountMemoryVectorOperationStates GetReversibleStatusEventBySourceUnit
		WithdrawMemoryVectorOperations MemoryReprocessingStatesForTurns IsSourceRevisionActive ResolveUniqueActiveEntityIdentityBySurface
		GetSourceRevision NextMemoryReprocessingWakeAt CoalesceInactiveMemoryVectorDeleteOperations ClaimMemoryReprocessingJob
		WithdrawSessionQueues CompleteMemoryVectorOperations`, shadowAnswers: true},
	{methods: `SaveChatLog SaveEffectiveInput SaveMemory SaveEvidence SaveKGTriple SaveAuditLog SaveCriticFeedback SaveCharacterEvent
		UpdateMemoryExplorerFields UpdateKGTripleExplorerFields UpdateDirectEvidenceExplorerFields DeleteMemoryByID
		DeleteDirectEvidenceByID DeleteKGTripleByID DeleteCharacterByName UpsertGuidancePlanState UpdateConsequenceRecordStatus
		UpdatePsychologyBranchStatus UpdateThemeOffscreenCarryStatus UpdateCaptureVerificationRepair UpdateStatusSchemaProposalReview
		UpdateStatusEffectState PatchStoryline PatchStorylineTrust PatchPendingThread PatchPendingThreadTrust DeleteStoryline
		DeletePendingThread UpdateMemoryImportance DeleteEpisodeSummariesInRange DeleteEpisodeSummary ApplyCharacterProvenanceRepair
		SaveEpisodeSummary`, write: true},
	{methods: `SaveConsequenceRecord SaveStatusChangeEvent SaveStatusSchemaDefinitions SaveStatusSchemaProposal SaveStatusCurrentValue
		SaveStatusEffect SavePsychologyBranch SaveCaptureVerification SaveThemeOffscreenCarry SaveForkLineageRecord`, write: true, shadowGetsSaved: true},
	{methods: `SaveEntityIdentity SaveEntityIdentitySurface SaveEntityIdentityArtifactBinding SaveSpeakerAttribution SaveEntityIdentityLink
		EnqueueMemoryReprocessingJob EnqueueMemoryVectorOperation CommitMemoryAdmission RegisterAcceptedSourceRevision SavePreciseMemoryUnit
		SaveCriticInputSnapshot InvalidateSourceRevisions SaveCanonicalStateLayer SavePendingThread SaveTrust SaveCharacterState
		SaveActiveState SaveEntity SaveWorldRule SaveStoryline`, write: true, shadowAnswers: true},
	{methods: `ReplaceLogicalTurn RollbackCanonicalTail ApplyReversibleStatusTransition`, write: true, shadowAnswers: true, returnsShadowFailure: true},
	{methods: `DeleteChatLogs DeleteEffectiveInputs DeleteMemories DeleteEvidence DeleteKGTriples DeleteCriticFeedback DeleteCharacterEvents
		DeleteEntities DeleteTrustStates DeleteStorylines DeleteWorldRules DeleteCharacterStates DeletePendingThreads DeleteActiveStates
		DeleteCanonicalStateLayers DeleteEpisodeSummaries DeleteGuidancePlanState DeleteChapterSummaries DeleteArcSummaries DeleteSagaDigests
		DeleteSessionActiveScopes DeleteSession DeleteProtagonistEntityMemories DeleteConsequenceRecords DeletePsychologyBranches
		DeleteThemeOffscreenCarries DeleteCaptureVerificationRecords DeleteStatusCurrentValues DeleteStatusChangeEvents DeleteStatusEffects`,
		write: true, shadowAnswers: true, labelled: true},
}

func TestDualWriteStoreFollowsItsRuleForEveryMethod(t *testing.T) {
	// Answered by the store itself, tested on their own.
	left := map[string]bool{"ShadowStatus": true, "CountAuditLogs": true}
	dualType := reflect.TypeFor[*dualWriteStore]()
	covered := map[string]bool{}
	for _, rule := range dualRules {
		for name := range strings.FieldsSeq(rule.methods) {
			if covered[name] {
				t.Fatalf("%s has two rules", name)
			}
			covered[name] = true
			if _, ok := dualType.MethodByName(name); !ok {
				t.Fatalf("%s does not exist", name)
			}
			t.Run(name, func(t *testing.T) { checkDualRule(t, name, rule) })
		}
	}
	for i := range dualType.NumMethod() {
		name := dualType.Method(i).Name
		if !covered[name] && !left[name] && !strings.HasSuffix(name, "Enabled") {
			t.Errorf("%s has no rule", name)
		}
	}
}

type contextKey struct{}

func checkDualRule(t *testing.T, name string, rule dualRule) {
	_, basic := reflect.TypeFor[Store]().MethodByName(name)
	primaryFailure, shadowFailure := errors.New("primary broke"), errors.New("shadow broke")
	ctx := context.WithValue(context.Background(), contextKey{}, name)
	for _, tc := range []struct {
		primaryHas, shadowHas, primaryFails, shadowFails bool
	}{
		{true, true, false, false}, {true, true, true, false}, {true, true, false, true}, {true, true, true, true},
		{true, false, false, false}, {true, false, true, false},
		{false, true, false, false}, {false, true, false, true},
		{false, false, false, false},
	} {
		if basic && !(tc.primaryHas && tc.shadowHas) {
			continue // every store has it
		}
		calls := []everyCall{}
		side := func(name string, has, fails bool, failure error) Store {
			every := &everyStore{name: name, calls: &calls}
			if fails {
				every.err = failure
			}
			if !has {
				return struct{ Store }{every}
			}
			return every
		}
		dual := NewDualWriteStore(side("primary", tc.primaryHas, tc.primaryFails, primaryFailure),
			side("shadow", tc.shadowHas, tc.shadowFails, shadowFailure)).(*dualWriteStore)

		method := reflect.ValueOf(dual).MethodByName(name)
		in := []reflect.Value{}
		sent := []any{}
		for i := range method.Type().NumIn() {
			arg := filled(method.Type().In(i), "sent")
			if method.Type().In(i) == reflect.TypeFor[context.Context]() {
				arg = reflect.ValueOf(ctx)
			}
			in, sent = append(in, arg), append(sent, arg.Interface())
		}
		out := method.Call(in)
		var gotErr error
		if e := out[len(out)-1].Interface(); e != nil {
			gotErr = e.(error)
		}

		// What the rule says.
		var wantErr error
		answers, asked, recorded := "", []string{}, int64(0)
		switch {
		case tc.primaryHas:
			asked = append(asked, "primary")
			if tc.primaryFails {
				wantErr = primaryFailure
				break
			}
			answers = "primary"
			if rule.write && tc.shadowHas {
				asked = append(asked, "shadow")
				if tc.shadowFails {
					recorded = 1
				}
			}
		case tc.shadowHas && rule.shadowAnswers:
			asked = append(asked, "shadow")
			if !tc.shadowFails {
				answers = "shadow"
				break
			}
			if rule.write {
				recorded = 1
			}
			if !rule.write || rule.returnsShadowFailure {
				wantErr = shadowFailure
			}
		default:
			wantErr = ErrNotEnabled
		}

		if !errors.Is(gotErr, wantErr) || (wantErr == nil) != (gotErr == nil) {
			t.Errorf("%+v: error %v, want %v", tc, gotErr, wantErr)
		}
		if rule.labelled && errors.Is(gotErr, primaryFailure) && gotErr.Error() != name+" primary: primary broke" {
			t.Errorf("%+v: error %q", tc, gotErr)
		}
		for i, value := range out[:len(out)-1] {
			want := reflect.Zero(value.Type())
			if answers != "" {
				want = filled(value.Type(), answers)
			}
			if !reflect.DeepEqual(value.Interface(), want.Interface()) {
				t.Errorf("%+v: result %d is %+v, want that of %q", tc, i, value, answers)
			}
		}
		got := []string{}
		for _, call := range calls {
			got = append(got, call.store)
			want := sent
			if rule.shadowGetsSaved && call.store == "shadow" {
				want = []any{ctx, filled(method.Type().In(1), "primary").Interface()}
			}
			if call.method != name || !reflect.DeepEqual(call.args, want) {
				t.Errorf("%+v: %s got %s %+v, want %+v", tc, call.store, call.method, call.args, want)
			}
		}
		if !slices.Equal(got, asked) {
			t.Errorf("%+v: asked %v, want %v", tc, got, asked)
		}
		failures, last := dual.ShadowStatus()
		if failures != recorded || (recorded > 0) != errors.Is(last, shadowFailure) {
			t.Errorf("%+v: recorded %d %v, want %d", tc, failures, last, recorded)
		}
	}
}

func TestDualWriteCountsAuditLogs(t *testing.T) {
	count := func(primary Store) (int, error) {
		return NewDualWriteStore(primary, nil).(*dualWriteStore).CountAuditLogs(context.Background(), "s", "kind")
	}
	calls := []everyCall{}
	broken := errors.New("broken")
	for name, tc := range map[string]struct {
		primary Store
		want    int
		err     error
		asked   string
	}{
		"counted":            {&everyStore{name: "primary", calls: &calls}, len("primary"), nil, "CountAuditLogs"},
		"counting fails":     {&everyStore{err: broken, calls: &calls}, 0, broken, "CountAuditLogs"},
		"listed instead":     {struct{ Store }{&everyStore{name: "primary", calls: &calls}}, 1, nil, "ListAuditLogs"},
		"listing them fails": {struct{ Store }{&everyStore{err: broken, calls: &calls}}, 0, broken, "ListAuditLogs"},
	} {
		calls = nil
		got, err := count(tc.primary)
		if got != tc.want || !errors.Is(err, tc.err) || len(calls) != 1 || calls[0].method != tc.asked {
			t.Errorf("%s: %d %v %+v", name, got, err, calls)
		}
	}
}

func TestDualWriteAvailability(t *testing.T) {
	calls := []everyCall{}
	on, off := &everyStore{name: "on", calls: &calls}, &everyStore{name: "off", calls: &calls, off: true}
	without := struct{ Store }{on}
	for _, method := range []string{"PreciseMemoryWritesEnabled", "MemoryAdmissionWritesEnabled", "MemoryDerivationLifecycleEnabled", "EntityIdentityWritesEnabled"} {
		// Identities have no switch: a store that can write them does.
		switchedOff := method == "EntityIdentityWritesEnabled"
		for _, tc := range []struct {
			primary, shadow Store
			want            bool
		}{
			{on, on, true}, {on, without, true}, {without, on, true}, {without, without, false},
			{off, off, switchedOff}, {off, on, true}, {on, off, true}, {nil, nil, false},
		} {
			dual := NewDualWriteStore(tc.primary, tc.shadow)
			if got := reflect.ValueOf(dual).MethodByName(method).Call(nil)[0].Bool(); got != tc.want {
				t.Errorf("%s with %T %T = %v", method, tc.primary, tc.shadow, got)
			}
		}
	}
	// A side that is switched off is not written to.
	dual := NewDualWriteStore(off, on).(*dualWriteStore)
	if _, err := dual.CommitMemoryAdmission(context.Background(), &MemoryAdmission{}); err != nil || len(calls) != 1 || calls[0].store != on.name {
		t.Fatalf("err=%v calls=%+v", err, calls)
	}
	if _, err := dual.EnqueueMemoryReprocessingJob(context.Background(), &MemoryReprocessingJob{}); err != nil || len(calls) != 2 || calls[1].store != on.name {
		t.Fatalf("err=%v calls=%+v", err, calls)
	}
}
