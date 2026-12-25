package l0

import (
	"context"
	"errors"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

// YourTurn 是你的 L0 练习。只改这个函数，完成后移除未使用的 errors 导入。
func YourTurn(ctx context.Context, model agent.LLMProvider, question string) (agent.CompletionResponse, error) {
	// TODO 1. 构造一条用户消息，保留传入的问题。
	// TODO 2. 声明无参数工具 http_overview，输入必须是空对象。
	// TODO 3. 用传入的 ctx 和 model 完成一轮，原样返回响应和错误。
	return agent.CompletionResponse{}, errors.New("请先完成 lessons/l0/exercise.go 中的 YourTurn")
}
