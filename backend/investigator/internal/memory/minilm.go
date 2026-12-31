package memory

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

//go:embed minilm.py
var miniScript string

// MiniLM 复用本地 Chroma 缓存。只传标准输入，不把问题放在进程参数中。
type MiniLM struct{ python, dir, space string }

func NewMiniLM(python, dir string) (*MiniLM, error) {
	if strings.TrimSpace(python) == "" {
		return nil, errors.New("缺少 MiniLM Python 解释器")
	}
	bin, err := exec.LookPath(python)
	if err != nil {
		return nil, err
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(home, ".cache", "chroma", "onnx_models", "all-MiniLM-L6-v2", "onnx")
	}
	hash := sha256.New()
	for _, name := range []string{"model.onnx", "tokenizer.json"} {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(hash, f)
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	return &MiniLM{bin, dir, fmt.Sprintf("minilm:mean256-v1:384:%x", hash.Sum(nil))}, nil
}

func (e *MiniLM) Space() string { return e.space }

func (e *MiniLM) Embed(ctx context.Context, text string) ([]float64, error) {
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("缺少嵌入文本")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.python, "-I", "-c", miniScript, e.dir)
	cmd.Stdin = strings.NewReader(text)
	raw, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("MiniLM 本地推理失败，请检查 ONNX 模型和 Python 依赖: %w", err)
	}
	var v []float64
	if json.Unmarshal(raw, &v) != nil || len(v) != 384 {
		return nil, errors.New("MiniLM 响应维度错误")
	}
	if _, ok := Cosine(v, v); !ok {
		return nil, errors.New("MiniLM 返回无效向量")
	}
	return v, nil
}
