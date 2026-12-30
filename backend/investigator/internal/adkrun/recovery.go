package adkrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

// 只保存本课的用户提问、按序配对的工具调用与结果、最终回答。
// 工具只接受 {}。不存模型传来的原始参数、请求头、推理过程或 SDK 内部对象。
type conversationTurn struct {
	Question string         `json:"question"`
	Tools    []toolExchange `json:"tools,omitempty"`
	Answer   string         `json:"answer"`
}

type toolExchange struct {
	Name   string          `json:"name"`
	Result json.RawMessage `json:"result,omitempty"`
	Failed bool            `json:"failed,omitempty"`
}

func (t *conversationTurn) observe(ev *session.Event) {
	for reply := range ev.FunctionResponses() {
		failed, _ := reply.Response["is_error"].(bool)
		step := toolExchange{Name: reply.Name, Failed: failed}
		if !failed {
			// 成功结果来自只读工具的结构化证据，失败时不保存错误正文。
			body, _ := reply.Response["content"].(string)
			step.Result = json.RawMessage(body)
		}
		t.Tools = append(t.Tools, step)
	}
}

// 课堂用的保守规则，不能识别任意格式的隐私信息。命中后整组文本都不落盘。
var secretMarker = regexp.MustCompile(`(?i)(authorization|bearer\s+|api[_-]?key|password|passwd|token|secret|私钥|密钥|密码|-----BEGIN .*PRIVATE KEY|sk-[a-z0-9_-]{12,})`)

func (t conversationTurn) encode() (string, error) {
	if secretMarker.MatchString(t.Question) || secretMarker.MatchString(t.Answer) {
		t.Question, t.Answer = "[已脱敏]", "[已脱敏]"
	}
	raw, err := json.Marshal(t)
	return string(raw), err
}

// 用最近的完整问答重建临时 ADK 会话。这里只追加消息，没有执行模型或工具的路径。
func (s *SQLiteTasks) restore(ctx context.Context, key TaskKey, t savedTask, turn int) (session.Service, error) {
	sessions := session.InMemoryService()
	created, err := sessions.Create(ctx, sessionRequest(key, t.scope, turn-1))
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT turn,events FROM (
		SELECT turn,events FROM af_turns WHERE session_id=? AND created_at>unixepoch()-? AND turn<?
		ORDER BY turn DESC LIMIT ?
	) ORDER BY turn`, t.id, retentionSeconds, turn, historyTurns)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		var raw string
		if err := rows.Scan(&n, &raw); err != nil {
			return nil, err
		}
		var pair conversationTurn
		if json.Unmarshal([]byte(raw), &pair) != nil || strings.TrimSpace(pair.Question) == "" || strings.TrimSpace(pair.Answer) == "" {
			return nil, errors.New("会话记录损坏，无法恢复")
		}
		appendText := func(author string, role genai.Role, text string) error {
			ev := session.NewEvent(ctx, fmt.Sprintf("restored-%d", n))
			ev.Author = author
			ev.Content = genai.NewContentFromText(text, role)
			return sessions.AppendEvent(ctx, created.Session, ev)
		}
		if err := appendText("user", genai.RoleUser, pair.Question); err != nil {
			return nil, err
		}
		if err := appendText("investigator", genai.RoleModel, pair.Answer); err != nil {
			return nil, err
		}
	}
	return sessions, rows.Err()
}

func (s *SQLiteTasks) Ask(ctx context.Context, key TaskKey, question string) (result investigation.Result, err error) {
	if !investigation.ValidQuestion(question) {
		return investigation.Result{StopReason: "invalid_request"}, errors.New("提问不能为空或超过 2000 字")
	}
	t, err := s.load(ctx, key)
	if err != nil {
		return result, err
	}
	scope, err := s.refresh(ctx, key, t.target, t.scope)
	if err != nil {
		return result, err
	}
	turn, err := s.acquire(ctx, t)
	if err != nil {
		return result, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.release(ctx, t.id, turn))
		}
	}()

	sessions, err := s.restore(ctx, key, t, turn)
	if err != nil {
		return result, err
	}
	record := conversationTurn{Question: question}
	r := s.runner(key, t.target)
	r.OnEvent = record.observe
	req := investigation.Request{Question: question, Scope: scope}
	result, err = r.invoke(ctx, req, assemble(sessions, false), key, turn)
	if err != nil {
		return result, err
	}
	if !s.allow(key.UserID, t.target) {
		return investigation.Result{}, ErrTaskUnavailable
	}
	record.Answer = result.Proposal
	events, err := record.encode()
	if err != nil {
		return investigation.Result{}, err
	}
	if err = s.commit(ctx, t.id, turn, events); err != nil {
		// 即使模型已经回答，提交失败也不能向调用者报告成功。
		return investigation.Result{}, err
	}
	return result, nil
}
