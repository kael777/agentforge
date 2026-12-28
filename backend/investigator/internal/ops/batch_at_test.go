package ops_test

import (
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func TestBatchAtUsesFixtureTime(t *testing.T) {
	at := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	tasks := []ops.ReadinessTask{{InstanceID: "api-01", Checker: source.FakeChecker{Result: ops.ReadinessResult{State: ops.ReadinessReady, ObservedAt: &at}}}}
	for _, tc := range []struct {
		age  time.Duration
		want ops.ReadinessState
	}{{time.Minute, ops.ReadinessReady}, {time.Minute + 1, ops.ReadinessUnknown}} {
		rows, err := ops.CheckReadinessBatchAt(t.Context(), tasks, 2, time.Minute, at.Add(tc.age))
		if err != nil || len(rows) != 1 || rows[0].Result.State != tc.want {
			t.Fatalf("age %v: %+v %v", tc.age, rows, err)
		}
	}
}
