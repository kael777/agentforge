package vectorstore

import (
	"context"
	"errors"
	"strings"

	"github.com/kael777/agentforge/backend/investigator/internal/memory"
)

// Ref 来自已授权的 SQLite 记录。随机 ID 与用户、任务名、工具名无关。
type Ref struct {
	ID      string
	Version int64
}

type Change struct {
	Ref
	Space   string
	Vector  []float64
	Deleted bool
}

// Projection 是版本化的派生索引，不提供读取正文或任意范围查询的入口。
type Projection interface {
	Apply(context.Context, Change) error
	Nearest(ctx context.Context, space string, allowed []Ref, query []float64, k int) ([]memory.Neighbor, error)
}

var (
	ErrIncomplete    = errors.New("向量索引与 SQLite 快照不一致")
	ErrSuperseded    = errors.New("索引已存在更新或冲突的版本")
	ErrUnavailable   = errors.New("索引数据库不可用")
	ErrInvalidVector = errors.New("无效索引向量")
)

// Apply 保存删除版本。删除行本身会使延迟到达的旧写入重新生效。
func (db *Postgres) Apply(ctx context.Context, c Change) error {
	if c.Version < 1 || c.ID == "" {
		return errors.New("索引引用无效")
	}
	var space, raw any
	if !c.Deleted {
		if strings.TrimSpace(c.Space) == "" {
			return errors.New("缺少向量空间")
		}
		v, err := embedding(c.Vector)
		if err != nil {
			return ErrInvalidVector
		}
		space, raw = c.Space, v.String()
	}
	// 相同版本只允许相同载荷重放，不能覆盖已提交的删除标记。
	tag, err := db.pool.Exec(ctx, `INSERT INTO af_memory_index AS old(id,version,space,embedding)
        VALUES ($1,$2,$3,$4::vector)
        ON CONFLICT (id) DO UPDATE SET version=excluded.version,
            space=excluded.space,embedding=excluded.embedding
        WHERE old.version<excluded.version OR (old.version=excluded.version
            AND old.space IS NOT DISTINCT FROM excluded.space
            AND old.embedding IS NOT DISTINCT FROM excluded.embedding)`, c.ID, c.Version, space, raw)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// 连接、权限和表结构故障影响整个投递端，不能消耗每条记录的重试预算。
		var state interface{ SQLState() string }
		if errors.As(err, &state) && (strings.HasPrefix(state.SQLState(), "22") || strings.HasPrefix(state.SQLState(), "23")) {
			return ErrInvalidVector
		}
		return ErrUnavailable
	}
	if tag.RowsAffected() == 0 {
		return ErrSuperseded
	}
	return nil
}

// Nearest 只比较 SQLite 允许的 ID 和版本，保留输入顺序。缺任何一条都由调用方整体回退。
func (db *Postgres) Nearest(ctx context.Context, space string, allowed []Ref, query []float64, k int) ([]memory.Neighbor, error) {
	if k < 1 || space == "" {
		return nil, errors.New("检索参数无效")
	}
	if len(allowed) == 0 {
		return nil, ctx.Err()
	}
	v, err := embedding(query)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(allowed))
	versions := make([]int64, len(allowed))
	for i, r := range allowed {
		ids[i], versions[i] = r.ID, r.Version
	}
	rows, err := db.pool.Query(ctx, `SELECT a.pos-1,1-(m.embedding <=> $4::vector),count(*) OVER ()
        FROM unnest($1::text[], $2::bigint[]) WITH ORDINALITY AS a(id,version,pos)
        JOIN af_memory_index m USING(id,version)
        WHERE m.space=$3 AND vector_dims(m.embedding)=$5
        ORDER BY m.embedding <=> $4::vector,a.pos LIMIT $6`, ids, versions, space, v.String(), len(query), k)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []memory.Neighbor
	var total int
	for rows.Next() {
		var n memory.Neighbor
		if err := rows.Scan(&n.Index, &n.Score, &total); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if total != len(allowed) {
		return nil, ErrIncomplete
	}
	return out, nil
}
