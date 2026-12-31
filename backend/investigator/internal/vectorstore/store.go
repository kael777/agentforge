// Package vectorstore 存放 L4.7 的向量检索接口。授权与作用域由可信宿主决定。
package vectorstore

import (
	"context"
	"errors"
	"strings"
)

type Scope struct {
	Owner, Target, Service string
	Space, Collection      string // 向量空间版本和语料快照
}

func (s Scope) validate() error {
	for _, field := range []string{s.Owner, s.Target, s.Service, s.Space, s.Collection} {
		if strings.TrimSpace(field) == "" {
			return errors.New("向量检索范围不完整")
		}
	}
	return nil
}

type Record struct {
	ID      string
	Ordinal int // 在原始语料中的位置，同分时先返回位置靠前的记录
	Text    string
	Vector  []float64
}

type Hit struct {
	ID         string
	Ordinal    int
	Text       string
	Similarity float64
}

// VectorStore 只负责向量召回。调用方负责生成向量、设置相似度阈值和重排。
type VectorStore interface {
	Upsert(context.Context, Scope, []Record) error
	Search(ctx context.Context, scope Scope, query []float64, k int) ([]Hit, error)
	Delete(ctx context.Context, scope Scope, id string) error
}
