package cli_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/diagnostics"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func TestMetricsMatchesTool(t *testing.T) {
	for _, tc := range []struct {
		app  string
		want int
	}{{"shop", 200}, {"blog", 37}} {
		a := app(t.TempDir())
		got := run[ops.Overview](t, a, 0, "metrics --window 15m --json demo/"+tc.app)
		reader := source.Metrics{Sites: a.Reader}
		s, err := reader.Bind(t.Context(), ops.Target{Environment: "demo", App: tc.app}, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		result, err := diagnostics.HTTPOverview(s, reader).Execute(t.Context(), json.RawMessage("{}"))
		var overview ops.Overview
		if err != nil || json.Unmarshal([]byte(result), &overview) != nil || !reflect.DeepEqual(overview, got.Data) || got.Data.API.Requests != tc.want {
			t.Fatalf("CLI %+v vs %s (%v)", got.Data, result, err)
		}
	}
	a := app(t.TempDir())
	run[any](t, a, 2, "metrics --window 2m --json demo/shop")
	run[any](t, a, 1, "metrics --json prod/shop")
	for _, window := range []string{"5m", "1h"} {
		r := run[ops.Overview](t, a, 0, "metrics --window "+window+" --json demo/shop")
		d, _ := time.ParseDuration(window)
		if r.Data.Scope.EndUTC.Sub(r.Data.Scope.StartUTC) != d || r.Data.API.Requests == 200 {
			t.Fatal("window not applied")
		}
	}
}
