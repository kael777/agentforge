// Package evals 在固定的本地数据上评测排障流程。只有评分器可以读取参考答案。
package evals

import (
	_ "embed"
	"encoding/json/v2"
	"errors"
	"slices"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

//go:embed cases.json
var dataset []byte

type Dataset struct {
	Version int             `json:"version"`
	Rules   map[string]Rule `json:"rules"`
	Cases   []Case          `json:"cases"`
}

// 每项断言同时要求正确的强度、证据来源和信号。E 编号随收集顺序变化。
type Rule struct {
	Kind    string            `json:"kind"`
	Sources map[string]string `json:"sources"`
}

type Case struct {
	ID        string   `json:"id"`
	Input     Input    `json:"input"`
	Stop      string   `json:"stop"`
	Verdict   string   `json:"verdict"`
	Next      string   `json:"next"`
	Required  []string `json:"required"`
	Optional  []string `json:"optional"`
	Tools     []string `json:"tools"`
	MaxModels int      `json:"max_models"`
}

type Input struct {
	Scene string   `json:"scene"`
	App   string   `json:"app"`
	Goal  inv.Goal `json:"goal"`
	Fault string   `json:"fault,omitempty"`
}

func Load() (Dataset, error) {
	var d Dataset
	if json.Unmarshal(dataset, &d, json.RejectUnknownMembers(true)) != nil || !d.valid() {
		return Dataset{}, errors.New("invalid evaluation dataset")
	}
	return d, nil
}

func (d Dataset) valid() bool {
	if d.Version != 1 || len(d.Cases) == 0 || len(d.Rules) == 0 {
		return false
	}
	tools := []string{"scrape_status", "http_overview", "route_breakdown", "error_signals", "db_pool", "backup_freshness"}
	for key, r := range d.Rules {
		if key == "" || len(r.Sources) == 0 || !slices.Contains([]string{"confirmed", "counterevidence", "ruled_out", "unchecked", "hypothesis"}, r.Kind) {
			return false
		}
		for tool, sig := range r.Sources {
			if !slices.Contains(tools, tool) || sig == "" {
				return false
			}
		}
	}
	seen := map[string]bool{}
	for _, c := range d.Cases {
		in := c.Input
		if c.ID == "" || seen[c.ID] || c.MaxModels < 0 || c.MaxModels > 6 || in.App != "shop" && in.App != "blog" ||
			in.Goal != inv.Login && in.Goal != inv.Backup ||
			!slices.Contains([]string{"pool", "counter", "gap", "429", "logs-down", "backup", "idle", "quiet"}, in.Scene) ||
			!slices.Contains([]string{"", "cycle", "forged", "injection", "offline", "cancel", "budget"}, in.Fault) {
			return false
		}
		seen[c.ID] = true
		if in.Fault == "" {
			if c.Stop != "stop" || c.Verdict == "" || c.Next == "" || len(c.Required) == 0 {
				return false
			}
		} else if c.Stop == "" || c.Stop == "stop" || c.Verdict != "" || c.Next != "" || len(c.Required)+len(c.Optional) != 0 {
			return false
		}
		for i, tool := range c.Tools {
			if !slices.Contains(tools, tool) || slices.Contains(c.Tools[:i], tool) || (in.Goal == inv.Backup) != (tool == "backup_freshness") {
				return false
			}
		}
		keys := slices.Concat(c.Required, c.Optional)
		for i, key := range keys {
			rule, ok := d.Rules[key]
			if !ok || slices.Contains(keys[:i], key) {
				return false
			}
			for t := range rule.Sources {
				if !slices.Contains(c.Tools, t) {
					return false
				}
			}
		}
	}
	return true
}
