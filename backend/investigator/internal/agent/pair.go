package agent

import "strings"

// MatchesToolResult 检查 L2 的单次配对。工具名表明动作，ID 标识哪一次申请。
func (m Message) MatchesToolResult(result ToolResult) bool {
	if m.Role != RoleAssistant || m.ToolResult != nil || len(m.ToolCalls) != 1 {
		return false
	}
	call := m.ToolCalls[0]
	return strings.TrimSpace(call.ID) != "" && call.ID == result.ToolCallID &&
		call.Name != "" && call.Name == result.Name && strings.TrimSpace(result.Content) != ""
}
