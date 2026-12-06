// CEIS 业务模拟器：真实充电业务 + 心跳 + 离线/重连。
//
// 每个会话：登录 → 周期心跳 + 充电业务循环 → 主动断开（离线）→ 间隔后重连。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"example.com/ceis-client/gen/ceis/client"
	"example.com/ceis-client/handler"
	"example.com/ceis-client/internal/pb/ceis"
	"example.com/prism/pkg/assembly"
	"example.com/prism/pkg/interaction"
	"example.com/prism/pkg/session"
)

func main() {
	cfgPath := flag.String("config", "configs/client.toml", "runtime config path")
	device := flag.String("device", "DCPS-SIM", "device id")
	hb := flag.Duration("hb", 3*time.Second, "heartbeat interval")
	every := flag.Duration("every", 3*time.Second, "business cycle interval")
	sessionFor := flag.Duration("session", 15*time.Second, "online session duration")
	offlineFor := flag.Duration("offline", 5*time.Second, "offline duration before reconnect")
	terminals := flag.Int("terminals", 2, "terminals per device")
	rounds := flag.Int("rounds", 0, "offline rounds (0 = forever)")
	flag.Parse()

	logger := assembly.NewLogger(assembly.LogOptions{Level: slog.LevelInfo})
	cfg, err := assembly.Load(*cfgPath)
	if err != nil {
		logger.Error("load config", "err", err)
		os.Exit(1)
	}
	cfg.Service.Device = *device
	cfg.UI.Addr = ""

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	for round := 1; *rounds == 0 || round <= *rounds; round++ {
		if ctx.Err() != nil {
			return
		}
		rt, svc, beat, err := open(ctx, cfg, logger, *hb)
		if err != nil {
			logger.Error("连接失败", "device", *device, "err", err)
			sleep(ctx, *offlineFor)
			continue
		}
		logger.Info("会话开始", "device", *device, "round", round, "session", *sessionFor)

		end := time.Now().Add(*sessionFor)
		tick := time.NewTicker(*every)
		seq := 0
		for time.Now().Before(end) && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-tick.C:
				seq++
				cycle(ctx, svc, logger, *device, uint32(1+seq%*terminals), seq)
			}
		}
		tick.Stop()

		shut, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = rt.Shutdown(shut)
		cancel()
		logger.Info("模拟离线", "device", *device, "offline", *offlineFor)

		// 离线后发送应立即被拒绝
		callCtx, c2 := context.WithTimeout(context.Background(), time.Second)
		_, err = svc.Session().HeartbeatReqDcps(callCtx, &ceis.HeartbeatReqDcps{})
		c2()
		if errors.Is(err, session.ErrOffline) {
			logger.Info("离线发送被拒绝", "device", *device, "err", "peer offline")
		} else if err != nil {
			logger.Info("离线发送返回", "device", *device, "err", err.Error())
		}
		_ = beat
		sleep(ctx, *offlineFor)
	}
}

func open(ctx context.Context, cfg assembly.Config, logger *slog.Logger, hb time.Duration) (*assembly.Runtime, client.Service, *beat, error) {
	h := handler.New(logger)
	probe := client.NewService(nil, interaction.NewEgress(client.Protocol{}, 5*time.Second, interaction.RetryPolicy{}, nil))
	probe.RegisterRemoteCmdHandler(h)

	beatTask := &beat{every: hb}
	rt, err := assembly.Build(cfg, assembly.Blueprint{
		Protocol:  client.Protocol{},
		SetupPeer: client.RegisterSeq,
		Handlers:  probe.Handlers(),
		Tasks:     []interaction.Task{beatTask},
		Logger:    logger,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	if err := rt.Start(ctx); err != nil {
		return nil, nil, nil, err
	}
	svc := client.NewService(rt.Peers()[0], rt.Egress())
	if _, err := svc.Session().LoginReqDCPS(ctx, &ceis.LoginReqDCPS{
		DeviceSN: cfg.Service.Device, SwVersion: "1.0.0", ProtoVersion: 3,
	}); err != nil {
		shut, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = rt.Shutdown(shut)
		cancel()
		return nil, nil, nil, err
	}
	beatTask.Send = func(c context.Context) error {
		_, err := svc.Session().HeartbeatReqDcps(c, &ceis.HeartbeatReqDcps{})
		return err
	}
	return rt, svc, beatTask, nil
}

func cycle(ctx context.Context, svc client.Service, logger *slog.Logger, device string, terminal uint32, seq int) {
	// 1) 终端状态上报
	pileState := ceis.OCPSPileStateEnum(1 + seq%3)
	if err := svc.Telemetry().DcpspTermStateV3Req(ctx, &ceis.DcpspTermStateV3Req{
		Termlist: []*ceis.CeisTermStateV3PayloadM{{
			TerminalID: terminal, PileState: pileState, PlatState: 1,
		}},
		LimitPower: uint32(80 + seq%80),
	}); err != nil {
		logger.Error("终端状态上报失败", "err", err)
		return
	}

	// 2) 启动充电
	startSoc := float32(15 + seq*9%50)
	startKWh := float64(seq*31%800) / 10
	ans, err := svc.Order().DcpspOcpsStartOrderReq(ctx, &ceis.DcpspOcpsStartOrderReq{
		TerminalID: terminal, MeterID: 1,
		OrderSate:    ceis.DCPSOrderSateEnum_ORDER_SATE_NORMAL,
		GunInfo:      &ceis.OcpsGunBaseInfoState{GunState: uint32(pileState)},
	})
	if err != nil {
		logger.Error("启动充电失败", "terminal", terminal, "err", err)
		return
	}
	order := ans.GetOrderID()
	logger.Info("业务: 启动充电",
		"device", device, "terminal", terminal, "order", order,
		"startSoc", fmt.Sprintf("%.0f%%", startSoc), "startKWh", fmt.Sprintf("%.1f", startKWh))

	// 3) 启动成功回执（带 BMS 信息）
	if _, err := svc.Order().DcpspOcpsStartSuccessReq(ctx, &ceis.DcpspOcpsStartSuccessReq{
		TerminalID: terminal, MeterID: 1, OrderID: order,
		StartSoc: startSoc, StartMeterReadOut: startKWh,
		Vin:      fmt.Sprintf("LSV%010d", seq),
		BmsInfo:  &ceis.OcpsBmsInfo{BmsState: 2},
	}); err != nil {
		logger.Error("启动回执失败", "err", err)
		return
	}

	// 4) 充电中周期上报（2 次，模拟真实推进）
	for i := 0; i < 2; i++ {
		time.Sleep(700 * time.Millisecond)
		if err := svc.Telemetry().DcpspOcpsChargingOrderV2Req(ctx, &ceis.DcpspOcpsChargingOrderV2Req{
			TerminalID: terminal,
			OrderSate:  ceis.DCPSOrderSateEnum_ORDER_SATE_NORMAL,
			OrderRunning: &ceis.DcpspOrderRunM{
				OrderID: order,
				RunningOrder: &ceis.DcpspRunningOrderM{
					NowSoc:      uint32(startSoc) + uint32(i*12),
					VolMeasured: 380,
					CurMeasured: uint32(50 + i*10),
					BmsTempMax:  uint32(28 + i),
				},
			},
		}); err != nil {
			logger.Error("充电中上报失败", "err", err)
			return
		}
	}

	// 5) 停止充电
	if _, err := svc.Order().DcpspOcpsStopOrderReq(ctx, &ceis.DcpspOcpsStopOrderReq{
		TerminalID: terminal, MeterID: 1,
		OrderSate:       ceis.DCPSOrderSateEnum_ORDER_SATE_NORMAL,
		OrderStop:       &ceis.OcpsOrderStopM{OrderStopTime: uint32(time.Now().Unix())},
		OrderStopSate:   ceis.DCPSOrderStopSateEnum_ORDER_STOP_NORMAL,
	}); err != nil {
		logger.Error("停止充电失败", "err", err)
		return
	}
	logger.Info("业务: 停止充电", "device", device, "terminal", terminal, "order", order)

	// 6) 订单结算
	if _, err := svc.Order().DcpspOcpsOrderResultReq(ctx, &ceis.DcpspOcpsOrderResultReq{
		TerminalID: terminal, MeterID: 1, OrderID: order,
	}); err != nil {
		logger.Error("订单结算失败", "err", err)
		return
	}
	// 7) 应用信息上报
	if _, err := svc.Telemetry().DcpspAppsReq(ctx, &ceis.DcpspAppsReq{TerminalID: terminal}); err != nil {
		logger.Error("应用信息上报失败", "err", err)
	}
}

// beat 是模拟器自己的心跳任务。
type beat struct {
	mu    sync.Mutex
	every time.Duration
	Send  func(context.Context) error
}

func (b *beat) Name() string { return "heartbeat" }

func (b *beat) Interval() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.every
}

func (b *beat) Run(c *interaction.Context) error {
	b.mu.Lock()
	send := b.Send
	b.mu.Unlock()
	if send == nil {
		return nil
	}
	return send(c.Ctx())
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
