package adkrun

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
)

type Reconciliation struct {
	Checked, Missing, Behind, Changed, Ahead, Invalid, Queued int
}

// 只比较已确认行，pending 与死信由投递流程管理。按 rowid 分页，不跨网络持有 SQLite 快照。
func (s *SQLiteTasks) auditPage(ctx context.Context, cursor, high int64, r *Reconciliation) ([]vectorstore.Change, int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT v.rowid,v.id,v.version,m.space,m.vector
        FROM af_vector_state v LEFT JOIN af_memories m USING(session_id,turn,tool)
        WHERE v.rowid>? AND v.rowid<=? AND v.pending=0 ORDER BY v.rowid LIMIT 64`, cursor, high)
	if err != nil {
		return nil, cursor, err
	}
	defer rows.Close()
	var batch []vectorstore.Change
	for rows.Next() {
		var d delivery
		var space, raw sql.NullString
		if err := rows.Scan(&cursor, &d.ID, &d.Version, &space, &raw); err != nil {
			return nil, cursor, err
		}
		d.decode(space, raw)
		if d.invalid {
			r.Invalid++
			continue
		}
		batch = append(batch, d.Change)
	}
	return batch, cursor, rows.Err()
}

func (s *SQLiteTasks) Reconcile(ctx context.Context, repair bool) (Reconciliation, error) {
	var r Reconciliation
	inspector, ok := s.projection.(vectorstore.Inspector)
	if !ok {
		return r, errNoProjection
	}
	var high, cursor int64
	if err := s.db.QueryRowContext(ctx, "SELECT coalesce(max(rowid),0) FROM af_vector_state").Scan(&high); err != nil {
		return r, err
	}
	for cursor < high {
		batch, next, err := s.auditPage(ctx, cursor, high, &r)
		if err != nil {
			return r, err
		}
		if next == cursor {
			break
		}
		cursor = next
		if len(batch) == 0 {
			continue
		}
		page, cancel := context.WithTimeout(ctx, 10*time.Second)
		diff, err := inspector.Compare(page, batch)
		cancel()
		if err != nil {
			return r, err
		}
		if len(diff) != len(batch) {
			return r, errors.New("对账结果不完整")
		}
		for i, kind := range diff {
			r.Checked++
			switch kind {
			case vectorstore.Equal:
				continue
			case vectorstore.Missing:
				r.Missing++
			case vectorstore.Behind:
				r.Behind++
			case vectorstore.Changed:
				r.Changed++
			case vectorstore.Ahead:
				// 远端更高可能是旧备份恢复，不能用旧快照覆盖它。
				r.Ahead++
				continue
			default:
				return r, errors.New("未知对账状态")
			}
			if !repair {
				continue
			}
			c := batch[i]
			res, err := s.db.ExecContext(ctx, `UPDATE af_vector_state SET pending=1,version=version+1
                WHERE id=? AND version=? AND pending=0`, c.ID, c.Version)
			if err != nil {
				return r, err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return r, err
			}
			r.Queued += int(n)
		}
	}
	return r, nil
}
