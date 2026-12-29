package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

var toolNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

type registration struct {
	tool       Tool
	definition agent.ToolDefinition
}

// Registry owns the allowlist of tools visible to an agent run.
type Registry struct {
	mu    sync.RWMutex
	tools map[string]registration
}

// NewRegistry creates a registry and validates every initial tool.
func NewRegistry(initial ...Tool) (*Registry, error) {
	registry := &Registry{tools: make(map[string]registration, len(initial))}
	for _, tool := range initial {
		if err := registry.Register(tool); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

// Register adds one tool. Names are unique and definitions are snapshotted so
// later caller mutations cannot change the advertised contract.
func (r *Registry) Register(tool Tool) error {
	if tool == nil {
		return errors.New("register tool: tool is nil")
	}

	definition := cloneDefinition(tool.Definition())
	if err := validateDefinition(definition); err != nil {
		return fmt.Errorf("register tool: %w", err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = make(map[string]registration)
	}
	if _, exists := r.tools[definition.Name]; exists {
		return fmt.Errorf("register tool: duplicate name %q", definition.Name)
	}
	r.tools[definition.Name] = registration{tool: tool, definition: definition}
	return nil
}

// Definitions returns a stable, alphabetically sorted snapshot for provider
// requests.
func (r *Registry) Definitions() []agent.ToolDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()

	definitions := make([]agent.ToolDefinition, 0, len(r.tools))
	for _, entry := range r.tools {
		definitions = append(definitions, cloneDefinition(entry.definition))
	}
	sort.Slice(definitions, func(i, j int) bool {
		return definitions[i].Name < definitions[j].Name
	})
	return definitions
}

// Execute validates a model ToolCall and invokes only a registered tool. The
// returned ToolResult is always safe to send back to the model. The separate
// error retains the internal cause for host-side logging.
func (r *Registry) Execute(ctx context.Context, call agent.ToolCall) (agent.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		executionErr := NewExecutionError(ErrorCodeCancelled, "tool execution was cancelled", err)
		return failedResult(call, executionErr), executionErr
	}
	if strings.TrimSpace(call.ID) == "" || !toolNamePattern.MatchString(call.Name) {
		executionErr := NewExecutionError(ErrorCodeInvalidToolCall, "tool call requires a valid id and name", nil)
		return failedResult(call, executionErr), executionErr
	}

	r.mu.RLock()
	entry, exists := r.tools[call.Name]
	r.mu.RUnlock()
	if !exists {
		executionErr := NewExecutionError(ErrorCodeUnknownTool, fmt.Sprintf("tool %q is not registered", call.Name), nil)
		return failedResult(call, executionErr), executionErr
	}
	if err := ValidateArguments(call.Arguments); err != nil {
		executionErr := asExecutionError(err, ErrorCodeInvalidArgs, "tool arguments are invalid")
		return failedResult(call, executionErr), executionErr
	}

	content, err := entry.tool.Execute(ctx, cloneJSON(call.Arguments))
	if err != nil {
		executionErr := normalizeToolError(call.Name, err)
		return failedResult(call, executionErr), executionErr
	}
	if err := ctx.Err(); err != nil {
		executionErr := NewExecutionError(ErrorCodeCancelled, "tool execution was cancelled", err)
		return failedResult(call, executionErr), executionErr
	}

	return agent.ToolResult{
		ToolCallID: call.ID,
		Name:       call.Name,
		Content:    content,
	}, nil
}

func validateDefinition(definition agent.ToolDefinition) error {
	if !toolNamePattern.MatchString(definition.Name) {
		return fmt.Errorf("name %q must match %s", definition.Name, toolNamePattern)
	}
	if strings.TrimSpace(definition.Description) == "" {
		return errors.New("description is required")
	}

	var schema map[string]json.RawMessage
	if err := json.Unmarshal(definition.InputSchema, &schema); err != nil || schema == nil {
		return errors.New("input schema must be a valid JSON object")
	}
	var schemaType string
	if err := json.Unmarshal(schema["type"], &schemaType); err != nil || schemaType != "object" {
		return errors.New(`input schema must declare type "object"`)
	}
	return nil
}

func normalizeToolError(name string, err error) *ExecutionError {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return NewExecutionError(ErrorCodeCancelled, "tool execution was cancelled", err)
	}
	return asExecutionError(err, ErrorCodeExecutionFailed, fmt.Sprintf("tool %q execution failed", name))
}

func asExecutionError(err error, code ErrorCode, safeMessage string) *ExecutionError {
	var executionErr *ExecutionError
	if errors.As(err, &executionErr) {
		return executionErr
	}
	return NewExecutionError(code, safeMessage, err)
}

func cloneDefinition(definition agent.ToolDefinition) agent.ToolDefinition {
	definition.InputSchema = cloneJSON(definition.InputSchema)
	return definition
}

func cloneJSON(value []byte) []byte {
	return append([]byte(nil), value...)
}
