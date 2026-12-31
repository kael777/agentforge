package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/memory"
	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
)

const storeTimeout = 90 * time.Second

// 适配器只接收有向量的资料。题目、相关性标签、重排逻辑都留在 Go 中。
type backend struct {
	name string
	open func(context.Context, []vectorstore.Record) (memory.DenseSearch, func() error, error)
}

func postgresBackend(secret string) backend {
	return backend{"pg", func(ctx context.Context, docs []vectorstore.Record) (memory.DenseSearch, func() error, error) {
		db, err := vectorstore.OpenLab(ctx, secret)
		if err != nil {
			return nil, nil, err
		}
		search, err := indexPostgres(ctx, db, docs)
		if err != nil {
			db.Close()
			return nil, nil, err
		}
		return search, func() error { db.Close(); return nil }, nil
	}}
}

func indexPostgres(ctx context.Context, store vectorstore.VectorStore, docs []vectorstore.Record) (memory.DenseSearch, error) {
	// 同一批文档反复评测不产生重复行，改过的语料另存一份快照。
	raw, err := json.Marshal(docs)
	if err != nil {
		return nil, err
	}
	scope := vectorstore.Scope{Owner: "student", Target: "demo/shop", Service: "api", Space: memory.Metrics{}.Space(),
		Collection: fmt.Sprintf("l46-%x", sha256.Sum256(raw))}
	if err := store.Upsert(ctx, scope, docs); err != nil {
		return nil, err
	}
	ids := make(map[int]string, len(docs))
	for _, d := range docs {
		ids[d.Ordinal] = d.ID
	}
	return func(ctx context.Context, v []float64, k int) ([]memory.Neighbor, error) {
		hits, err := store.Search(ctx, scope, v, k)
		if err != nil {
			return nil, err
		}
		out := make([]memory.Neighbor, 0, len(hits))
		for _, h := range hits {
			if id, ok := ids[h.Ordinal]; !ok || id != h.ID {
				return nil, errors.New("pgvector 返回了快照外的文档")
			}
			out = append(out, memory.Neighbor{Index: h.Ordinal, Score: h.Similarity})
		}
		return out, nil
	}, nil
}

//go:embed chroma.py
var chromaScript string

// 每轮实验只启动一次 Python。用 JSON Lines 交换向量和命中，避免引入第二套评分逻辑。
func chromaBackend(python string) backend {
	return backend{"chroma", func(ctx context.Context, docs []vectorstore.Record) (memory.DenseSearch, func() error, error) {
		cmd := exec.CommandContext(ctx, python, "-I", "-u", "-c", chromaScript)
		cmd.Stderr = os.Stderr
		in, err := cmd.StdinPipe()
		if err != nil {
			return nil, nil, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			in.Close()
			return nil, nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, nil, err
		}
		finish := func() error { return errors.Join(in.Close(), cmd.Wait()) }
		send, receive := json.NewEncoder(in), json.NewDecoder(out)
		if err := send.Encode(docs); err != nil {
			return nil, nil, errors.Join(err, finish())
		}
		var count int
		if err := receive.Decode(&count); err != nil || count != len(docs) {
			return nil, nil, errors.Join(errors.New("Chroma 导入失败，请检查 Python 环境"), err, finish())
		}
		search := func(ctx context.Context, v []float64, k int) ([]memory.Neighbor, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := send.Encode([]any{v, k}); err != nil {
				return nil, err
			}
			var hits []memory.Neighbor
			err := receive.Decode(&hits)
			return hits, err
		}
		return search, finish, nil
	}}
}
