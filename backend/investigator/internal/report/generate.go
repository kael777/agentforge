package report

import (
	"context"
	"errors"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

// Generate 在已有调查的用量上最多再预扣一次。不接收模型给出的文字、目标或新工具调用。
func Generate(ctx context.Context, run inv.Report, model inv.Endpoint, limits inv.Limits) (r Report, err error) {
	ctx, span := telemetry.Start(ctx, "report", "")
	defer func() { span.End(r.StopReason) }()
	usage := run.Usage
	defer func() { r.Usage = &usage }()
	snap, err := inv.Replay(run.Evidence)
	if err != nil || !snap.Matches(run) {
		return fallback(inv.Snapshot{}, ErrLedger)
	}
	if run.StopReason != "stop" || snap.Conclusion.Decision != "stop" {
		return fallback(snap, ErrIncomplete)
	}
	prompt := "根据输入事实只返回一个符合下述 Schema 的 JSON 对象。只引用相关编号，区分观测、假设与反证。超时和等待同时上升只能支持 pool_pressure 假设。不得宣称根因或恢复。\n" + Schema()
	raw, err := model.RequestProposal(ctx, limits, &usage, prompt, snap.Facts)
	if errors.Is(err, context.Canceled) {
		r = base(snap)
		r.Status, r.StopReason = "cancelled", "cancelled"
		return r, context.Canceled
	}
	if err != nil {
		return fallback(snap, err)
	}
	return build(raw, snap)
}
