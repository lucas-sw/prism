// Package utils 是 ceis 私有业务工具（框架不干预）。
package utils

// 缓存键构造。
func ReportKey(dev string) string { return "report:" + dev }

// NotifyKey 是单向遥测键。
func NotifyKey(dev string) string { return "notify:" + dev }

// CountKey 是上报计数键。
func CountKey(dev string) string { return "reports:" + dev }

// DeviceCountKey 是设备总数键。
func DeviceCountKey() string { return "devices_total" }

// CmdKey 是最近下发指令键。
func CmdKey(dev string) string { return "cmd:" + dev }
