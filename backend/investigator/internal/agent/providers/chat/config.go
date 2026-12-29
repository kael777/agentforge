// Package chat 将 AgentForge 的一轮请求转换为 Chat Completions 协议。
package chat

import (
	"errors"
	"net/http"
	"net/netip"
	"os"
	"strings"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
)

type Vendor string

const (
	OpenAI   Vendor = "openai"
	DeepSeek Vendor = "deepseek"
)

var ErrMissingKey = errors.New("chat: missing API key for the selected provider")

type config struct {
	origin, path, keyEnv string
}

func settings(v Vendor) (config, error) {
	switch v {
	case DeepSeek:
		return config{"https://api.deepseek.com", "", "DEEPSEEK_API_KEY"}, nil
	case OpenAI:
		return config{"https://api.openai.com", "/v1", "OPENAI_API_KEY"}, nil
	default:
		return config{}, errors.New("chat: unsupported provider")
	}
}

// New 仅在用户主动选择云端后调用。地址和凭据来自同一项配置。
func New(v Vendor) (*Provider, error) {
	cfg, err := settings(v)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(os.Getenv(cfg.keyEnv))
	if key == "" {
		return nil, ErrMissingKey
	}
	return newProvider(v, cfg.origin+cfg.path, key), nil
}

// NewLocal 只接受本机测试服务器，固定使用占位凭据，不读取任何云端 API Key。
func NewLocal(v Vendor, origin string) (*Provider, error) {
	cfg, err := settings(v)
	if err != nil {
		return nil, err
	}
	host, ok := strings.CutPrefix(origin, "http://")
	addr, err := netip.ParseAddrPort(host)
	if !ok || err != nil || !addr.Addr().IsLoopback() || addr.Addr().Zone() != "" || addr.Port() == 0 {
		return nil, errors.New("chat: expected loopback HTTP server")
	}
	return newProvider(v, origin+cfg.path, "local-placeholder", option.WithUnsafeAllowHTTP()), nil
}

func newProvider(v Vendor, base, key string, extra ...option.RequestOption) *Provider {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// 直接构造 Chat 服务，避免自动继承 OPENAI_BASE_URL、其他凭据和自定义头。
	opts := []option.RequestOption{
		option.WithBaseURL(base),
		option.WithAPIKey(key),
		option.WithHTTPClient(client),
		// 重试预算归宿主管理，429 等错误留给调用者处理。
		option.WithMaxRetries(0),
	}
	return &Provider{vendor: v, service: openai.NewChatCompletionService(append(opts, extra...)...)}
}
