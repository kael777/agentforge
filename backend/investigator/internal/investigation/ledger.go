package investigation

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/kael777/agentforge/backend/investigator/internal/evidence"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// ledger 只存已经验证且可完整回填的结果。每次 Run 从 E001 开始。
type ledger struct {
	runID string
	scope ops.Scope
	items []evidence.Evidence
	size  int
}

func (b *ledger) add(tool, content string) (string, error) {
	if len(content) > maxResult {
		return "", errLimit
	}
	var payload struct{ Scope ops.Scope }
	if json.Unmarshal([]byte(content), &payload) != nil || !sameScope(b.scope, payload.Scope) {
		return "", errTool
	}
	obs := evidence.Observation{ID: fmt.Sprintf("E%03d", len(b.items)+1), Data: json.RawMessage(content)}
	body, err := json.Marshal(obs)
	if err != nil {
		return "", errTool
	}
	if len(body) > maxResult || b.size+len(body) > maxEvidence {
		return "", errLimit
	}
	b.items = append(b.items, evidence.Evidence{RunID: b.runID, Tool: tool, Observation: obs})
	b.size += len(body)
	return string(body), nil
}

func sameScope(a, b ops.Scope) bool {
	return a.Target == b.Target && a.Service == b.Service && a.Revision == b.Revision &&
		a.StartUTC.Equal(b.StartUTC) && a.EndUTC.Equal(b.EndUTC) &&
		slices.Equal(a.InstanceIDs, b.InstanceIDs) && slices.Equal(a.GatewayIDs, b.GatewayIDs)
}
