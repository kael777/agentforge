package adkrun

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
)

// 投递状态按版本隔离。新版本（包括撤回）立即丢弃旧租约、失败次数和死信。
const deliverySchema = `
CREATE INDEX IF NOT EXISTS af_dirty_vectors ON af_vector_state(pending) WHERE pending=1;
CREATE TABLE IF NOT EXISTS af_index_delivery(
    id TEXT PRIMARY KEY, version INTEGER NOT NULL, lease TEXT NOT NULL, lease_until INTEGER NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0, kind TEXT NOT NULL DEFAULT '', failed_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS af_index_lease ON af_index_delivery(lease);
CREATE TRIGGER IF NOT EXISTS af_end_delivery AFTER UPDATE ON af_vector_state
WHEN NEW.version<>OLD.version OR NEW.pending=0
BEGIN DELETE FROM af_index_delivery WHERE id=NEW.id; END;`

const maxAttempts = 3

type DeadLetter struct {
	vectorstore.Ref
	Attempts int
	Kind     string
	FailedAt int64
}

func (s *SQLiteTasks) DeadCount(ctx context.Context) (int, error) {
	if s.projection == nil {
		return 0, errNoProjection
	}
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM af_index_delivery WHERE failed_at>0").Scan(&n)
	return n, err
}

func (s *SQLiteTasks) DeadLetters(ctx context.Context) ([]DeadLetter, error) {
	if s.projection == nil {
		return nil, errNoProjection
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,version,attempts,kind,failed_at
        FROM af_index_delivery WHERE failed_at>0 ORDER BY failed_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeadLetter
	for rows.Next() {
		var d DeadLetter
		if err := rows.Scan(&d.ID, &d.Version, &d.Attempts, &d.Kind, &d.FailedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Redrive 仅放回运维人员看到的死信版本，绝不覆盖后续撤回。
func (s *SQLiteTasks) Redrive(ctx context.Context, id string, version int64) error {
	if s.projection == nil {
		return errNoProjection
	}
	r, err := s.db.ExecContext(ctx, "DELETE FROM af_index_delivery WHERE id=? AND version=? AND failed_at>0", id, version)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return errors.New("死信不存在或版本已变化")
	}
	return err
}

type delivery struct {
	vectorstore.Change
	invalid bool
}

func (d *delivery) decode(space, raw sql.NullString) {
	d.Deleted = !space.Valid
	if d.Deleted {
		return
	}
	d.Space = space.String
	err := json.Unmarshal([]byte(raw.String), &d.Vector)
	d.invalid = err != nil || !vectorstore.ValidEmbedding(d.Vector) || d.Space == ""
}

// 第一条 SQL 就是写操作。SQLite 串行化领取事务，投递期间不持有数据库连接。
func (s *SQLiteTasks) claim(ctx context.Context, lease string, limit int) ([]delivery, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO af_index_delivery(id,version,lease,lease_until)
        SELECT v.id,v.version,?,unixepoch()+30 FROM af_vector_state v
        LEFT JOIN af_index_delivery d USING(id)
        LEFT JOIN af_memories m USING(session_id,turn,tool)
        WHERE v.pending=1 AND coalesce(d.failed_at,0)=0 AND coalesce(d.lease_until,0)<=unixepoch()
        ORDER BY m.space IS NOT NULL,coalesce(d.attempts,0),v.rowid LIMIT ?
        ON CONFLICT(id) DO UPDATE SET lease=excluded.lease,lease_until=excluded.lease_until`, lease, limit)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT v.id,v.version,m.space,m.vector
        FROM af_index_delivery d JOIN af_vector_state v USING(id,version)
        LEFT JOIN af_memories m USING(session_id,turn,tool)
        WHERE d.lease=? ORDER BY m.space IS NOT NULL,v.rowid`, lease)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var batch []delivery
	for rows.Next() {
		var d delivery
		var space, raw sql.NullString
		if err := rows.Scan(&d.ID, &d.Version, &space, &raw); err != nil {
			return nil, err
		}
		d.decode(space, raw)
		batch = append(batch, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return batch, tx.Commit()
}

type deliveryError struct {
	kind  string
	cause error
}

func (e deliveryError) Error() string { return "单条索引投递失败 · " + e.kind }
func (e deliveryError) Unwrap() error { return e.cause }

func (s *SQLiteTasks) failed(ctx context.Context, d delivery, lease string, cause error) error {
	kind := "rejected"
	if errors.Is(cause, vectorstore.ErrInvalidVector) {
		kind = "invalid_vector"
	}
	if errors.Is(cause, vectorstore.ErrSuperseded) {
		kind = "version_conflict"
	}
	var attempts int
	err := s.db.QueryRowContext(ctx, `UPDATE af_index_delivery
        SET attempts=attempts+1,kind=?,lease='',lease_until=0,
            failed_at=CASE WHEN attempts+1>=? THEN unixepoch() ELSE 0 END
        WHERE id=? AND version=? AND lease=? AND lease_until>unixepoch()
        RETURNING attempts`, kind, maxAttempts, d.ID, d.Version, lease).Scan(&attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if attempts >= maxAttempts {
		kind = fmt.Sprintf("%s 已隔离 %s v%d，请检查 /dead", kind, d.ID, d.Version)
	}
	return deliveryError{kind, cause}
}

func (s *SQLiteTasks) Sync(ctx context.Context, limit int) (int, error) {
	if s.projection == nil {
		return 0, errNoProjection
	}
	if limit < 1 || limit > 256 {
		return 0, errors.New("同步批量须为 1 到 256")
	}
	if err := s.prune(ctx); err != nil {
		return 0, err
	}
	lease := uuid.NewString()
	batch, err := s.claim(ctx, lease, limit)
	if err != nil || len(batch) == 0 {
		return 0, err
	}
	// 进程崩溃时靠租约超时恢复。正常返回和取消时提前释放剩余记录。
	defer func() {
		clean, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = s.db.ExecContext(clean, "UPDATE af_index_delivery SET lease='',lease_until=0 WHERE lease=?", lease)
	}()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var failures []error
	ack := 0
	for _, d := range batch {
		if err := ctx.Err(); err != nil {
			return ack, err
		}
		err := vectorstore.ErrInvalidVector
		if !d.invalid {
			err = s.projection.Apply(ctx, d.Change)
		}
		if err != nil {
			if errors.Is(err, vectorstore.ErrUnavailable) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return ack, errors.Join(append(failures, err)...)
			}
			if failure := s.failed(ctx, d, lease, err); failure != nil {
				failures = append(failures, failure)
			}
			continue
		}
		res, err := s.db.ExecContext(ctx, `UPDATE af_vector_state SET pending=0
            WHERE id=? AND version=? AND pending=1 AND EXISTS(
                SELECT 1 FROM af_index_delivery d WHERE d.id=af_vector_state.id
                AND d.version=af_vector_state.version AND d.lease=? AND d.lease_until>unixepoch())`, d.ID, d.Version, lease)
		if err != nil {
			return ack, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return ack, err
		}
		ack += int(n)
	}
	return ack, errors.Join(failures...)
}
