package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

type stubTool struct {
	definition agent.ToolDefinition
	content    string
	err        error
	called     int
}

func (s *stubTool) Definition() agent.ToolDefinition {
	return s.definition
}

func (s *stubTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	s.called++
	return s.content, s.err
}

func newStubTool(name string) *stubTool {
	return &stubTool{
		definition: agent.ToolDefinition{
			Name:        name,
			Description: "A test tool.",
			InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`),
		},
		content: `{"ok":true}`,
	}
}

func TestRegistryReturnsSortedDefinitionSnapshots(t *testing.T) {
	t.Parallel()

	second := newStubTool("second_tool")
	first := newStubTool("first_tool")
	registry, err := tools.NewRegistry(second, first)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}

	definitions := registry.Definitions()
	if len(definitions) != 2 {
		t.Fatalf("definition count = %d, want 2", len(definitions))
	}
	if definitions[0].Name != "first_tool" || definitions[1].Name != "second_tool" {
		t.Fatalf("definition order = %q, %q", definitions[0].Name, definitions[1].Name)
	}

	definitions[0].InputSchema[0] = '['
	if got := string(registry.Definitions()[0].InputSchema); !strings.HasPrefix(got, "{") {
		t.Fatalf("registry schema was mutated: %q", got)
	}
}

func TestRegistryRejectsDuplicateAndInvalidDefinitions(t *testing.T) {
	t.Parallel()

	registry, err := tools.NewRegistry(newStubTool("read_file"))
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}
	if err := registry.Register(newStubTool("read_file")); err == nil {
		t.Fatal("duplicate registration returned nil error")
	}

	invalid := newStubTool("Read-File")
	if err := registry.Register(invalid); err == nil {
		t.Fatal("invalid name registration returned nil error")
	}
}

func TestRegistryZeroValueCanRegisterTool(t *testing.T) {
	t.Parallel()

	var registry tools.Registry
	if err := registry.Register(newStubTool("read_file")); err != nil {
		t.Fatalf("register tool: %v", err)
	}
	if got := len(registry.Definitions()); got != 1 {
		t.Fatalf("definition count = %d, want 1", got)
	}
}

func TestRegistryExecutesAllowlistedTool(t *testing.T) {
	t.Parallel()

	tool := newStubTool("list_files")
	registry, err := tools.NewRegistry(tool)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}

	result, err := registry.Execute(context.Background(), agent.ToolCall{
		ID:        "call-1",
		Name:      "list_files",
		Arguments: json.RawMessage(`{"path":"."}`),
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.IsError || result.Content != `{"ok":true}` {
		t.Fatalf("tool result = %+v", result)
	}
	if tool.called != 1 {
		t.Fatalf("tool call count = %d, want 1", tool.called)
	}
}

func TestRegistryRejectsUnknownToolBeforeExecution(t *testing.T) {
	t.Parallel()

	registry, err := tools.NewRegistry()
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}

	result, err := registry.Execute(context.Background(), agent.ToolCall{
		ID:        "call-1",
		Name:      "delete_everything",
		Arguments: json.RawMessage(`{}`),
	})
	assertExecutionError(t, result, err, tools.ErrorCodeUnknownTool)
}

func TestRegistryRejectsInvalidArgumentsBeforeExecution(t *testing.T) {
	t.Parallel()

	tool := newStubTool("read_file")
	registry, err := tools.NewRegistry(tool)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}

	result, err := registry.Execute(context.Background(), agent.ToolCall{
		ID:        "call-1",
		Name:      "read_file",
		Arguments: json.RawMessage(`[]`),
	})
	assertExecutionError(t, result, err, tools.ErrorCodeInvalidArgs)
	if tool.called != 0 {
		t.Fatalf("tool call count = %d, want 0", tool.called)
	}
}

func TestRegistryKeepsInternalFailureOutOfModelResult(t *testing.T) {
	t.Parallel()

	internalErr := errors.New("secret database detail")
	tool := newStubTool("read_file")
	tool.err = internalErr
	registry, err := tools.NewRegistry(tool)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}

	result, err := registry.Execute(context.Background(), agent.ToolCall{
		ID:        "call-1",
		Name:      "read_file",
		Arguments: json.RawMessage(`{}`),
	})
	assertExecutionError(t, result, err, tools.ErrorCodeExecutionFailed)
	if !errors.Is(err, internalErr) {
		t.Fatalf("host error = %v, want wrapped internal error", err)
	}
	if strings.Contains(result.Content, internalErr.Error()) {
		t.Fatalf("model-visible result leaked internal error: %s", result.Content)
	}
}

func TestRegistryHonorsCancelledContextBeforeExecution(t *testing.T) {
	t.Parallel()

	tool := newStubTool("read_file")
	registry, err := tools.NewRegistry(tool)
	if err != nil {
		t.Fatalf("new registry: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, err := registry.Execute(ctx, agent.ToolCall{
		ID:        "call-1",
		Name:      "read_file",
		Arguments: json.RawMessage(`{}`),
	})
	assertExecutionError(t, result, err, tools.ErrorCodeCancelled)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("execution error = %v, want context.Canceled", err)
	}
	if tool.called != 0 {
		t.Fatalf("tool call count = %d, want 0", tool.called)
	}
}

func assertExecutionError(t *testing.T, result agent.ToolResult, err error, wantCode tools.ErrorCode) {
	t.Helper()
	if err == nil {
		t.Fatal("execute returned nil error")
	}
	if !result.IsError {
		t.Fatalf("result IsError = false, want true: %+v", result)
	}

	var executionErr *tools.ExecutionError
	if !errors.As(err, &executionErr) {
		t.Fatalf("execution error type = %T, want *tools.ExecutionError", err)
	}
	if executionErr.Code != wantCode {
		t.Fatalf("execution error code = %q, want %q", executionErr.Code, wantCode)
	}

	var payload struct {
		Error struct {
			Code tools.ErrorCode `json:"code"`
		} `json:"error"`
	}
	if decodeErr := json.Unmarshal([]byte(result.Content), &payload); decodeErr != nil {
		t.Fatalf("decode result content: %v", decodeErr)
	}
	if payload.Error.Code != wantCode {
		t.Fatalf("result error code = %q, want %q", payload.Error.Code, wantCode)
	}
}
