package tools

import (
	"encoding/json"
	"fmt"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

// ErrorCode is a stable machine-readable tool failure category.
type ErrorCode string

const (
	ErrorCodeInvalidToolCall ErrorCode = "invalid_tool_call"
	ErrorCodeUnknownTool     ErrorCode = "unknown_tool"
	ErrorCodeInvalidArgs     ErrorCode = "invalid_arguments"
	ErrorCodePathDenied      ErrorCode = "path_denied"
	ErrorCodePathNotFound    ErrorCode = "path_not_found"
	ErrorCodeExecutionFailed ErrorCode = "execution_failed"
	ErrorCodeCancelled       ErrorCode = "cancelled"
)

// ExecutionError keeps a safe message for the model and an optional internal
// cause for logs and tests.
type ExecutionError struct {
	Code    ErrorCode
	Message string
	Cause   error
}

// NewExecutionError creates a structured tool execution error.
func NewExecutionError(code ErrorCode, message string, cause error) *ExecutionError {
	return &ExecutionError{Code: code, Message: message, Cause: cause}
}

func (e *ExecutionError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message == "" {
		return string(e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap exposes the internal cause to errors.Is and errors.As without putting
// it in the model-visible ToolResult.
func (e *ExecutionError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

type errorEnvelope struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

func failedResult(call agent.ToolCall, executionErr *ExecutionError) agent.ToolResult {
	payload, _ := json.Marshal(errorEnvelope{Error: errorDetail{
		Code:    executionErr.Code,
		Message: executionErr.Message,
	}})
	return agent.ToolResult{
		ToolCallID: call.ID,
		Name:       call.Name,
		Content:    string(payload),
		IsError:    true,
	}
}
