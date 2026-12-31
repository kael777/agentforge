// Package report 将不可信的模型提案与本次调查的宿主证据分开校验。
package report

import (
	_ "embed"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/kael777/agentforge/backend/investigator/internal/evidence"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

var (
	ErrStructure   = errors.New("invalid_structure")
	ErrReference   = errors.New("invalid_reference")
	ErrUnsupported = errors.New("unsupported_claim")
	ErrPolicy      = errors.New("check_not_allowed")
	ErrLedger      = errors.New("invalid_ledger")
	ErrIncomplete  = errors.New("incomplete_investigation")
)

type Proposal struct {
	Claims    []Claim `json:"claims"`
	NextCheck string  `json:"next_check"`
}

type Claim struct {
	Kind        string   `json:"kind"`
	FactKey     string   `json:"fact_key"`
	EvidenceIDs []string `json:"evidence_ids"`
}

//go:embed proposal.schema.json
var schema string

func Schema() string { return schema }

var resolve = sync.OnceValues(func() (*jsonschema.Resolved, error) {
	var s jsonschema.Schema
	if err := json.Unmarshal([]byte(schema), &s); err != nil {
		return nil, err
	}
	return s.Resolve(nil)
})

const MaxProposalBytes = 2048

func decode(raw json.RawMessage) (Proposal, error) {
	var p Proposal
	// 先检查原始字节。转为 map 后两个同名键只剩一个，Schema 看不到歧义。
	if len(raw) > MaxProposalBytes || !jsontext.Value(raw).IsValid() {
		return p, ErrStructure
	}
	var value any
	contract, err := resolve()
	if err != nil || json.Unmarshal(raw, &value) != nil || contract.Validate(value) != nil || json.Unmarshal(raw, &p) != nil {
		return Proposal{}, ErrStructure
	}
	return p, nil
}

// Build 是纯校验路径，不请求模型或工具。拒绝整份提案时仍返回可展示的安全报告。
func Build(raw json.RawMessage, set []evidence.Evidence) (Report, error) {
	snap, err := inv.Replay(set)
	if err != nil {
		return fallback(inv.Snapshot{}, ErrLedger)
	}
	return build(raw, snap)
}

func build(raw json.RawMessage, snap inv.Snapshot) (Report, error) {
	if snap.Conclusion.Decision != "stop" {
		return fallback(snap, ErrIncomplete)
	}
	p, err := decode(raw)
	if err != nil {
		return fallback(snap, err)
	}
	rules := derive(snap)
	seen := make(map[string]bool)
	for _, c := range p.Claims {
		for _, id := range c.EvidenceIDs {
			if !slices.Contains(snap.Conclusion.Refs, id) {
				return fallback(snap, ErrReference)
			}
		}
		expected, ok := rules.statements[c.FactKey]
		if !ok || seen[c.FactKey] || expected.Kind != c.Kind || !sameRefs(c.EvidenceIDs, expected.EvidenceIDs) {
			return fallback(snap, ErrUnsupported)
		}
		seen[c.FactKey] = true
	}
	if p.NextCheck != rules.next {
		return fallback(snap, ErrPolicy)
	}
	return render(snap, p, rules), nil
}

// 引用没有先后顺序。Schema 已拒绝同一条断言内的重复编号。
func sameRefs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for _, id := range want {
		if !slices.Contains(got, id) {
			return false
		}
	}
	return true
}
