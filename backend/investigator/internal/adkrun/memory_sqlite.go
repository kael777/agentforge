package adkrun

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

func (s *SQLiteTasks) Remember(ctx context.Context, key TaskKey) (int, error) {
	t, err := s.load(ctx, key)
	if err != nil {
		return 0, err
	}
	scope, err := s.refresh(ctx, key, t.target, t.scope)
	if err != nil {
		return 0, err
	}
	var raw string
	err = s.db.QueryRowContext(ctx, `SELECT events FROM af_turns WHERE session_id=? AND turn=? AND created_at>unixepoch()-?`, t.id, t.turns, retentionSeconds).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoObservation
	}
	if err != nil {
		return 0, err
	}
	var row conversationTurn
	if json.Unmarshal([]byte(raw), &row) != nil {
		return 0, ErrNoObservation
	}
	entries, err := s.index(ctx, key, row.summaryTurn(t.turns, scope))
	if err != nil {
		return 0, err
	}
	if !s.allow(key.UserID, t.target) {
		return 0, ErrTaskUnavailable
	}

	// 向量计算在事务外完成。写入时确认任务还停在刚才读取的问次。
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	for _, entry := range entries {
		vector, err := json.Marshal(entry.vector)
		if err != nil {
			return 0, err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO af_memories(session_id,turn,tool,evidence_id,space,vector)
			SELECT t.id,r.turn,?,?,?,? FROM af_tasks t JOIN af_turns r ON t.id=r.session_id AND t.turns=r.turn
			WHERE t.id=? AND t.turns=? AND t.lease_until<=unixepoch() AND r.created_at>unixepoch()-?
			ON CONFLICT(session_id,turn,tool) DO UPDATE SET
			evidence_id=excluded.evidence_id,space=excluded.space,vector=excluded.vector`,
			entry.Fact.Tool, entry.Fact.EvidenceID, s.embedder.Space(), string(vector), t.id, t.turns, retentionSeconds)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		if n != 1 {
			return 0, ErrTaskBusy
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(entries), nil
}

func (s *SQLiteTasks) Forget(ctx context.Context, key TaskKey) error {
	t, err := s.load(ctx, key)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "DELETE FROM af_memories WHERE session_id=?", t.id)
	return err
}

func (s *SQLiteTasks) Recall(ctx context.Context, key TaskKey, q string) ([]MemoryHit, error) {
	t, err := s.load(ctx, key)
	if err != nil {
		return nil, err
	}
	scope, err := s.refresh(ctx, key, t.target, t.scope)
	if err != nil {
		return nil, err
	}
	return s.retrieve(ctx, key, t, scope, q)
}

func (s *SQLiteTasks) retrieve(ctx context.Context, key TaskKey, t savedTask, scope ops.Scope, q string) ([]MemoryHit, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.task_id,a.binding,r.turn,r.events,m.tool,m.evidence_id,m.vector
		FROM af_tasks a JOIN af_memories m ON m.session_id=a.id
		JOIN af_turns r ON r.session_id=m.session_id AND r.turn=m.turn
		WHERE a.user_id=? AND a.id<>? AND m.space=? AND r.created_at>unixepoch()-?
		AND a.updated_at>unixepoch()-? AND json_extract(a.binding,'$.target')=? AND json_extract(a.binding,'$.service')=?`,
		key.UserID, t.id, s.embedder.Space(), retentionSeconds, retentionSeconds, scope.Target, scope.Service)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []indexedFact
	for rows.Next() {
		var task, binding, events, tool, id, raw string
		var turn int
		if err := rows.Scan(&task, &binding, &turn, &events, &tool, &id, &raw); err != nil {
			return nil, err
		}
		var original ops.Scope
		var record conversationTurn
		var vector []float64
		if !ops.ValidResourceName(task) || json.Unmarshal([]byte(binding), &original) != nil || !sameBinding(original, scope) ||
			json.Unmarshal([]byte(events), &record) != nil || json.Unmarshal([]byte(raw), &vector) != nil {
			continue
		}
		// 索引只负责查找。每次均从仍有效的原始工具结果重建事实。
		for _, fact := range observations(turn, record.Tools, scope) {
			if fact.Tool == tool && fact.EvidenceID == id {
				entries = append(entries, indexedFact{MemoryHit: MemoryHit{TaskID: task, Fact: fact}, vector: vector})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s.search(ctx, key, scope, q, entries)
}
