// 在 backend/investigator 目录运行 go run ./lessons/readiness。全程只使用内存样本。
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

// 第一步，调用方只需要一个 Hello 方法。
type Greeter interface {
	Hello() string
}

type Chinese struct{}
type English struct{}
type Japanese struct{}

func (Chinese) Hello() string  { return "你好" }
func (English) Hello() string  { return "Hello" }
func (Japanese) Hello() string { return "こんにちは" }

func Welcome(g Greeter) string {
	return g.Hello()
}

func main() {
	fmt.Println(Welcome(Chinese{}))
	fmt.Println(Welcome(English{}))
	fmt.Println(Welcome(Japanese{}))

	// 第二步，组装几个离线场景。修改 now 就能重放同一份样本。
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	now := at.Add(5 * time.Second)
	ready := source.FakeChecker{Result: ops.ReadinessResult{
		State: ops.ReadinessReady, ObservedAt: &at,
	}}
	disconnected := source.FakeChecker{Result: ops.ReadinessResult{
		State: ops.ReadinessNotReady, Reason: "queue_disconnected", ObservedAt: &at,
	}}
	draining := source.FakeChecker{Result: ops.ReadinessResult{
		State: ops.ReadinessNotReady, Reason: "draining", ObservedAt: &at,
	}}
	timeout := source.FakeChecker{Err: context.DeadlineExceeded}

	// 第三步，把不同检查器交给同一个调用方。
	show("正常", ready, now)
	show("队列断开", disconnected, now)
	show("正在摘流", draining, now)
	show("检查超时", timeout, now)
	show("旧样本", ready, at.Add(31*time.Second))
}

func show(label string, checker ops.ReadinessChecker, now time.Time) {
	result, err := ops.CheckReadinessAt(context.Background(), checker, now, 30*time.Second)
	fmt.Printf("%s  state=%s  reason=%q  err=%v\n", label, result.State, result.Reason, err)
}
