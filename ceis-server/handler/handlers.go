// Package handler 是 CEIS 服务端的业务实现。
//
// 业务模型：每台 DCPS 下有若干充电枪（terminal），枪有状态机与实时计量数据。
// 订单从 0x0A 开始、由 0x0B 周期上报推进计量、以 0x0C 停止、用 0x0D 结算。
package handler

import (
	"fmt"
	"log/slog"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"example.com/ceis-server/internal/pb/ceis"
	"example.com/prism/pkg/interaction"
)

// Order 是一笔充电订单的运行时状态。
type Order struct {
	ID        string
	Device    string
	Terminal  uint32
	Meter     uint32
	Start     time.Time
	StartSoc  float32
	StartKWh  float64
	Soc       float32
	KWh       float64
	Power     float32 // kW
	Voltage   float32
	Current   float32
	Closed    bool
	StopTime  time.Time
}

type device struct {
	SN         string
	LastSeen   time.Time
	Online     bool
	GunState   uint32
	LimitPower uint32
}

// Handlers 实现生成的 Session / Telemetry / Order 三组接口。
type Handlers struct {
	Log *slog.Logger

	mu       sync.Mutex
	devices  map[string]*device
	orders   map[string]*Order               // orderID -> 订单
	active   map[string]string               // device#terminal -> orderID
	orderSeq atomic.Uint64
}

// New 构造业务实现。
func New(log *slog.Logger) *Handlers {
	return &Handlers{
		Log:     log,
		devices: map[string]*device{},
		orders:  map[string]*Order{},
		active:  map[string]string{},
	}
}

func key(dev string, terminal uint32) string { return fmt.Sprintf("%s#%d", dev, terminal) }

func now() *ceis.DateTime { return &ceis.DateTime{Millis: uint64(time.Now().UnixMilli())} }

// ---------------------------------------------------------------------------
// session
// ---------------------------------------------------------------------------

func (h *Handlers) LoginReqDCPS(c *interaction.Context, req *ceis.LoginReqDCPS) (*ceis.LoginAnsDcps, error) {
	h.mu.Lock()
	d := h.devices[req.DeviceSN]
	if d == nil {
		d = &device{SN: req.DeviceSN, GunState: 0, LimitPower: 120}
		h.devices[req.DeviceSN] = d
	}
	d.Online = true
	d.LastSeen = time.Now()
	online := 0
	for _, x := range h.devices {
		if x.Online {
			online++
		}
	}
	h.mu.Unlock()

	h.Log.Info("业务: 设备上线",
		"device", req.DeviceSN, "sw", req.SwVersion, "proto", req.ProtoVersion,
		"deviceType", req.DeviceType.String(), "online", online)
	return &ceis.LoginAnsDcps{Ans: ceis.AnsResult_successAns, RespTime: uint32(time.Now().Unix())}, nil
}

func (h *Handlers) ConfigV3Req(_ *interaction.Context, req *ceis.ConfigV3Req) (*ceis.ConfigAns, error) {
	var cfgID uint32
	if req.LcrConf != nil {
		cfgID = req.LcrConf.GetConfigID()
	}
	h.Log.Info("业务: 配置上报", "msg_id", req.MsgId, "configID", cfgID)
	return &ceis.ConfigAns{}, nil
}

func (h *Handlers) HeartbeatReqDcps(_ *interaction.Context, req *ceis.HeartbeatReqDcps) (*ceis.HeartbeatAnsDcps, error) {
	return &ceis.HeartbeatAnsDcps{}, nil
}

// ---------------------------------------------------------------------------
// telemetry
// ---------------------------------------------------------------------------

func (h *Handlers) DcpspTermStateV3Req(c *interaction.Context, req *ceis.DcpspTermStateV3Req) error {
	h.mu.Lock()
	dev := c.DeviceID
	var states []string
	for _, t := range req.Termlist {
		states = append(states, fmt.Sprintf("gun%d(pile=%d gun=%d)", t.TerminalID, t.GetPileState(), t.GetPlatState()))
	}
	if d := h.devices[dev]; d != nil {
		if req.LimitPower > 0 {
			d.LimitPower = req.LimitPower
		}
		d.LastSeen = time.Now()
	}
	h.mu.Unlock()

	h.Log.Info("业务: 终端状态上报", "device", dev, "guns", len(req.Termlist),
		"limitPower", req.LimitPower, "states", states)
	return nil
}

func (h *Handlers) DcpspAppsReq(_ *interaction.Context, req *ceis.DcpspAppsReq) (*ceis.DcpspAppsAns, error) {
	h.Log.Info("业务: 应用信息上报", "terminal", req.TerminalID, "apps", len(req.Apps))
	return &ceis.DcpspAppsAns{}, nil
}

func (h *Handlers) DcpspADModuleReq(c *interaction.Context, req *ceis.DcpspADModuleReq) error {
	h.Log.Info("业务: 广告模块上报", "device", c.DeviceID,
		"ads", len(req.ADModuleAList), "plays", len(req.AdmodulePList))
	return nil
}

// DcpspOcpsChargingOrderV2Req 是订单进行中的周期上报：推进计量数据。
func (h *Handlers) DcpspOcpsChargingOrderV2Req(c *interaction.Context, req *ceis.DcpspOcpsChargingOrderV2Req) error {
	h.mu.Lock()
	o := h.lookup(c.DeviceID, req.TerminalID)
	if o == nil {
		h.mu.Unlock()
		h.Log.Warn("业务: 充电上报但没有活动订单", "device", c.DeviceID, "terminal", req.TerminalID)
		return nil
	}
	// 按真实物理关系推进：功率 -> 电量 -> SOC
	o.Power = float32(40 + math.Mod(float64(time.Since(o.Start).Seconds())*7, 60))
	o.Voltage = 380
	o.Current = o.Power * 1000 / o.Voltage
	elapsed := time.Since(o.Start).Hours()
	o.KWh = float64(o.Power) * elapsed
	o.Soc = o.StartSoc + float32(elapsed*60)*20
	if o.Soc > 100 {
		o.Soc = 100
	}
	snap := *o
	h.mu.Unlock()

	h.Log.Info("业务: 充电中上报",
		"order", snap.ID, "terminal", snap.Terminal,
		"soc", fmt.Sprintf("%.1f%%", snap.Soc),
		"power", fmt.Sprintf("%.1fkW", snap.Power),
		"kwh", fmt.Sprintf("%.3f", snap.KWh),
		"voltage", snap.Voltage, "current", fmt.Sprintf("%.1fA", snap.Current))
	return nil
}

// ---------------------------------------------------------------------------
// order
// ---------------------------------------------------------------------------

func (h *Handlers) DcpspOcpsStartOrderReq(c *interaction.Context, req *ceis.DcpspOcpsStartOrderReq) (*ceis.DcpspOcpsStartOrderAns, error) {
	dev := c.DeviceID
	k := key(dev, req.TerminalID)

	h.mu.Lock()
	if id, ok := h.active[k]; ok {
		o := h.orders[id]
		h.mu.Unlock()
		h.Log.Warn("业务: 启动充电被拒绝，枪已被占用", "device", dev, "terminal", req.TerminalID, "order", o.ID)
		return nil, fmt.Errorf("terminal %d busy with order %s", req.TerminalID, o.ID)
	}
	id := fmt.Sprintf("ORD-%s-%04d", shortID(dev), h.orderSeq.Add(1))
	soc := float32(18 + h.orderSeq.Load()*11%40)
	startKWh := float64(h.orderSeq.Load()*37%900) / 10
	o := &Order{
		ID: id, Device: dev, Terminal: req.TerminalID, Meter: req.MeterID,
		Start: time.Now(), StartSoc: soc, Soc: soc, StartKWh: startKWh,
		Power: 60, Voltage: 380, Current: 60 * 1000 / 380,
	}
	h.orders[id] = o
	h.active[k] = id
	h.mu.Unlock()

	h.Log.Info("业务: 启动充电",
		"order", id, "device", dev, "terminal", req.TerminalID, "meter", req.MeterID,
		"startSoc", fmt.Sprintf("%.0f%%", soc), "startKWh", fmt.Sprintf("%.1f", startKWh),
		"gunState", req.GetGunInfo().GetGunState())
	return &ceis.DcpspOcpsStartOrderAns{OrderID: id, RespTime: now()}, nil
}

func (h *Handlers) DcpspOcpsStartSuccessReq(c *interaction.Context, req *ceis.DcpspOcpsStartSuccessReq) (*ceis.DcpspOcpsStartSuccessAns, error) {
	h.Log.Info("业务: 启动成功回执",
		"order", req.OrderID, "device", c.DeviceID, "terminal", req.TerminalID,
		"soc", fmt.Sprintf("%.0f%%", req.StartSoc),
		"meterReadOut", fmt.Sprintf("%.2f", req.StartMeterReadOut),
		"vin", req.Vin, "bmsState", req.GetBmsInfo().GetBmsState())
	return &ceis.DcpspOcpsStartSuccessAns{}, nil
}

func (h *Handlers) DcpspOcpsStopOrderReq(c *interaction.Context, req *ceis.DcpspOcpsStopOrderReq) (*ceis.DcpspOcpsStopOrderAns, error) {
	k := key(c.DeviceID, req.TerminalID)
	h.mu.Lock()
	id, ok := h.active[k]
	if !ok {
		h.mu.Unlock()
		h.Log.Warn("业务: 停止充电但无活动订单", "device", c.DeviceID, "terminal", req.TerminalID)
		return nil, fmt.Errorf("no active order on terminal %d", req.TerminalID)
	}
	o := h.orders[id]
	o.Closed = true
	o.StopTime = time.Now()
	delete(h.active, k)
	dur := o.StopTime.Sub(o.Start)
	snap := *o
	h.mu.Unlock()

	h.Log.Info("业务: 停止充电",
		"order", snap.ID, "terminal", req.TerminalID,
		"duration", dur.Round(time.Second).String(),
		"kwh", fmt.Sprintf("%.3f", snap.KWh), "soc", fmt.Sprintf("%.0f%%", snap.Soc),
		"stopReason", req.GetOrderStopSate().String())
	return &ceis.DcpspOcpsStopOrderAns{OrderID: snap.ID, RespTime: now()}, nil
}

func (h *Handlers) DcpspOcpsOrderResultReq(c *interaction.Context, req *ceis.DcpspOcpsOrderResultReq) (*ceis.DcpspOcpsOrderResultAns, error) {
	h.mu.Lock()
	o := h.orders[req.OrderID]
	if o == nil {
		h.mu.Unlock()
		h.Log.Warn("业务: 结算未知订单", "order", req.OrderID)
		return nil, fmt.Errorf("unknown order %s", req.OrderID)
	}
	endKWh := o.StartKWh + float64(o.KWh)
	stopSoc := o.Soc
	snap := *o
	dur := snap.StopTime.Sub(snap.Start)
	h.mu.Unlock()

	money := float64(snap.KWh) * 1.2
	h.Log.Info("业务: 订单结算",
		"order", snap.ID, "device", c.DeviceID, "terminal", req.TerminalID,
		"startKWh", fmt.Sprintf("%.2f", snap.StartKWh), "stopKWh", fmt.Sprintf("%.2f", endKWh),
		"totalKWh", fmt.Sprintf("%.3f", snap.KWh),
		"soc", fmt.Sprintf("%.0f%%→%.0f%%", snap.StartSoc, stopSoc),
		"duration", dur.Round(time.Second).String(),
		"amount", fmt.Sprintf("%.2f元", money))
	return &ceis.DcpspOcpsOrderResultAns{OrderID: snap.ID, RespTime: now()}, nil
}

// ---------------------------------------------------------------------------

func (h *Handlers) lookup(dev string, terminal uint32) *Order {
	if id, ok := h.active[key(dev, terminal)]; ok {
		return h.orders[id]
	}
	return nil
}

func shortID(s string) string {
	if len(s) <= 6 {
		return s
	}
	return s[len(s)-6:]
}
