package main

import "testing"

// Example 固定教学示例中的两项练习以及状态与执行错误的区别。
func Example() {
	main()
	// Output:
	// 你好
	// Hello
	// こんにちは
	// 正常  state=ready  reason=""  err=<nil>
	// 队列断开  state=not_ready  reason="queue_disconnected"  err=<nil>
	// 正在摘流  state=not_ready  reason="draining"  err=<nil>
	// 检查超时  state=unknown  reason="probe_timeout"  err=context deadline exceeded
	// 旧样本  state=unknown  reason="observation_expired"  err=<nil>
}

func TestWelcomeUsesInjectedGreeter(t *testing.T) {
	if got := Welcome(Chinese{}); got != "你好" {
		t.Errorf("中文问候应为你好，得到 %q", got)
	}
	if got := Welcome(English{}); got != "Hello" {
		t.Errorf("替换传入的对象后应切换语言，得到 %q", got)
	}
}
