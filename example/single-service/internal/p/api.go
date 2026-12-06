package p

// 跨服业务接口总览。
//
// 需要其他服务调用本服务的能力时，在这里声明 <Title>API 接口，
// 例如：
//
//	type CeisAPI interface {
//		SendToDevice(ctx context.Context, deviceID, cmd string) error
//	}
//
// 声明后在 internal/service 中实现，prism gen 会自动在句柄中暴露 API 字段。
// 未声明的服务不会生成空壳接口。

func initUser() error { return nil }

func closeUser() error { return nil }
