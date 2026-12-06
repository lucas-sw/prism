// Package telemetry 是 CEIS 遥测业务：终端状态、应用、AD 模块、充电过程。
package telemetry

import (
	"time"

	"example.com/ceis-pb/ceis"
	appdb "example.com/ceis-server/db"
	appp "example.com/ceis-server/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 TelemetryHandler。
type Handlers struct{}

// New 构造业务实现。
func New() *Handlers { return &Handlers{} }

// DcpspTermStateV3Req 终端状态（单向）：更新在线状态，异常时记告警。
func (h *Handlers) DcpspTermStateV3Req(c *interaction.Context, req *ceis.DcpspTermStateV3Req) error {
	sn := c.ClientID
	_, _ = appp.DB.Terminals.Update().
		SetLastSeenMs(time.Now().UnixMilli()).
		Where(appdb.TerminalsCol.DeviceSn.Eq(sn)).Exec(c.Ctx())

	appp.Log.Info("业务: 终端状态", "sn", sn,
		"terminals", len(req.GetTermlist()), "limit_power", req.GetLimitPower())
	return nil
}

// DcpspAppsReq 应用列表查询。
func (h *Handlers) DcpspAppsReq(c *interaction.Context, req *ceis.DcpspAppsReq) (*ceis.DcpspAppsAns, error) {
	appp.Log.Info("业务: 应用列表", "sn", c.ClientID)
	return &ceis.DcpspAppsAns{
		CurrentTime: &ceis.DateTime{Millis: uint64(time.Now().UnixMilli())},
	}, nil
}

// DcpspADModuleReq AD 模块数据（单向）。
func (h *Handlers) DcpspADModuleReq(c *interaction.Context, req *ceis.DcpspADModuleReq) error {
	appp.Log.Info("业务: AD 模块", "sn", c.ClientID,
		"modules", len(req.GetADModuleAList()))
	return nil
}

// DcpspOcpsChargingOrderV2Req 充电过程上报（单向）：采样落库。
func (h *Handlers) DcpspOcpsChargingOrderV2Req(c *interaction.Context, req *ceis.DcpspOcpsChargingOrderV2Req) error {
	sn := c.ClientID
	run := req.GetOrderRunning()
	orderNo := run.GetOrderID()
	if orderNo == "" {
		orderNo, _ = appp.Cache.KV.GetString("order:" + sn)
	}
	now := time.Now().UnixMilli()

	var soc, energy int64
	var voltage, current float64
	if ro := run.GetRunningOrder(); ro != nil {
		soc = int64(ro.GetNowSoc())
		voltage = float64(ro.GetVolMeasured()) / 10
		current = float64(ro.GetCurMeasured()) / 10
	}
	if st := run.GetOrderSettlement(); st != nil {
		energy = int64(st.GetStopMeterReadOut())
	}

	power := voltage * current / 1000
	if _, err := appp.DB.ChargingSamples.Insert(c.Ctx(), &appdb.ChargingSamples{
		DeviceSn:    sn,
		Soc:         soc,
		Voltage:     voltage,
		CurrentA:    current,
		PowerKw:     power,
		EnergyWh:    energy,
		SampledAtMs: now,
	}); err != nil {
		appp.Log.Warn("充电采样落库失败", "sn", sn, "err", err)
	}

	appp.Log.Info("业务: 充电过程", "sn", sn, "order", orderNo,
		"soc", soc, "voltage", voltage, "current", current, "power_kw", power)
	return nil
}
