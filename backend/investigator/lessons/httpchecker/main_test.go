package main

func Example() {
	main()
	// Output:
	// 正常  state=ready  reason=""  err=<nil>
	// 正在摘流  state=not_ready  reason="shutting_down"  err=<nil>
	// 等待超时  state=unknown  reason="probe_timeout"  err=context deadline exceeded
}
