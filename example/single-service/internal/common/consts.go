// Package common 是跨服务公共基座：只放常量、错误与工具，零业务依赖。
package common

// 应用级常量（按需增删）。
const (
	// AppName 是应用名，用于日志与观测展示。
	AppName = "single-service"

	// AppVersion 是应用版本。
	AppVersion = "dev"
)
