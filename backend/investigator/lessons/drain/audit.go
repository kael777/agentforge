package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/audit"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

// runAudit 固定教学身份和应用。用户只能指定动作及记录 ID。
func runAudit(ctx context.Context, out io.Writer, dir string, args []string) error {
	store := audit.NewJSONL(dir)
	scope := audit.Scope{Actor: "student", Environment: "demo", App: "shop"}
	plan := audit.Plan{Mode: policy.ModeFast, Rules: []audit.Rule{
		{Name: policy.DrainCapacity{}.Name()}, {Name: policy.RequireApproval{}.Name()},
	}}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")

	switch {
	case len(args) == 1 && args[0] == "record":
		in, err := sampleInput("api-01", 0)
		if err != nil {
			return err
		}
		entry, err := audit.Record(store, scope, in, plan)
		if err != nil {
			return err
		}
		return encoder.Encode(entry)
	case len(args) == 2 && args[0] == "replay":
		replay, err := audit.Replay(store, scope, args[1])
		if err != nil {
			return err
		}
		if err := encoder.Encode(replay); err != nil {
			return err
		}
		if !replay.Match {
			return errors.New("replay differs from original report")
		}
		return nil
	case len(args) == 2 && args[0] == "recheck":
		service, err := sampleService()
		if err != nil {
			return err
		}
		current := audit.CurrentChecks{Service: service, Limit: 2, Plan: plan}
		for _, instance := range service.Instances {
			current.Tasks = append(current.Tasks, ops.ReadinessTask{InstanceID: instance.ID, Checker: localHTTP{}})
		}
		entry, err := audit.Recheck(ctx, store, scope, args[1], current)
		if err != nil {
			return err
		}
		return encoder.Encode(entry)
	default:
		return errors.New("usage: drain record | replay <id> | recheck <id>")
	}
}

// 模拟服务已经恢复。只有重新检查才启动本机服务器并调用真实的 HTTPChecker。
type localHTTP struct{}

func (localHTTP) Check(ctx context.Context) (ops.ReadinessResult, error) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	defer server.Close()
	checker := source.HTTPChecker{URL: server.URL + "/readyz", Timeout: 2 * time.Second}
	return checker.Check(ctx)
}
