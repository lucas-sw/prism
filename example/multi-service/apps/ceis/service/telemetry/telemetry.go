// Package telemetry 是 ceis 的重业务引擎：上报落地、计数与查询。
package telemetry

import (
	"strconv"
	"sync"

	"example.com/multi-service/apps/ceis/utils"
	"example.com/multi-service/internal/gen/p"
)

// Engine 维护设备上报状态（缓存为唯一数据源）。
type Engine struct {
	mu sync.RWMutex
}

// New 构造引擎。
func New() *Engine { return &Engine{} }

// Record 记录一次上报或遥测，返回该设备累计上报次数。
func (e *Engine) Record(dev, kind, payload string) int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := p.SvcCeis.Cache
	c.Set(kind, []byte(payload))
	n := e.countLocked(dev) + 1
	c.Set(utils.CountKey(dev), []byte(strconv.FormatInt(n, 10)))
	if _, seen := c.Get("seen:" + dev); !seen {
		c.Set("seen:"+dev, []byte("1"))
		total := int64(0)
		if raw, ok := c.Get(utils.DeviceCountKey()); ok {
			total, _ = strconv.ParseInt(string(raw), 10, 64)
		}
		c.Set(utils.DeviceCountKey(), []byte(strconv.FormatInt(total+1, 10)))
	}
	return n
}

// Last 返回设备最近一次上报。
func (e *Engine) Last(dev string) ([]byte, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return p.SvcCeis.Cache.Get(utils.ReportKey(dev))
}

// Count 返回设备累计上报次数。
func (e *Engine) Count(dev string) int64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.countLocked(dev)
}

// MarkCmd 记录最近一次下发指令。
func (e *Engine) MarkCmd(dev, cmd string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p.SvcCeis.Cache.Set(utils.CmdKey(dev), []byte(cmd))
}

// countLocked 读取上报计数（调用方持锁）。
func (e *Engine) countLocked(dev string) int64 {
	raw, ok := p.SvcCeis.Cache.Get(utils.CountKey(dev))
	if !ok {
		return 0
	}
	n, _ := strconv.ParseInt(string(raw), 10, 64)
	return n
}
