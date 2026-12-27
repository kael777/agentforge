package main

func Example() {
	main()
	// Output:
	// 从 7 开始加两次，分开的 Load 和 Store 得到 8，正确值为 9
	// 全部就绪  Mutex=3 Atomic=3 汇总=3  观测=3/3 未就绪=[] 未知=[] 健康=healthy
	// 正在摘流  Mutex=2 Atomic=2 汇总=2  观测=3/3 未就绪=[api-03] 未知=[] 健康=degraded
	// 检查超时  Mutex=2 Atomic=2 汇总=2  观测=2/3 未就绪=[] 未知=[api-03] 健康=unknown
}
