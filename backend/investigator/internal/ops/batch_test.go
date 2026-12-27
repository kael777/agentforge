package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// 用函数设置每个测试实例的行为。
type checkerFunc func(context.Context) (ReadinessResult, error)

func (f checkerFunc) Check(ctx context.Context) (ReadinessResult, error) {
	return f(ctx)
}

func TestCheckReadinessBatchInput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ids    []string
		limit  int
		maxAge time.Duration
	}{
		{"zero_limit", []string{"api-01"}, 0, time.Minute},
		{"negative_limit", []string{"api-01"}, -1, time.Minute},
		{"invalid_age", []string{"api-01"}, 2, 0},
		{"invalid_id", []string{"api-01", "bad/id"}, 2, time.Minute},
		{"duplicate_id", []string{"api-01", "api-01"}, 2, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tasks := make([]ReadinessTask, len(tc.ids))
			for i, id := range tc.ids {
				tasks[i] = ReadinessTask{InstanceID: id, Checker: checkerFunc(func(context.Context) (ReadinessResult, error) {
					t.Error("整批参数应在发出任何请求前完成校验")
					return ReadinessResult{}, nil
				})}
			}
			if _, err := CheckReadinessBatch(t.Context(), tasks, tc.limit, tc.maxAge); err == nil {
				t.Error("无效批次应返回错误")
			}
		})
	}

	got, err := CheckReadinessBatch(t.Context(), nil, 10, time.Minute)
	if err != nil || len(got) != 0 {
		t.Fatalf("空批次应直接结束，得到 %+v, %v", got, err)
	}
}

func TestCheckReadinessBatchOutOfOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tasks := []ReadinessTask{
			{InstanceID: "api-01", Checker: checkerFunc(func(context.Context) (ReadinessResult, error) {
				time.Sleep(2 * time.Second)
				at := time.Now()
				return ReadinessResult{State: ReadinessReady, ObservedAt: &at}, nil
			})},
			{InstanceID: "api-02", Checker: checkerFunc(func(context.Context) (ReadinessResult, error) {
				return ProbeFailure(context.DeadlineExceeded)
			})},
			{InstanceID: "api-03", Checker: checkerFunc(func(context.Context) (ReadinessResult, error) {
				at := time.Now()
				return ReadinessResult{State: ReadinessNotReady, Reason: "draining", ObservedAt: &at}, nil
			})},
			{InstanceID: "api-04"},
		}
		got, err := CheckReadinessBatch(t.Context(), tasks, 2, time.Minute)
		if err != nil || len(got) != len(tasks) {
			t.Fatalf("单实例超时不应中断整批，得到 %+v, %v", got, err)
		}
		for i, want := range []ReadinessState{ReadinessReady, ReadinessUnknown, ReadinessNotReady, ReadinessUnknown} {
			if got[i].InstanceID != tasks[i].InstanceID || got[i].Result.State != want {
				t.Errorf("第 %d 项应为 %s %s，得到 %+v", i, tasks[i].InstanceID, want, got[i])
			}
		}
		if !errors.Is(got[1].Err, context.DeadlineExceeded) || got[1].Result.Reason != "probe_timeout" || got[2].Err != nil || got[3].Result.Reason != "probe_not_configured" {
			t.Errorf("超时、明确未就绪和未配置应可区分，得到 %+v", got)
		}
	})
}

func TestCheckReadinessBatchCanceledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	check := checkerFunc(func(context.Context) (ReadinessResult, error) {
		t.Error("父任务已取消，不应开始读取")
		return ReadinessResult{}, nil
	})
	rows, err := CheckReadinessBatch(ctx, []ReadinessTask{{"api-01", check}, {"api-02", check}}, 2, time.Minute)
	if !errors.Is(err, context.Canceled) || len(rows) != 2 {
		t.Fatalf("得到 %+v, %v", rows, err)
	}
	for _, row := range rows {
		if row.Result.State != ReadinessUnknown || row.Result.Reason != "not_started" || !errors.Is(row.Err, context.Canceled) {
			t.Errorf("已取消的批次应保留未检查的实例，得到 %+v", row)
		}
	}
}

func TestCheckReadinessBatchJSON(t *testing.T) {
	cause := errors.New("internal host node-b")
	check := checkerFunc(func(context.Context) (ReadinessResult, error) {
		return ProbeFailure(cause)
	})
	rows, err := CheckReadinessBatch(t.Context(), []ReadinessTask{{"api-01", check}}, 1, time.Minute)
	if err != nil || len(rows) != 1 || !errors.Is(rows[0].Err, cause) {
		t.Fatalf("应保留探针原始错误，得到 %+v, %v", rows, err)
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{{
		"instance_id": "api-01",
		"result":      map[string]any{"state": "unknown", "reason": "probe_failed"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("对外输出应只含实例和结构化结果，得到 %s", data)
	}
}

func TestCheckReadinessBatchCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tasks := []ReadinessTask{
		{InstanceID: "api-01", Checker: checkerFunc(func(context.Context) (ReadinessResult, error) {
			at := time.Now()
			return ReadinessResult{State: ReadinessReady, ObservedAt: &at}, nil
		})},
		{InstanceID: "api-02", Checker: checkerFunc(func(ctx context.Context) (ReadinessResult, error) {
			cancel()
			return ProbeFailure(ctx.Err())
		})},
		{InstanceID: "api-03", Checker: checkerFunc(func(context.Context) (ReadinessResult, error) {
			t.Error("取消后不应启动第三个检查")
			return ReadinessResult{}, nil
		})},
	}
	// 上限 1 使取消点可重复，三个实例分别处于已完成、正在检查、排队三个阶段。
	rows, err := CheckReadinessBatch(ctx, tasks, 1, time.Minute)
	if !errors.Is(err, context.Canceled) || len(rows) != 3 {
		t.Fatalf("取消要保留整批结果并返回取消错误，得到 %+v, %v", rows, err)
	}
	if rows[0].Result.State != ReadinessReady || rows[0].Err != nil ||
		rows[1].Result.Reason != "probe_canceled" || !errors.Is(rows[1].Err, context.Canceled) ||
		rows[2].Result.State != ReadinessUnknown || rows[2].Result.Reason != "not_started" || !errors.Is(rows[2].Err, context.Canceled) {
		t.Errorf("取消前后的状态不正确，得到 %+v", rows)
	}
}

func TestCheckReadinessBatchDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		wait := checkerFunc(func(ctx context.Context) (ReadinessResult, error) {
			<-ctx.Done()
			return ProbeFailure(ctx.Err())
		})
		tasks := []ReadinessTask{{"api-01", wait}, {"api-02", wait}, {"api-03", wait}}
		rows, err := CheckReadinessBatch(ctx, tasks, 2, time.Minute)
		if !errors.Is(err, context.DeadlineExceeded) || len(rows) != 3 ||
			rows[0].Result.Reason != "probe_timeout" || rows[1].Result.Reason != "probe_timeout" || rows[2].Result.Reason != "not_started" {
			t.Errorf("批次超时应停止派发并等待正在执行的两个检查结束，得到 %+v, %v", rows, err)
		}
	})
}

func TestCheckReadinessBatchFreshness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		check := checkerFunc(func(context.Context) (ReadinessResult, error) {
			time.Sleep(2 * time.Second)
			at := time.Now()
			return ReadinessResult{State: ReadinessReady, ObservedAt: &at}, nil
		})
		// 第二个实例完成时，第一份样本已经超过了 1 秒有效期。
		rows, err := CheckReadinessBatch(t.Context(), []ReadinessTask{{"api-01", check}, {"api-02", check}}, 1, time.Second)
		if err != nil || len(rows) != 2 || rows[0].Result.State != ReadinessUnknown || rows[0].Result.Reason != "observation_expired" ||
			rows[0].Result.ObservedAt == nil || rows[1].Result.State != ReadinessReady {
			t.Errorf("应以同一时刻判断样本是否过期，得到 %+v, %v", rows, err)
		}
	})
}

func TestCheckReadinessBatchLimit(t *testing.T) {
	for _, tc := range []struct {
		total, limit, wantPeak int
	}{
		{6, 1, 1},
		{6, 2, 2},
		{100, 10, 10},
		{3, 20, 3},
	} {
		t.Run(fmt.Sprintf("%d_limit_%d", tc.total, tc.limit), func(t *testing.T) {
			// 虚拟时钟让每个任务确实重叠等待，无需在真实时间里等 100 秒。
			synctest.Test(t, func(t *testing.T) {
				var mu sync.Mutex
				active, peak := 0, 0
				calls := make([]int, tc.total)
				tasks := make([]ReadinessTask, tc.total)
				for i := range tasks {
					tasks[i] = ReadinessTask{
						InstanceID: fmt.Sprintf("api-%03d", i+1),
						Checker: checkerFunc(func(ctx context.Context) (ReadinessResult, error) {
							mu.Lock()
							calls[i]++
							active++
							peak = max(peak, active)
							mu.Unlock()

							time.Sleep(time.Second)

							mu.Lock()
							active--
							mu.Unlock()
							at := time.Now()
							return ReadinessResult{State: ReadinessReady, ObservedAt: &at}, nil
						}),
					}
				}

				start := time.Now()
				got, err := CheckReadinessBatch(t.Context(), tasks, tc.limit, time.Hour)
				t.Logf("实例 %d，上限 %d，实测峰值 %d，模拟耗时 %s", tc.total, tc.limit, peak, time.Since(start))
				if err != nil || len(got) != tc.total {
					t.Fatalf("得到 %d 条结果，期望 %d，err=%v", len(got), tc.total, err)
				}
				if peak != tc.wantPeak || active != 0 {
					t.Errorf("峰值 %d，期望 %d，仍在执行 %d", peak, tc.wantPeak, active)
				}
				for i, row := range got {
					if calls[i] != 1 || row.InstanceID != tasks[i].InstanceID || row.Result.State != ReadinessReady || row.Err != nil {
						t.Fatalf("第 %d 项调用 %d 次，得到 %+v", i, calls[i], row)
					}
				}
			})
		})
	}
}
