package tools

import (
	"context"
	"encoding/json"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

// Tool exposes one allowlisted capability to the agent.
type Tool interface {
	Definition() agent.ToolDefinition
	Execute(ctx context.Context, arguments json.RawMessage) (string, error)
}
