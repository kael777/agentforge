package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/report"
)

func TestClassroomScenarios(t *testing.T) {
	for _, tc := range []struct {
		scene, app, proposal, want string
		code                       int
	}{
		{"counter", "shop", "auto", "pool_not_rising", 0},
		{"pool", "shop", "auto", "pool_pressure", 0},
		{"gap", "shop", "auto", "sampling_gap", 0},
		{"logs-down", "shop", "auto", "logs_missing", 0},
		{"idle", "shop", "auto", "api_idle", 0},
		{"quiet", "shop", "auto", "login_quiet", 0},
		{"429", "shop", "auto", "rate_events", 0},
		{"backup", "shop", "auto", "backup_stale", 0},
		{"backup", "blog", "auto", "backup_fresh", 0},
		{"counter", "blog", "auto", "login_quiet", 0},
		{"pool", "shop", "rising", "pool_waits_rising", 0},
		{"counter", "shop", "rising", "unsupported_claim", 3},
		{"pool", "shop", "cause", "unsupported_claim", 3},
		{"counter", "shop", "forged", "invalid_reference", 3},
		{"counter", "shop", "stdin", "invalid_structure", 3},
	} {
		t.Run(tc.scene+"-"+tc.app+"-"+tc.proposal, func(t *testing.T) {
			var out bytes.Buffer
			exit := run(t.Context(), []string{"--json", "--case", tc.scene, "--proposal", tc.proposal, "demo/" + tc.app}, strings.NewReader(`{"raw":"PRIVATE"}`), &out)
			var r report.Report
			if exit != tc.code || json.Unmarshal(out.Bytes(), &r) != nil || r.SchemaVersion != 1 || !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "PRIVATE") {
				t.Fatal(exit, out.String())
			}
			if r.Usage == nil || r.Usage.ModelCalls > 6 || r.Usage.ModelRetries != 0 || r.Usage.ToolCalls != len(r.Evidence) {
				t.Fatal(r.Usage)
			}
		})
	}
}

func TestStdinTextAndInvalidRequests(t *testing.T) {
	var out bytes.Buffer
	input := `{"claims":[{"kind":"confirmed","fact_key":"db_timeout","evidence_ids":["E004"]}],"next_check":"trace"}`
	exit := run(t.Context(), []string{"--proposal", "stdin", "demo/shop"}, strings.NewReader(input), &out)
	for _, v := range []string{"completed", "已确认", "反证", "E005", "2 → 2", "3 条", "未检查", "下一步"} {
		if exit != 0 || !strings.Contains(out.String(), v) {
			t.Fatal(exit, out.String())
		}
	}
	out.Reset()
	if run(t.Context(), []string{"--schema"}, nil, &out) != 0 || !json.Valid(out.Bytes()) {
		t.Fatal(out.String())
	}
	for _, args := range [][]string{{}, {"prod/shop"}, {"--proposal", "random", "demo/shop"}, {"--case", "unknown", "demo/shop"}} {
		out.Reset()
		if run(t.Context(), args, nil, &out) != 2 {
			t.Fatal(args)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if run(ctx, []string{"demo/shop"}, nil, &out) != 130 {
		t.Fatal("cancellation")
	}
}
