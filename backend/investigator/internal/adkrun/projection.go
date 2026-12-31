package adkrun

import (
	"context"
	"errors"

	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
)

func WithProjection(index vectorstore.Projection) TaskOption {
	return func(h *taskHost) { h.projection = index }
}

var errNoProjection = errors.New("请用 --db 和 --pg 启用本机记忆索引")

// 每个来源只保留最新的待投递版本。触发器与原写入一起提交，也覆盖外键级联删除。
// 表不引用 af_turns，确保删除后仍能重试。没有用户问题、证据原文或向量副本。
const projectionSchema = `
CREATE TABLE IF NOT EXISTS af_vector_state(
    session_id INTEGER NOT NULL, turn INTEGER NOT NULL, tool TEXT NOT NULL,
    id TEXT NOT NULL UNIQUE DEFAULT (lower(hex(randomblob(16)))),
    version INTEGER NOT NULL DEFAULT 1,
    pending INTEGER NOT NULL DEFAULT 1,
    PRIMARY KEY(session_id,turn,tool)
);
CREATE TRIGGER IF NOT EXISTS af_vector_add AFTER INSERT ON af_memories
BEGIN
    INSERT INTO af_vector_state(session_id,turn,tool) VALUES(NEW.session_id,NEW.turn,NEW.tool)
    ON CONFLICT(session_id,turn,tool) DO UPDATE SET version=version+1,pending=1;
END;
CREATE TRIGGER IF NOT EXISTS af_vector_update AFTER UPDATE ON af_memories
WHEN OLD.vector<>NEW.vector OR OLD.space<>NEW.space OR OLD.evidence_id<>NEW.evidence_id
BEGIN
    UPDATE af_vector_state SET version=version+1,pending=1
    WHERE session_id=NEW.session_id AND turn=NEW.turn AND tool=NEW.tool;
END;
CREATE TRIGGER IF NOT EXISTS af_vector_delete AFTER DELETE ON af_memories
BEGIN
    UPDATE af_vector_state SET version=version+1,pending=1
    WHERE session_id=OLD.session_id AND turn=OLD.turn AND tool=OLD.tool;
END;
INSERT OR IGNORE INTO af_vector_state(session_id,turn,tool)
    SELECT session_id,turn,tool FROM af_memories;`

func (s *SQLiteTasks) installProjection(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, projectionSchema+deliverySchema+migrationSchema); err != nil {
		return err
	}
	return tx.Commit()
}

// QueueRebuild 只重新投递快照和删除标记，不重新调用模型。
func (s *SQLiteTasks) QueueRebuild(ctx context.Context) error {
	if s.projection == nil {
		return errNoProjection
	}
	_, err := s.db.ExecContext(ctx, "UPDATE af_vector_state SET version=version+1,pending=1")
	return err
}

func (s *SQLiteTasks) Pending(ctx context.Context) (int, error) {
	if s.projection == nil {
		return 0, errNoProjection
	}
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM af_vector_state v LEFT JOIN af_index_delivery d USING(id)
        WHERE v.pending=1 AND coalesce(d.failed_at,0)=0`).Scan(&n)
	return n, err
}
