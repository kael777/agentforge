package report

import (
	"slices"
	"time"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

// Statement 的文字只由宿主生成。模型没有 Text 字段。
type Statement struct {
	Claim
	Text string `json:"text"`
}

type Scope struct {
	Target   string    `json:"target"`
	Service  string    `json:"service"`
	Revision int       `json:"revision"`
	StartUTC time.Time `json:"start_utc"`
	EndUTC   time.Time `json:"end_utc"`
}

type Observation struct {
	inv.Fact
	Quality string `json:"quality"`
}

type Report struct {
	SchemaVersion   int           `json:"schema_version"`
	RunID           string        `json:"run_id"`
	Scope           Scope         `json:"scope"`
	Status          string        `json:"status"`
	StopReason      string        `json:"stop_reason"`
	Confirmed       []Statement   `json:"confirmed"`
	Hypotheses      []Statement   `json:"hypotheses"`
	Counterevidence []Statement   `json:"counterevidence"`
	RuledOut        []Statement   `json:"ruled_out"`
	Unchecked       []Statement   `json:"unchecked"`
	NextChecks      []string      `json:"next_checks"`
	Usage           *inv.Usage    `json:"usage"` // Build 没有模型用量信息，交由执行调查的宿主补齐。
	Evidence        []Observation `json:"evidence"`
}

func base(s inv.Snapshot) Report {
	scope := s.Scope
	r := Report{SchemaVersion: 1, RunID: s.RunID, Scope: Scope{scope.Target, scope.Service, scope.Revision, scope.StartUTC, scope.EndUTC},
		Confirmed: []Statement{}, Hypotheses: []Statement{}, Counterevidence: []Statement{}, RuledOut: []Statement{}, Unchecked: []Statement{}, NextChecks: []string{}, Evidence: []Observation{}}
	for _, f := range s.Facts {
		quality := "complete"
		switch f.Signal {
		case "missing", "unknown":
			quality = "unavailable"
		case "gap":
			quality = "partial"
		case "idle":
			quality = "no_data"
		}
		r.Evidence = append(r.Evidence, Observation{f, quality})
	}
	return r
}

func render(s inv.Snapshot, p Proposal, allowed rules) Report {
	r := base(s)
	r.Status, r.StopReason = "completed", "stop"
	r.NextChecks = append(r.NextChecks, s.Conclusion.Next)
	var selected []string
	for _, c := range p.Claims {
		selected = append(selected, c.FactKey)
	}
	// 即便提案只挑选有利证据，反证和观测缺口仍由宿主补齐。
	for _, key := range allowed.mandatory {
		if !slices.Contains(selected, key) {
			selected = append(selected, key)
		}
	}
	for _, key := range selected {
		st := allowed.statements[key]
		switch st.Kind {
		case "confirmed":
			r.Confirmed = append(r.Confirmed, st)
		case "hypothesis":
			r.Hypotheses = append(r.Hypotheses, st)
		case "counterevidence":
			r.Counterevidence = append(r.Counterevidence, st)
		case "ruled_out":
			r.RuledOut = append(r.RuledOut, st)
		case "unchecked":
			r.Unchecked = append(r.Unchecked, st)
		}
	}
	// 未检查项是本组工具的能力边界，不凭空分配证据编号。
	limit := Statement{Claim{"unchecked", "request_causality", []string{}}, "未核对单次登录请求的完整链路，无法确认根因。"}
	if s.Goal == inv.Backup {
		limit.FactKey, limit.Text = "restore_test", "未执行恢复演练，备份时效无法证明数据可恢复。"
	}
	r.Unchecked = append(r.Unchecked, limit)
	return r
}
