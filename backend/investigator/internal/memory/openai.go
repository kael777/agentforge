package memory

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
)

// OpenAI 由调用方显式提供 SDK 服务和模型名。课堂 CLI 不启用它。
type OpenAI struct {
	Service openai.EmbeddingService
	Model   string
}

func (e OpenAI) Space() string { return "openai:" + e.Model }

func (e OpenAI) Embed(ctx context.Context, text string) ([]float64, error) {
	if strings.TrimSpace(e.Model) == "" || strings.TrimSpace(text) == "" {
		return nil, errors.New("缺少嵌入模型或文本")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	response, err := e.Service.New(ctx, openai.EmbeddingNewParams{
		Model:          e.Model,
		Input:          openai.EmbeddingNewParamsInputUnion{OfString: openai.String(text)},
		EncodingFormat: openai.EmbeddingNewParamsEncodingFormatFloat,
	}, option.WithMaxRetries(0))
	if err != nil {
		return nil, err
	}
	if response == nil || response.Model != e.Model || len(response.Data) != 1 || response.Data[0].Index != 0 {
		return nil, errors.New("嵌入响应与请求不匹配")
	}
	vector := response.Data[0].Embedding.OfFloatArray
	if _, ok := Cosine(vector, vector); !ok {
		return nil, errors.New("嵌入向量无效")
	}
	return vector, nil
}
