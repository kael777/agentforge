package vectorstore

import (
	"context"
	"errors"
)

type Drift string

const (
	Equal   Drift = ""
	Missing Drift = "missing"
	Behind  Drift = "behind"
	Ahead   Drift = "ahead"
	Changed Drift = "changed"
)

// Inspector 返回顺序与输入一一对应。实验库可包含其他 SQLite 文件的投影，禁止全表删孤儿。
type Inspector interface {
	Compare(context.Context, []Change) ([]Drift, error)
}

func (db *Postgres) Compare(ctx context.Context, batch []Change) ([]Drift, error) {
	n := len(batch)
	ids, spaces, values := make([]string, n), make([]string, n), make([]string, n)
	versions := make([]int64, n)
	for i, c := range batch {
		ids[i], versions[i] = c.ID, c.Version
		if !c.Deleted {
			v, err := embedding(c.Vector)
			if err != nil {
				return nil, ErrInvalidVector
			}
			spaces[i], values[i] = c.Space, v.String()
		}
	}
	// 先对齐版本，再在库内按 pgvector 的 float32 精度比对数值，含同版本错写和删除标记。
	rows, err := db.pool.Query(ctx, `WITH expected AS (
        SELECT id, version, nullif(space,'') AS space, nullif(val,'')::vector AS embedding,pos
        FROM unnest($1::text[],$2::bigint[],$3::text[],$4::text[])
            WITH ORDINALITY AS a(id,version,space,val,pos)
    )
    SELECT CASE WHEN m.id IS NULL THEN 'missing'
        WHEN m.version<e.version THEN 'behind'
        WHEN m.version>e.version THEN 'ahead'
        WHEN m.space IS DISTINCT FROM e.space THEN 'changed'
        WHEN vector_dims(m.embedding) IS DISTINCT FROM vector_dims(e.embedding) THEN 'changed'
        WHEN m.embedding IS DISTINCT FROM e.embedding THEN 'changed'
        ELSE '' END
    FROM expected e LEFT JOIN af_memory_index m USING(id) ORDER BY e.pos`, ids, versions, spaces, values)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Drift, 0, n)
	for rows.Next() {
		var kind string
		if err := rows.Scan(&kind); err != nil {
			return nil, err
		}
		out = append(out, Drift(kind))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) != n {
		return nil, errors.New("对账结果不完整")
	}
	return out, nil
}
