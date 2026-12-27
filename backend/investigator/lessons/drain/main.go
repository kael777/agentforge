// 在 backend/investigator 下运行 go run ./lessons/drain -target api-03 -age 30s。
// 只读取内嵌清单和合成观测，不访问服务。
package main

import (
	_ "embed"
	"encoding/json"
	"flag"
	"log"
	"os"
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
	flag.Parse()

	result, err := preview(*target, *age)
	if err != nil {
		log.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		log.Fatal(err)
	}
}

func preview(target string, age time.Duration) (ops.PolicyResult, error) {
	var service inventory.Service
	if err := json.Unmarshal(serviceJSON, &service); err != nil {
		return ops.PolicyResult{}, err
	}

	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	ready := ops.ReadinessResult{State: ops.ReadinessReady, ObservedAt: &at}
	down := ops.ReadinessResult{State: ops.ReadinessNotReady, ObservedAt: &at}
	rows := []ops.InstanceReadiness{
		{InstanceID: "api-01", Result: ready},
		{InstanceID: "api-02", Result: ready},
		{InstanceID: "api-03", Result: down},
	}

	return policy.EvaluateDrain(policy.DrainInput{
		Service:  service,
		TargetID: target,
		Rows:     rows,
		Now:      at.Add(age),
	})
}
