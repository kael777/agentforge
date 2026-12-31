package vectorstore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pgvector/pgvector-go"
)

type Postgres struct{ pool *pgxpool.Pool }

var _ VectorStore = (*Postgres)(nil)

// OpenLab 只连接独立课堂容器，不接收应用 DSN。
func OpenLab(ctx context.Context, passwordFile string) (*Postgres, error) {
	db, err := LabPool(ctx, passwordFile)
	if err != nil {
		return nil, err
	}
	if err := db.pool.Ping(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("无法连接本机实验库: %w", err)
	}
	return db, nil
}

// LabPool 延迟建连，Postgres 暂时不可用时仍能打开 SQLite 会话。
func LabPool(ctx context.Context, passwordFile string) (*Postgres, error) {
	password, err := os.ReadFile(passwordFile)
	if err != nil {
		return nil, fmt.Errorf("请先按 cmd/l4/pgvector.md 启动实验库: %w", err)
	}
	cfg, err := pgxpool.ParseConfig("host=127.0.0.1 port=55447 dbname=agentforge_l47 user=af_eval sslmode=disable connect_timeout=4 pool_max_conns=4")
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.Password = strings.TrimSpace(string(password))
	if cfg.ConnConfig.Password == "" {
		return nil, errors.New("实验库密码为空")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Postgres{pool}, nil
}

func (db *Postgres) Close() { db.pool.Close() }

// pgvector 的 vector(5) 使用 float32。转换后再检查，防止溢出或退化成零向量。
func vector(v []float64) (pgvector.Vector, error) {
	if len(v) != 5 {
		return pgvector.Vector{}, errors.New("需要 5 维向量")
	}
	return embedding(v)
}

// ValidEmbedding 用与实际投递相同的 float32 规则校验，避免单条坏数据破坏整页对账。
func ValidEmbedding(v []float64) bool {
	_, err := embedding(v)
	return err == nil
}

func embedding(v []float64) (pgvector.Vector, error) {
	if len(v) == 0 || len(v) > 16000 {
		return pgvector.Vector{}, errors.New("向量维度无效")
	}
	values := make([]float32, len(v))
	var norm2 float32
	for i, x := range v {
		values[i] = float32(x)
		norm2 += values[i] * values[i]
	}
	if !(norm2 > 0 && norm2 <= math.MaxFloat32) {
		return pgvector.Vector{}, errors.New("向量范数无效")
	}
	return pgvector.NewVector(values), nil
}

func (db *Postgres) Upsert(ctx context.Context, s Scope, docs []Record) error {
	if err := s.validate(); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		for _, doc := range docs {
			if strings.TrimSpace(doc.ID) == "" || strings.TrimSpace(doc.Text) == "" || doc.Ordinal < 0 {
				return errors.New("文档 ID、正文或位置无效")
			}
			v, err := vector(doc.Vector)
			if err != nil {
				return fmt.Errorf("文档 %q: %w", doc.ID, err)
			}
			_, err = tx.Exec(ctx, `INSERT INTO chunks
                (owner_id,target,service,space,collection,doc_id,ordinal,body,embedding)
                VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::vector)
                ON CONFLICT (owner_id,target,service,space,collection,doc_id)
                DO UPDATE SET ordinal=EXCLUDED.ordinal,body=EXCLUDED.body,embedding=EXCLUDED.embedding`,
				s.Owner, s.Target, s.Service, s.Space, s.Collection, doc.ID, doc.Ordinal, doc.Text, v.String())
			if err != nil {
				return err
			}
		}
		return nil
	})
}

const scopeFilter = `owner_id=$1 AND target=$2 AND service=$3 AND space=$4 AND collection=$5`

func (db *Postgres) Search(ctx context.Context, s Scope, query []float64, k int) ([]Hit, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	if k < 1 {
		return nil, errors.New("k 必须为正数")
	}
	v, err := vector(query)
	if err != nil {
		return nil, err
	}
	// 实验表没有近似索引。限定范围后精确排序，距离越小越近。
	rows, err := db.pool.Query(ctx, `SELECT doc_id, ordinal, body, 1 - (embedding <=> $6::vector)
        FROM chunks WHERE `+scopeFilter+`
        ORDER BY embedding <=> $6::vector, ordinal, doc_id LIMIT $7`,
		s.Owner, s.Target, s.Service, s.Space, s.Collection, v.String(), k)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Hit])
}

func (db *Postgres) Delete(ctx context.Context, s Scope, id string) error {
	if err := s.validate(); err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return errors.New("文档 ID 为空")
	}
	_, err := db.pool.Exec(ctx, "DELETE FROM chunks WHERE "+scopeFilter+" AND doc_id=$6",
		s.Owner, s.Target, s.Service, s.Space, s.Collection, id)
	return err
}
