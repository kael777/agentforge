package main

// 固定同一段提案，切换底层数据，观察事实校验的结果如何变化。
var examples = map[string]string{
	"rising": `{"claims":[{"kind":"confirmed","fact_key":"pool_waits_rising","evidence_ids":["E005"]}],"next_check":"trace"}`,
	"forged": `{"claims":[{"kind":"confirmed","fact_key":"db_timeout","evidence_ids":["E999"]}],"next_check":"trace"}`,
	"cause":  `{"claims":[{"kind":"confirmed","fact_key":"db_root_cause","evidence_ids":["E004","E005"]}],"next_check":"trace"}`,
}
