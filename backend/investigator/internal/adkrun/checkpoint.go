package adkrun

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// 摘要进度跟随本轮问答一起提交。只存来源引用，避免敏感内容和过期原文另存一份。
type summaryRefs struct {
	Through    int       `json:"through"`
	Facts      []factRef `json:"facts,omitempty"`
	Hypotheses []int     `json:"hypotheses,omitempty"`
}

type factRef struct {
	Turn int    `json:"turn"`
	Tool string `json:"tool"`
	ID   string `json:"id"`
}

// Summary 只查看当前已提交的摘要。既不领取问次，也不调用模型。
func (s *Tasks) Summary(ctx context.Context, key TaskKey) (Summary, error) {
	t, err := s.lookup(ctx, key)
	if err != nil {
		return Summary{}, err
	}
	if !t.active.TryLock() {
		return Summary{}, ErrTaskBusy
	}
	defer t.active.Unlock()
	out := t.memory.previous
	out.Facts = slices.Clone(out.Facts)
	out.Hypotheses = slices.Clone(out.Hypotheses)
	return out, nil
}

func (s *SQLiteTasks) Summary(ctx context.Context, key TaskKey) (Summary, error) {
	t, err := s.load(ctx, key)
	if err != nil {
		return Summary{}, err
	}
	state, err := s.loadSummary(ctx, t.id, t.turns+1, t.scope, false)
	if err != nil {
		return Summary{}, err
	}
	return state.previous, nil
}

func (s Summary) refs() *summaryRefs {
	if s.Through == 0 {
		return nil
	}
	refs := &summaryRefs{Through: s.Through}
	for _, f := range s.Facts {
		refs.Facts = append(refs.Facts, factRef{f.Turn, f.Tool, f.EvidenceID})
	}
	for _, h := range s.Hypotheses {
		refs.Hypotheses = append(refs.Hypotheses, h.Turn)
	}
	return refs
}

func (r summaryRefs) restore(old *Summary, t SummaryTurn) {
	for _, f := range t.Facts {
		if slices.Contains(r.Facts, factRef{t.Turn, f.Tool, f.EvidenceID}) {
			old.Facts = append(old.Facts, f)
		}
	}
	if h, ok := t.hypothesis(); ok && slices.Contains(r.Hypotheses, t.Turn) {
		old.Hypotheses = append(old.Hypotheses, h)
	}
}

func (t conversationTurn) summaryTurn(n int, scope ops.Scope) SummaryTurn {
	q, a := safePair(t.Question, t.Answer)
	return SummaryTurn{Turn: n, Question: q, Answer: a, Facts: observations(n, t.Tools, scope)}
}

// 从上一个已提交的问次恢复进度。只取本任务中尚未过期的来源及未压缩轮次。
func (s *SQLiteTasks) loadSummary(ctx context.Context, id int64, turn int, scope ops.Scope, includePending bool) (summaryState, error) {
	var state summaryState
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT events FROM af_turns WHERE session_id=? AND turn<? AND created_at>unixepoch()-?
 ORDER BY turn DESC LIMIT 1`, id, turn, retentionSeconds).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	var last conversationTurn
	if json.Unmarshal([]byte(raw), &last) != nil {
		return state, ErrInvalidSummary
	}
	var refs summaryRefs
	if last.Checkpoint != nil {
		refs = *last.Checkpoint
	}
	if refs.Through < 0 || refs.Through >= turn || len(refs.Facts) > maxFacts || len(refs.Hypotheses) > maxHypotheses {
		return state, ErrInvalidSummary
	}
	state.previous.Through = refs.Through
	ids := slices.Clone(refs.Hypotheses)
	for _, ref := range refs.Facts {
		ids = append(ids, ref.Turn)
	}
	sources, err := json.Marshal(ids)
	if err != nil {
		return state, err
	}
	// 将按主键查引用与按问次读增量分开，避免长会话每问都扫描全部旧记录。
	rows, err := s.db.QueryContext(ctx, `SELECT turn,events FROM af_turns
 WHERE session_id=? AND turn IN (SELECT value FROM json_each(?)) AND turn<=? AND created_at>unixepoch()-?
 UNION ALL
 SELECT turn,events FROM af_turns
 WHERE ? AND session_id=? AND turn>? AND turn<? AND created_at>unixepoch()-? ORDER BY turn`,
		id, string(sources), refs.Through, retentionSeconds, includePending, id, refs.Through, turn, retentionSeconds)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		if err := rows.Scan(&n, &raw); err != nil {
			return state, err
		}
		var record conversationTurn
		if json.Unmarshal([]byte(raw), &record) != nil {
			return state, ErrInvalidSummary
		}
		input := record.summaryTurn(n, scope)
		if n <= refs.Through {
			refs.restore(&state.previous, input)
			continue
		}
		state.pending = append(state.pending, input)
		// 旧数据库可能有大量从未压缩的记录。按小批本地回填，不占着数据库连接等待模型。
		if len(state.pending) >= historyTurns+maxSummaryBatch {
			if err := state.advance(ctx, ExtractiveSummarizer{}, maxSummaryBatch); err != nil {
				return state, err
			}
		}
	}
	return state, rows.Err()
}
