package source

import (
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

func TestObservationIsNotTraffic(t *testing.T) {
	counts, coverage := summarize([]string{"api-01", "api-02", "api-03"}, map[string]ops.Counts{
		"api-01": {Requests: 3, Errors5xx: 1}, "api-02": {}, "foreign": {Requests: 77},
	})
	if counts.Requests != 3 || counts.Errors5xx != 1 || coverage.Observed != 2 || coverage.Expected != 3 || len(coverage.Missing) != 1 || coverage.Missing[0] != "api-03" {
		t.Fatalf("零流量应算有样本，缺测和无关实例不计入。%+v %+v", counts, coverage)
	}
}
