package p

// 在此声明服务间共享的自定义全局对象；由 initUser / closeUser 管理生命周期。

func initUser() error { return nil }

func closeUser() error { return nil }
