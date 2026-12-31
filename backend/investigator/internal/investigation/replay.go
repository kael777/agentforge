package investigation

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"reflect"
	"slices"

	"github.com/kael777/agentforge/backend/investigator/internal/evidence"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// Snapshot 是对本地账本的只读复算。外发时只取读数和事实，不公开完整 Scope。
type Snapshot struct {
	RunID      string
	Goal       Goal
	Scope      ops.Scope
	Readings   []json.RawMessage
	Facts      []Fact
	Conclusion Assessment
}

func (s Snapshot) Matches(r Report) bool {
	return s.RunID != "" && s.RunID == r.RunID && s.Goal == r.Goal && sameScope(s.Scope, r.Scope)
}

// 编码回相同的工具契约后比较键和值。避免缺失值或 null 被 Go 的零值掩盖。
// Format 排序对象字段并拒绝重复键，保留整数精度。输入的字节由调用方持有。
func decodeReading(data []byte, dst any, public bool) bool {
	if json.Unmarshal(data, dst) != nil {
		return false
	}
	expected, err := json.Marshal(dst)
	if err != nil {
		return false
	}
	if public {
		expected, err = redact(expected)
		if err != nil {
			return false
		}
	}
	a, b := jsontext.Value(data).Clone(), jsontext.Value(expected)
	order := jsontext.ReorderRawObjects(true)
	return a.Format(order) == nil && b.Format(order) == nil && bytes.Equal(a, b)
}

// redact 只处理通过工具契约校验的读数。采样报告保留覆盖率，丢弃缺采的主机名。
func redact(data []byte) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return nil, errTool
	}
	delete(fields, "scope")
	if _, coverage := fields["instances"]; coverage {
		for _, k := range []string{"instances", "gateways"} {
			var sample ops.Sampling
			if json.Unmarshal(fields[k], &sample) != nil {
				return nil, errTool
			}
			sample.Missing = nil
			fields[k], _ = json.Marshal(sample)
		}
	}
	return json.Marshal(fields)
}

func (s *observations) permits(goal Goal, tool string) bool {
	// 两项基线可能同批返回。进入下一轮前必须通过完整基线复核。
	if tool == "route_breakdown" && s.review(goal).Decision != "replan" {
		return false
	}
	_, allowed := s.allowedSteps(goal)
	_, ok := allowed[tool]
	return ok && s.signal(tool) == ""
}

// Replay 只读取宿主保存的 Evidence。按原顺序恢复依赖，禁止跨调查、跨范围拼接。
func Replay(set []evidence.Evidence) (Snapshot, error) {
	var snap Snapshot
	if len(set) == 0 || len(set) > 5 || set[0].RunID == "" || len(set[0].Data) > maxResult {
		return snap, errTool
	}
	var header struct{ Scope ops.Scope }
	if json.Unmarshal(set[0].Data, &header) != nil {
		return snap, errTool
	}
	scope := header.Scope
	if _, err := ops.ParseTarget(scope.Target); err != nil || !ops.ValidResourceName(scope.Service) || scope.StartUTC.IsZero() || scope.EndUTC.Sub(scope.StartUTC) != incidentWindow || len(scope.InstanceIDs) == 0 || len(scope.GatewayIDs) == 0 {
		return snap, errTool
	}
	snap.RunID, snap.Scope, snap.Goal = set[0].RunID, scope, Login
	if set[0].Tool == "backup_freshness" {
		snap.Goal = Backup
	}
	s := observations{book: ledger{scope: scope, runID: snap.RunID}}
	for i, e := range set {
		if e.RunID != snap.RunID || e.ID != fmt.Sprintf("E%03d", i+1) || len(e.Data) > maxResult || !s.permits(snap.Goal, e.Tool) || s.accept(e.Tool, string(e.Data), nil) != nil {
			return Snapshot{}, errTool
		}
		reading, err := redact(e.Data)
		if err != nil {
			return Snapshot{}, errTool
		}
		snap.Readings = append(snap.Readings, reading)
	}
	snap.Facts, snap.Conclusion = s.facts, s.review(snap.Goal)
	return snap, nil
}

// VerifyReadings 在没有主机清单的接收端复算数字、事实、引用分组及整段结论。
// 只能检查发送方提供的数据是否自洽，无法证明远端指标源本身可信。
func VerifyReadings(goal Goal, readings []json.RawMessage, facts []Fact, claim Assessment) bool {
	if goal != Login && goal != Backup || len(facts) == 0 || len(facts) > 5 || len(readings) != len(facts) || claim.Decision != "stop" {
		return false
	}
	var s observations
	for i, r := range readings {
		tool := facts[i].Tool
		if len(r) > maxResult || !s.permits(goal, tool) {
			return false
		}
		f, err := s.derive(tool, r, true)
		if err != nil {
			return false
		}
		f.ID = fmt.Sprintf("E%03d", i+1)
		s.facts = append(s.facts, f)
	}
	return slices.Equal(s.facts, facts) && reflect.DeepEqual(s.review(goal), claim)
}
