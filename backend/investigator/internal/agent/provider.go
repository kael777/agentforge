package agent

import "context"

// LLMProvider completes one model turn. Implementations translate the
// provider-neutral request and response types to a concrete model API.
type LLMProvider interface {
	Complete(ctx context.Context, request CompletionRequest) (CompletionResponse, error)
}
