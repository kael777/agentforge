package telemetry

// 固定低基数标签。未知的模型别名不外发，不套用课堂价目表。
func validOp(s string) bool {
	switch s {
	case "investigate", "supervisor", "plan", "specialist", "tool", "model", "report", "approval", "preflight", "loop", "other":
		return true
	}
	return false
}
func validName(op, name string) bool {
	if name == "other" {
		return true
	}
	switch op {
	case "model":
		return name == "lab-fast" || name == "lab-reasoning" || name == "lab-writer"
	case "plan", "specialist":
		switch name {
		case "supervisor", "monitor", "gateway", "application", "database", "backup":
			return true
		}
	case "tool":
		switch name {
		case "scrape_status", "http_overview", "route_breakdown", "error_signals", "db_pool", "backup_freshness":
			return true
		}
	default:
		return name == ""
	}
	return false
}
func validOutcome(s string) bool {
	switch s {
	case "ok", "stop", "completed", "plan", "delegate", "error", "deadline", "cancelled", "length", "limit",
		"model_limit", "cycle", "route_denied", "depth_limit", "no_progress", "model_error", "delegation_error",
		"repeated_id", "repeated_query",
		"tool_error", "invalid_response", "invalid_request", "scope_unavailable", "unsupported_claim", "invalid_ledger",
		"invalid_structure", "invalid_reference", "check_not_allowed", "incomplete_investigation",
		"below_min_ready", "approval_expired", "permission_denied", "human_revoked", "dry_run_only", "human_rejected",
		"stale_observation", "gateway_unavailable", "inventory_changed", "proposal_denied", "confirmation_missing":
		return true
	}
	return false
}
