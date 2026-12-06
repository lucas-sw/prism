// Package order 是 CEIS 充电订单业务：启动、停止、结算结果。
package order

import (
	"fmt"
	"time"

	"example.com/ceis-pb/ceis"
	appdb "example.com/ceis-server/db"
	appp "example.com/ceis-server/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 OrderHandler。
type Handlers struct{}

// New 构造业务实现。
func New() *Handlers { return &Handlers{} }

// DcpspOcpsStartOrderReq 启动订单：分配订单号并落库。
func (h *Handlers) DcpspOcpsStartOrderReq(c *interaction.Context, req *ceis.DcpspOcpsStartOrderReq) (*ceis.DcpspOcpsStartOrderAns, error) {
	sn := c.ClientID
	orderNo := fmt.Sprintf("ORD-%d", time.Now().UnixMilli())
	now := time.Now().UnixMilli()

	if _, err := appp.DB.Orders.Insert(c.Ctx(), &appdb.Orders{
		DeviceSn:    sn,
		OrderNo:     orderNo,
		State:       "CHARGING",
		StartedAtMs: now,
	}); err != nil {
		appp.Log.Warn("订单落库失败", "sn", sn, "err", err)
	}
	// 进行中订单号缓存，供充电过程上报关联
	appp.Cache.KV.SetString("order:"+sn, orderNo)

	appp.Log.Info("业务: 启动订单", "sn", sn, "order", orderNo,
		"terminal", req.GetTerminalID(), "meter", req.GetMeterID())
	return &ceis.DcpspOcpsStartOrderAns{
		OrderID:  orderNo,
		RespTime: &ceis.DateTime{Millis: uint64(now)},
	}, nil
}

// DcpspOcpsStopOrderReq 停止订单：更新订单状态与结束时间。
func (h *Handlers) DcpspOcpsStopOrderReq(c *interaction.Context, req *ceis.DcpspOcpsStopOrderReq) (*ceis.DcpspOcpsStopOrderAns, error) {
	sn := c.ClientID
	now := time.Now().UnixMilli()

	orderNo, ok := appp.Cache.KV.GetString("order:" + sn)
	if !ok {
		orderNo = ""
	}
	if orderNo != "" {
		_, _ = appp.DB.Orders.Update().
			SetState("STOPPED").SetStoppedAtMs(now).
			Where(appdb.OrdersCol.OrderNo.Eq(orderNo)).Exec(c.Ctx())
	}

	appp.Log.Info("业务: 停止订单", "sn", sn, "order", orderNo)
	return &ceis.DcpspOcpsStopOrderAns{
		OrderID:  orderNo,
		RespTime: &ceis.DateTime{Millis: uint64(now)},
	}, nil
}

// DcpspOcpsOrderResultReq 订单结算结果。
func (h *Handlers) DcpspOcpsOrderResultReq(c *interaction.Context, req *ceis.DcpspOcpsOrderResultReq) (*ceis.DcpspOcpsOrderResultAns, error) {
	orderNo := req.GetOrderID()
	if orderNo == "" {
		orderNo, _ = appp.Cache.KV.GetString("order:" + c.ClientID)
	}
	_, _ = appp.DB.Orders.Update().
		SetState("SETTLED").
		Where(appdb.OrdersCol.OrderNo.Eq(orderNo)).Exec(c.Ctx())

	appp.Log.Info("业务: 订单结算", "sn", c.ClientID, "order", orderNo,
		"result", req.GetSettlementResult().String())
	return &ceis.DcpspOcpsOrderResultAns{
		OrderID:  orderNo,
		RespTime: &ceis.DateTime{Millis: uint64(time.Now().UnixMilli())},
	}, nil
}

// DcpspOcpsStartSuccessReq 启动成功确认。
func (h *Handlers) DcpspOcpsStartSuccessReq(c *interaction.Context, req *ceis.DcpspOcpsStartSuccessReq) (*ceis.DcpspOcpsStartSuccessAns, error) {
	appp.Log.Info("业务: 启动成功", "sn", c.ClientID, "order", req.GetOrderID(),
		"soc", req.GetStartSoc(), "meter", req.GetStartMeterReadOut())
	return &ceis.DcpspOcpsStartSuccessAns{OrderID: req.GetOrderID()}, nil
}
