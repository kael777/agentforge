package audit

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

var (
	ErrNotFound  = errors.New("audit entry not found")
	ErrDuplicate = errors.New("duplicate audit ID")
)

const (
	fileName = "events.jsonl"
	maxLine  = 1 << 20 // 本地练习限制每行最多 1 MiB，含换行符。
)

// JSONL 供同一个进程共享。互斥锁覆盖查重和追加，不提供跨进程事务。
type JSONL struct {
	dir string
	mu  sync.Mutex
}

var _ Store = (*JSONL)(nil)

// NewJSONL 只接收宿主选定的目录。记录 ID 不参与路径拼接。
func NewJSONL(dir string) *JSONL { return &JSONL{dir: dir} }

func (s *JSONL) Get(scope Scope, id string) (Entry, error) {
	if !scope.valid() || !ops.ValidResourceName(id) {
		return Entry{}, errors.New("invalid audit lookup")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenInRoot(s.dir, fileName)
	if errors.Is(err, os.ErrNotExist) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, err
	}
	defer f.Close()
	return find(f, scope, id)
}

func (s *JSONL) Append(e Entry) error {
	if !e.Scope.valid() || !ops.ValidResourceName(e.ID) {
		return errors.New("invalid audit entry")
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > maxLine {
		return errors.New("audit entry too large")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.OpenFile(fileName, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = find(f, e.Scope, e.ID)
	if err == nil {
		return ErrDuplicate
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

// Summary 只列出定位一次评估所需的字段，完整报告通过 ID 获取。
type Summary struct {
	ID         string           `json:"id"`
	RecordedAt time.Time        `json:"recorded_at"`
	ServiceID  string           `json:"service_id"`
	TargetID   string           `json:"target_id"`
	Final      ops.PolicyResult `json:"final"`
}

// Recent 返回当前身份和应用最近追加的 20 条记录。读取空历史不会创建目录。
func (s *JSONL) Recent(scope Scope) ([]Summary, error) {
	if !scope.valid() {
		return nil, errors.New("invalid audit scope")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make([]Summary, 0, 20)
	f, err := os.OpenInRoot(s.dir, fileName)
	if errors.Is(err, os.ErrNotExist) {
		return rows, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	err = scan(f, func(e Entry) error {
		if e.Scope != scope {
			return nil
		}
		if len(rows) == 20 {
			rows = slices.Delete(rows, 0, 1)
		}
		rows = append(rows, Summary{ID: e.ID, RecordedAt: e.RecordedAt, ServiceID: e.Report.ServiceID, TargetID: e.Report.TargetID, Final: e.Report.Final})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Reverse(rows)
	return rows, nil
}

// 即使先找到了目标，也检查剩余行。重复 ID 或半行都不能静默忽略。
func find(r io.Reader, scope Scope, id string) (Entry, error) {
	var found Entry
	err := scan(r, func(e Entry) error {
		if e.Scope == scope && e.ID == id {
			if found.ID != "" {
				return ErrDuplicate
			}
			found = e
		}
		return nil
	})
	if err != nil {
		return Entry{}, err
	}
	if found.ID == "" {
		return Entry{}, ErrNotFound
	}
	return found, nil
}

func scan(r io.Reader, visit func(Entry) error) error {
	reader := bufio.NewReaderSize(r, maxLine)
	for line := 1; ; line++ {
		data, err := reader.ReadSlice('\n')
		if err == io.EOF && len(data) == 0 {
			return nil
		}
		if err != nil {
			return fmt.Errorf("invalid or incomplete audit line %d: %w", line, err)
		}
		var e Entry
		if json.Unmarshal(data, &e) != nil || !e.Scope.valid() || !ops.ValidResourceName(e.ID) {
			return fmt.Errorf("invalid audit entry on line %d", line)
		}
		if err := visit(e); err != nil {
			return err
		}
	}
}
