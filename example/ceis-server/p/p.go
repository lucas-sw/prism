package p

// 在此声明当前服务域内的自定义全局对象（第三方客户端、业务配置等）。
// 它们在本文件的两个钩子里初始化与释放，由生成的 Init/Close 自动调用。

func initUser() error {
	return nil
}

func closeUser() error {
	return nil
}
