// Package evidence 保存本次运行中由宿主编号的工具观测。
package evidence

import "encoding/json"

// Observation 是给模型看的部分。Data 包含工具返回的 scope 和指标。
type Observation struct {
	ID   string          `json:"evidence_id"`
	Data json.RawMessage `json:"data"`
}

// Evidence 同时记住数据来自哪个工具，后续报告还需单独验证。
type Evidence struct {
	Tool string `json:"tool"`
	Observation
}
