// Package evidence 保存本次运行中由宿主编号的工具观测。
package evidence

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// Observation 是给模型看的部分。Data 包含工具返回的 scope 和指标。
type Observation struct {
	ID   string          `json:"evidence_id"`
	Data json.RawMessage `json:"data"`
}

// Evidence 同时记住数据来自哪个工具，后续报告还需单独验证。
type Evidence struct {
	RunID string `json:"-"` // 宿主账本的归属标记，不进入模型消息或工具数据。
	Tool  string `json:"tool"`
	Observation
}

// 解析时用指针区别“明确报告 0”和“缺失或 null”。只有前者是观测。
func validCounts(part, total *int) bool {
	return part != nil && total != nil && *part >= 0 && *part <= *total
}

// MetricSummary 只从已知的只读指标生成简短描述，保留原始观测窗口。
func (o Observation) MetricSummary(tool string) (ops.Scope, string, error) {
	switch tool {
	case "http_overview":
		var data struct {
			Scope ops.Scope `json:"scope"`
			API   struct {
				Requests  *int `json:"requests"`
				Errors5xx *int `json:"errors_5xx"`
			} `json:"api"`
		}
		if err := json.Unmarshal(o.Data, &data); err != nil {
			return ops.Scope{}, "", err
		}
		if !validCounts(data.API.Errors5xx, data.API.Requests) {
			return ops.Scope{}, "", errors.New("无效的 API 请求计数")
		}
		return data.Scope, fmt.Sprintf("API 共 %d 次请求，%d 次 5xx", *data.API.Requests, *data.API.Errors5xx), nil
	case "scrape_status":
		type sample struct {
			Observed *int `json:"observed"`
			Expected *int `json:"expected"`
		}
		var data struct {
			Scope     ops.Scope `json:"scope"`
			Instances sample    `json:"instances"`
			Gateways  sample    `json:"gateways"`
		}
		if err := json.Unmarshal(o.Data, &data); err != nil {
			return ops.Scope{}, "", err
		}
		i, g := data.Instances, data.Gateways
		if !validCounts(i.Observed, i.Expected) || !validCounts(g.Observed, g.Expected) {
			return ops.Scope{}, "", errors.New("无效的采样计数")
		}
		return data.Scope, fmt.Sprintf("采样覆盖，实例 %d/%d，网关 %d/%d", *i.Observed, *i.Expected, *g.Observed, *g.Expected), nil
	default:
		return ops.Scope{}, "", errors.New("unknown metrics tool")
	}
}
