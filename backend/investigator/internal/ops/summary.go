package ops

import "fmt"

// ReadinessHealth 只描述一个服务的副本就绪情况，不包含网关、流量或发布决策。
type ReadinessHealth string

const (
	HealthHealthy   ReadinessHealth = "healthy"
	HealthDegraded  ReadinessHealth = "degraded"
	HealthUnhealthy ReadinessHealth = "unhealthy"
	HealthUnknown   ReadinessHealth = "unknown"
)

// ReadinessSummary 的分母来自清单，Observed 只计有明确就绪结论的实例。
type ReadinessSummary struct {
	Expected    int             `json:"expected"`
	Observed    int             `json:"observed"`
	Ready       int             `json:"ready"`
	NotReady    int             `json:"not_ready"`
	Unknown     int             `json:"unknown"`
	MinReady    int             `json:"min_ready"`
	Health      ReadinessHealth `json:"health"`
	NotReadyIDs []string        `json:"not_ready_ids,omitempty"`
	UnknownIDs  []string        `json:"unknown_ids,omitempty"`
}

// SummarizeReadiness 汇总同一服务、同一批次已完成时效校验的结果。
// 调用方先限定授权范围。实例 ID 在不同服务之间可以重复。
func SummarizeReadiness(expectedIDs []string, rows []InstanceReadiness, minReady int) (ReadinessSummary, error) {
	if minReady < 1 || minReady > len(expectedIDs) {
		return ReadinessSummary{}, fmt.Errorf("invalid min_ready %d for %d instances", minReady, len(expectedIDs))
	}

	// 1. 先登记应有的成员。空字符串仅表示暂未收到这一项。
	states := make(map[string]ReadinessState, len(expectedIDs))
	for _, id := range expectedIDs {
		if !ValidResourceName(id) {
			return ReadinessSummary{}, fmt.Errorf("invalid instance id %q", id)
		}
		if _, exists := states[id]; exists {
			return ReadinessSummary{}, fmt.Errorf("duplicate expected instance id %q", id)
		}
		states[id] = ""
	}

	// 2. 同一实例的相同结论只算一次。结论冲突时保留未知，不取最后一条。
	for _, row := range rows {
		previous, expected := states[row.InstanceID]
		if !expected {
			return ReadinessSummary{}, fmt.Errorf("unexpected instance id %q", row.InstanceID)
		}
		state := row.Result.State
		at := row.Result.ObservedAt
		if row.Err != nil || !state.Valid() || at == nil || at.IsZero() {
			state = ReadinessUnknown
		}
		if previous != "" && previous != state {
			state = ReadinessUnknown
		}
		states[row.InstanceID] = state
	}

	// 3. 工作协程已经退出，只有调用方写汇总。按清单顺序保留异常实例。
	s := ReadinessSummary{Expected: len(expectedIDs), MinReady: minReady}
	for _, id := range expectedIDs {
		switch states[id] {
		case ReadinessReady:
			s.Ready++
		case ReadinessNotReady:
			s.NotReadyIDs = append(s.NotReadyIDs, id)
		default:
			s.UnknownIDs = append(s.UnknownIDs, id)
		}
	}
	s.NotReady = len(s.NotReadyIDs)
	s.Unknown = len(s.UnknownIDs)
	s.Observed = s.Ready + s.NotReady
	s.Health = s.health()
	return s, nil
}

func (s ReadinessSummary) health() ReadinessHealth {
	switch {
	case s.Ready+s.Unknown < s.MinReady:
		// 即使未知实例都就绪，仍无法达到下限。
		return HealthUnhealthy
	case s.Unknown > 0:
		return HealthUnknown
	case s.NotReady > 0:
		return HealthDegraded
	default:
		return HealthHealthy
	}
}
