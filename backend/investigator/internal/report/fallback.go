package report

import inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"

// 降级报告从已核验的快照重新构建。丢弃整份提案，不回显原文、不补问模型。
func fallback(s inv.Snapshot, reason error) (Report, error) {
	r := base(s)
	r.Status, r.StopReason = "partial", reason.Error()
	if len(r.Evidence) == 0 {
		r.Status = "failed"
	}
	return r, reason
}
