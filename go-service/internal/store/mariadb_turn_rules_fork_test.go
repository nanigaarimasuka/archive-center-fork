package store

import (
	"database/sql"

	"strings"
	"testing"
)

func TestLeasedVectorOperationCheck(t *testing.T) {
	now := ruleTestTime
	fine := leasedVectorOperation{status: "leased", operation: "upsert", sessionID: "s", revision: "r", documentID: "d", requiredState: "active", sourceState: "active",
		owner: sql.NullString{String: "w", Valid: true}, leaseUntil: sql.NullTime{Time: now, Valid: true}}
	vector := func(change func(*MemoryVectorMaterialization)) *MemoryVectorMaterialization {
		v := &MemoryVectorMaterialization{ChatSessionID: " s", SourceRevision: "r ", DocumentID: "d"}
		change(v)
		return v
	}
	same := func(*MemoryVectorMaterialization) {}
	for name, tc := range map[string]struct {
		change func(*leasedVectorOperation)
		vector *MemoryVectorMaterialization
		fenced bool
		want   string
	}{
		"until this moment":  {func(*leasedVectorOperation) {}, vector(same), false, ""},
		"rejected":           {func(o *leasedVectorOperation) { o.status = "stale_rejected" }, nil, false, ErrSourceRevisionStale.Error()},
		"given back":         {func(o *leasedVectorOperation) { o.status = "pending" }, nil, false, ErrLeaseExpired.Error()},
		"no end":             {func(o *leasedVectorOperation) { o.leaseUntil.Valid = false }, nil, false, ErrLeaseExpired.Error()},
		"too late":           {func(o *leasedVectorOperation) { o.leaseUntil.Time = now.Add(-1) }, nil, false, ErrLeaseExpired.Error()},
		"of another":         {func(o *leasedVectorOperation) { o.owner.String = "x" }, nil, false, ErrLeaseExpired.Error()},
		"a vector to delete": {func(o *leasedVectorOperation) { o.operation = "delete" }, vector(same), false, ErrLeaseExpired.Error()},
		"another session":    {func(*leasedVectorOperation) {}, vector(func(v *MemoryVectorMaterialization) { v.ChatSessionID = "x" }), false, "identity mismatch"},
		"another revision":   {func(*leasedVectorOperation) {}, vector(func(v *MemoryVectorMaterialization) { v.SourceRevision = "x" }), false, "identity mismatch"},
		"another document":   {func(*leasedVectorOperation) {}, vector(func(v *MemoryVectorMaterialization) { v.DocumentID = "" }), false, "identity mismatch"},
		"the source ended":   {func(o *leasedVectorOperation) { o.sourceState = "deleted" }, nil, true, ErrSourceRevisionStale.Error()},
		"the source is back": {func(o *leasedVectorOperation) { o.requiredState = "inactive" }, nil, true, ErrSourceRevisionStale.Error()},
	} {
		o := fine
		tc.change(&o)
		fenced, err := o.check("w", now, tc.vector)
		if fenced != tc.fenced || (err == nil) != (tc.want == "") || !strings.Contains(errorText(err), tc.want) {
			t.Errorf("%s: %v %v, want %v %q", name, fenced, err, tc.fenced, tc.want)
		}
	}
}
