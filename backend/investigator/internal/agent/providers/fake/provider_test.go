package fake_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
)

func TestProviderReplaysToolCallThenFinalAnswer(t *testing.T) {
	t.Parallel()

	provider := fake.New(
		fake.Reply(agent.CompletionResponse{
			Message: agent.Message{
				Role: agent.RoleAssistant,
				ToolCalls: []agent.ToolCall{{
					ID:        "call-1",
					Name:      "list_files",
					Arguments: json.RawMessage(`{"path":"."}`),
				}},
			},
			FinishReason: agent.FinishReasonToolCalls,
			Usage:        agent.TokenUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15},
		}),
		fake.Reply(agent.CompletionResponse{
			Message: agent.Message{
				Role:    agent.RoleAssistant,
				Content: "The workspace contains main.go.",
			},
			FinishReason: agent.FinishReasonStop,
			Usage:        agent.TokenUsage{InputTokens: 20, OutputTokens: 7, TotalTokens: 27},
		}),
	)

	firstRequest := agent.CompletionRequest{
		Model: "fake-model",
		Messages: []agent.Message{{
			Role:    agent.RoleUser,
			Content: "Inspect this workspace.",
		}},
		Tools: []agent.ToolDefinition{{
			Name:        "list_files",
			Description: "List files in the workspace.",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
		MaxOutputTokens: 200,
	}

	firstResponse, err := provider.Complete(context.Background(), firstRequest)
	if err != nil {
		t.Fatalf("first completion: %v", err)
	}
	if firstResponse.FinishReason != agent.FinishReasonToolCalls {
		t.Fatalf("first finish reason = %q, want %q", firstResponse.FinishReason, agent.FinishReasonToolCalls)
	}
	if len(firstResponse.Message.ToolCalls) != 1 {
		t.Fatalf("first tool call count = %d, want 1", len(firstResponse.Message.ToolCalls))
	}
	if got := firstResponse.Message.ToolCalls[0].Name; got != "list_files" {
		t.Fatalf("first tool name = %q, want list_files", got)
	}

	secondRequest := agent.CompletionRequest{
		Model: firstRequest.Model,
		Messages: []agent.Message{
			firstRequest.Messages[0],
			firstResponse.Message,
			{
				Role: agent.RoleTool,
				ToolResult: &agent.ToolResult{
					ToolCallID: "call-1",
					Name:       "list_files",
					Content:    `{"files":["main.go"]}`,
				},
			},
		},
		Tools: firstRequest.Tools,
	}

	secondResponse, err := provider.Complete(context.Background(), secondRequest)
	if err != nil {
		t.Fatalf("second completion: %v", err)
	}
	if secondResponse.FinishReason != agent.FinishReasonStop {
		t.Fatalf("second finish reason = %q, want %q", secondResponse.FinishReason, agent.FinishReasonStop)
	}
	if got := secondResponse.Message.Content; got != "The workspace contains main.go." {
		t.Fatalf("final answer = %q", got)
	}

	requests := provider.Requests()
	if len(requests) != 2 {
		t.Fatalf("recorded request count = %d, want 2", len(requests))
	}
	if got := requests[1].Messages[2].ToolResult.ToolCallID; got != "call-1" {
		t.Fatalf("recorded tool call ID = %q, want call-1", got)
	}
	if remaining := provider.Remaining(); remaining != 0 {
		t.Fatalf("remaining results = %d, want 0", remaining)
	}
}

func TestProviderReturnsScriptedError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("provider unavailable")
	provider := fake.New(fake.Fail(wantErr))

	_, err := provider.Complete(context.Background(), agent.CompletionRequest{})
	if !errors.Is(err, wantErr) {
		t.Fatalf("completion error = %v, want %v", err, wantErr)
	}
}

func TestProviderRejectsCallsAfterScriptIsExhausted(t *testing.T) {
	t.Parallel()

	provider := fake.New()

	_, err := provider.Complete(context.Background(), agent.CompletionRequest{})
	if !errors.Is(err, fake.ErrScriptExhausted) {
		t.Fatalf("completion error = %v, want %v", err, fake.ErrScriptExhausted)
	}
}

func TestProviderHonorsCancelledContextWithoutConsumingResult(t *testing.T) {
	t.Parallel()

	provider := fake.New(fake.Reply(agent.CompletionResponse{}))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := provider.Complete(ctx, agent.CompletionRequest{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("completion error = %v, want %v", err, context.Canceled)
	}
	if remaining := provider.Remaining(); remaining != 1 {
		t.Fatalf("remaining results = %d, want 1", remaining)
	}
	if got := len(provider.Requests()); got != 0 {
		t.Fatalf("recorded request count = %d, want 0", got)
	}
}

func TestProviderRecordsDefensiveRequestCopy(t *testing.T) {
	t.Parallel()

	provider := fake.New(fake.Reply(agent.CompletionResponse{}))
	request := agent.CompletionRequest{
		Messages: []agent.Message{{Role: agent.RoleUser, Content: "original"}},
		Tools: []agent.ToolDefinition{{
			Name:        "read_file",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		}},
	}

	if _, err := provider.Complete(context.Background(), request); err != nil {
		t.Fatalf("completion: %v", err)
	}
	request.Messages[0].Content = "mutated"
	request.Tools[0].InputSchema[0] = '['

	recorded := provider.Requests()
	if got := recorded[0].Messages[0].Content; got != "original" {
		t.Fatalf("recorded content = %q, want original", got)
	}
	if got := string(recorded[0].Tools[0].InputSchema); got != `{"type":"object"}` {
		t.Fatalf("recorded schema = %q", got)
	}
}
