// 在 backend/investigator 下运行 go run ./lessons/drain -target api-03 -age 30s。
// 预演读取内嵌清单，审计实验仅在 recheck 时访问临时本机服务。
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/inventory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
)

//go:embed service.json
var serviceJSON []byte

func main() {
	target := flag.String("target", "api-03", "模拟摘流的实例 ID")
	age := flag.Duration("age", 0, "从采样到评估的模拟间隔，例如 31s")
	requireApproval := flag.Bool("require-approval", false, "离线演示额外要求人工审批")
	mode := flag.String("report", "", "输出逐条评估报告，可选 fast 或 full，默认只输出最终结论")
	flag.Parse()

	if flag.NArg() > 0 {
		if flag.NFlag() != 0 {
			log.Fatal("审计实验使用固定场景，不能混用预演参数")
		}
		cache, err := os.UserCacheDir()
		if err != nil {
			log.Fatal(err)
		}
		dir := filepath.Join(cache, "agentforge", "lessons", "drain-v1")
		if err := runAudit(context.Background(), os.Stdout, dir, flag.Args()); err != nil {
			log.Fatal(err)
		}
		return
	}

	if err := runPreview(os.Stdout, *target, *age, *requireApproval, policy.EvaluationMode(*mode)); err != nil {
		log.Fatal(err)
	}
}

func runPreview(out io.Writer, target string, age time.Duration, requireApproval bool, mode policy.EvaluationMode) error {
	// 先检查容量，才能看到快速拒绝时如何跳过审批。规则开关仅供本机实验。
	rules := policy.AllOf{policy.DrainCapacity{}}
	if requireApproval {
		rules = append(rules, policy.RequireApproval{})
	}
	encoder := json.NewEncoder(out)
	if mode == "" {
		result, err := preview(target, age, rules)
		if err != nil {
			return err
		}
		return encoder.Encode(result)
	}

	in, err := sampleInput(target, age)
	if err != nil {
		return err
	}
	report, err := rules.EvaluateReport(in, mode)
	encoder.SetIndent("", "  ")
	// 即使评估失败，也输出已经取得的记录，同时保留错误退出状态。
	return errors.Join(err, encoder.Encode(report))
}

func preview(target string, age time.Duration, rule policy.Policy) (ops.PolicyResult, error) {
	in, err := sampleInput(target, age)
	if err != nil {
		return ops.PolicyResult{}, err
	}
	return rule.Evaluate(in)
}

func sampleService() (inventory.Service, error) {
	var service inventory.Service
	err := json.Unmarshal(serviceJSON, &service)
	return service, err
}

func sampleInput(target string, age time.Duration) (policy.DrainInput, error) {
	service, err := sampleService()
	if err != nil {
		return policy.DrainInput{}, err
	}

	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	ready := ops.ReadinessResult{State: ops.ReadinessReady, ObservedAt: &at}
	down := ops.ReadinessResult{State: ops.ReadinessNotReady, ObservedAt: &at}
	rows := []ops.InstanceReadiness{
		{InstanceID: "api-01", Result: ready},
		{InstanceID: "api-02", Result: ready},
		{InstanceID: "api-03", Result: down},
	}

	return policy.DrainInput{
		Service:  service,
		TargetID: target,
		Rows:     rows,
		Now:      at.Add(age),
	}, nil
}
