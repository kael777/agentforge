package adkrun

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
)

func (s *SQLiteTasks) Remember(ctx context.Context, key TaskKey) (int, error) {
	if err := s.checkSpace(ctx, key.UserID, true); err != nil {
		return 0, err
	}
	t, err := s.load(ctx, key)
	if err != nil {
		return 0, err
	}
	scope, err := s.refresh(ctx, key, t.target, t.scope)
	if err != nil {
		return 0, err
	}
	var raw string
	var epoch int64
	err = s.db.QueryRowContext(ctx, `SELECT events,coalesce(epoch,0)
        FROM af_turns LEFT JOIN af_share_epochs USING(session_id)
        WHERE session_id=? AND turn=? AND created_at>unixepoch()-?`, t.id, t.turns, retentionSeconds).Scan(&raw, &epoch)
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
	turn := row.summaryTurn(t.turns, scope)
	cache, err := s.cachedVectors(ctx, t)
	if err != nil {
		return 0, err
	}
	entries, err := s.indexWithCache(ctx, key, turn, cache)
	if err != nil {
		return 0, err
	}
	if !s.allow(key.UserID, t.target) {
		return 0, ErrTaskUnavailable
	}

	// 向量计算在事务外完成。确认问次未推进，且期间没有并发撤回。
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
            AND coalesce((SELECT epoch FROM af_share_epochs WHERE session_id=t.id),0)=?
            AND NOT EXISTS (SELECT 1 FROM af_active_space WHERE user_id=t.user_id AND space<>?)
			ON CONFLICT(session_id,turn,tool) DO UPDATE SET
			evidence_id=excluded.evidence_id,space=excluded.space,vector=excluded.vector`,
			entry.Fact.Tool, entry.Fact.EvidenceID, s.embedder.Space(), string(vector), t.id, t.turns, retentionSeconds, epoch, s.embedder.Space())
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
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO af_share_epochs(session_id,epoch) VALUES(?,1)
        ON CONFLICT(session_id) DO UPDATE SET epoch=epoch+1`, t.id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM af_memories WHERE session_id=?", t.id); err != nil {
		return err
	}
	return tx.Commit()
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
	if err := s.checkSpace(ctx, key.UserID, false); err != nil {
		return nil, err
	}
	entries, err := s.snapshot(ctx, key, t, scope)
	if err != nil {
		return nil, err
	}
	hits, err := s.search(ctx, key, scope, q, entries)
	if err != nil || len(hits) == 0 {
		return hits, err
	}
	// 推理和数据库查询期间可能发生 /forget 或过期。交付前再次核对原始观测。
	current, err := s.snapshot(ctx, key, t, scope)
	if err != nil {
		return nil, err
	}
	hits = slices.DeleteFunc(hits, func(hit MemoryHit) bool {
		return !slices.ContainsFunc(current, func(e indexedFact) bool {
			return e.ref == hit.ref && e.TaskID == hit.TaskID && e.Fact == hit.Fact
		})
	})
	if !s.allow(key.UserID, t.target) {
		return nil, ErrTaskUnavailable
	}
	return hits, ctx.Err()
}

// 同一会话的已完成问次不可变。只复用与当前工具、证据和模型空间一致的向量。
func (s *SQLiteTasks) cachedVectors(ctx context.Context, t savedTask) (map[[2]string][]float64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT tool,evidence_id,vector FROM af_memories
        WHERE session_id=? AND turn=? AND space=?`, t.id, t.turns, s.embedder.Space())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]string][]float64{}
	for rows.Next() {
		var k [2]string
		var raw string
		if err := rows.Scan(&k[0], &k[1], &raw); err != nil {
			return nil, err
		}
		var v []float64
		if json.Unmarshal([]byte(raw), &v) == nil && vectorstore.ValidEmbedding(v) {
			out[k] = v
		}
	}
	return out, rows.Err()
}

func (s *SQLiteTasks) snapshot(ctx context.Context, key TaskKey, t savedTask, scope ops.Scope) ([]indexedFact, error) {
	fields, join := ",'',0", ""
	if s.projection != nil {
		fields = ",coalesce(v.id,''),coalesce(v.version,0)"
		join = " LEFT JOIN af_vector_state v ON v.session_id=m.session_id AND v.turn=m.turn AND v.tool=m.tool "
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.task_id,a.binding,r.turn,r.events,m.tool,m.evidence_id,m.vector`+fields+`
		FROM af_tasks a JOIN af_memories m ON m.session_id=a.id
		JOIN af_turns r ON r.session_id=m.session_id AND r.turn=m.turn`+join+`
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
		var ref vectorstore.Ref
		if err := rows.Scan(&task, &binding, &turn, &events, &tool, &id, &raw, &ref.ID, &ref.Version); err != nil {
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
				entries = append(entries, indexedFact{MemoryHit: MemoryHit{TaskID: task, Fact: fact, ref: ref}, vector: vector})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}
