// OGCP 充电点模拟器：注册 → 交易循环（授权/开始/计量/停止/结算）。
package main

import (
	appp "example.com/ogcp-client/p"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"example.com/ogcp-client/gen/ogcp/client"
	handlersession "example.com/ogcp-client/handler/session"
	handlertelemetry "example.com/ogcp-client/handler/telemetry"
	handlerremote "example.com/ogcp-client/handler/remote_cmd"
	"example.com/ogcp-pb/ogcp"
	"github.com/lucas-sw/prism/pkg/assembly"
	"github.com/lucas-sw/prism/pkg/session"
)

func main() {
	cfgPath := flag.String("config", "proto/ogcp.toml", "runtime config")
	cpID := flag.String("cp", "CP-0001", "charge point id")
	connectors := flag.Int("connectors", 2, "connector count")
	every := flag.Duration("every", 9*time.Second, "transaction interval")
	rounds := flag.Int("rounds", 0, "transactions to run (0 = forever)")
	flag.Parse()

	logger := assembly.NewLogger(assembly.LogOptions{Level: slog.LevelInfo})
	cfg, err := assembly.Load(*cfgPath)
	if err != nil {
		logger.Error("load config", "err", err)
		os.Exit(1)
	}
	cfg.Service.ClientID = *cpID
	cfg.UI.Addr = ""

	// ① Build：先拿到 Runtime，才能建 Service
	var svc client.Service
	rt, err := assembly.Build(cfg, assembly.Blueprint{
		Protocol:  client.Protocol{},
		SetupPeer: client.RegisterSeq,
		Logger:    logger,
		OnReconnect: func(ctx context.Context, peer *session.Peer) error {
			// svc 绑定的是动态连接视图，重连后无需重建，只需重新登录。
			if _, err := svc.Session().BootNotificationReq(ctx, &ogcp.BootNotificationReq{
				ChargePointId: *cpID, ChargePointVendor: "PrismEV", ChargePointModel: "CP-X1",
				FirmwareVersion: "2.0.0", SerialNumber: *cpID + "-SN",
			}); err != nil {
				logger.Error("重连注册失败", "err", err)
				return err
			}
			logger.Info("重连后重新注册成功", "cp", *cpID)
			return nil
		},
	})
	if err != nil {
		logger.Error("build", "err", err)
		os.Exit(1)
	}

	// ② Service：绑定动态连接，全生命周期只创建一次
	svc = client.NewService(rt.ClientConn(), rt.Egress())

	if err := appp.Init(appp.Options{Log: logger, Svc: svc}); err != nil {
		logger.Error("p init", "err", err)
		os.Exit(1)
	}
	defer appp.Close()

	// ③ handler 注入 svc 与业务数据
	remote := handlerremote.New()
	handlerSession := handlersession.New()
	handlerSession.ClientID = *cpID
	handlerTelemetry := handlertelemetry.New()
	handlerTelemetry.ClientID = *cpID
	handlerTelemetry.Connectors = *connectors

	// ④ 注册入站处理与周期任务
	svc.RegisterRemoteCmdHandler(remote)
	if err := rt.RegisterHandlers(svc.Handlers()); err != nil {
		logger.Error("register handlers", "err", err)
		os.Exit(1)
	}
	if err := rt.RegisterTasks(client.RegisterSessionTasks(svc, handlerSession)...); err != nil {
		logger.Error("register session tasks", "err", err)
		os.Exit(1)
	}
	if err := rt.RegisterTasks(client.RegisterTelemetryTasks(svc, handlerTelemetry)...); err != nil {
		logger.Error("register telemetry tasks", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := rt.Start(ctx); err != nil {
		logger.Error("start", "err", err)
		os.Exit(1)
	}
	defer func() {
		shut, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		_ = rt.Shutdown(shut)
	}()

	ans, err := svc.Session().BootNotificationReq(ctx, &ogcp.BootNotificationReq{
		ChargePointId: *cpID, ChargePointVendor: "PrismEV", ChargePointModel: "CP-X1",
		FirmwareVersion: "2.0.0", SerialNumber: *cpID + "-SN",
	})
	if err != nil {
		logger.Error("注册失败", "err", err)
		os.Exit(1)
	}
	logger.Info("注册成功", "cp", *cpID, "state", ans.GetState().String(), "hb", ans.GetHeartbeatIntervalS())
	rt.Scheduler().Resume() // 登录完成，开启周期任务

	for i := 1; i <= *connectors; i++ {
		_ = svc.Session().StatusNotificationReq(ctx, &ogcp.StatusNotificationReq{
			ConnectorId: uint32(i), Status: ogcp.ConnectorStatus_CONNECTOR_IDLE, ErrorCode: "NoError",
			UpdatedAt: &ogcp.Timestamp{Millis: uint64(time.Now().UnixMilli())},
		})
	}

	tick := time.NewTicker(*every)
	defer tick.Stop()
	done := 0
	for {
		for i := 1; i <= *connectors; i++ {
			if ctx.Err() != nil {
				return
			}
			runTransaction(ctx, svc, logger, *cpID, uint32(i), remote, i)
			done++
			if *rounds > 0 && done >= *rounds {
				logger.Info("模拟结束", "transactions", done)
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func runTransaction(ctx context.Context, svc client.Service, log *slog.Logger, cpID string, conn uint32, remote *handlerremote.Handlers, seed int) {
	if svc == nil {
		return
	}
	meterStart := uint32(1000 + seed*777)
	idTag := fmt.Sprintf("EV-%04d", seed)

	auth, err := svc.Order().AuthorizeReq(ctx, &ogcp.AuthorizeReq{IdTag: idTag, ConnectorId: conn})
	if err != nil {
		log.Error("授权失败", "err", err)
		return
	}
	log.Info("业务: 授权通过", "cp", cpID, "idTag", idTag, "ref", auth.GetAuthRef())

	start, err := svc.Order().StartTransactionReq(ctx, &ogcp.StartTransactionReq{
		ConnectorId: conn, IdTag: idTag, MeterStartWh: meterStart,
		StartedAt: &ogcp.Timestamp{Millis: uint64(time.Now().UnixMilli())},
	})
	if err != nil {
		log.Error("开始交易失败", "err", err)
		return
	}
	tx := start.GetTransactionId()
	log.Info("业务: 开始充电", "cp", cpID, "tx", tx, "connector", conn, "meterStart", meterStart)

	energy := meterStart
	soc := uint32(20)
	for i := 0; i < 3; i++ {
		time.Sleep(700 * time.Millisecond)
		energy += 900
		soc += 8
		limit := remote.LimitA()
		if err := svc.Telemetry().MeterValuesReq(ctx, &ogcp.MeterValuesReq{
			ConnectorId: conn, TransactionId: tx,
			Samples: []*ogcp.MeterSample{{
				EnergyWh: uint64(energy), PowerW: limit * 380, Voltage: 380,
				CurrentMa: limit * 1000, Soc: soc,
				SampledAt: &ogcp.Timestamp{Millis: uint64(time.Now().UnixMilli())},
			}},
		}); err != nil {
			log.Error("计量上报失败", "err", err)
			return
		}
		log.Info("业务: 计量上报", "cp", cpID, "tx", tx,
			"soc", fmt.Sprintf("%d%%", soc),
			"power", fmt.Sprintf("%.1fkW", float64(limit*380)/1000),
			"energy", fmt.Sprintf("%.3fkWh", float64(energy)/1000),
			"limitA", limit)
	}

	if _, err := svc.Order().StopTransactionReq(ctx, &ogcp.StopTransactionReq{
		TransactionId: tx, MeterStopWh: energy,
		Reason:    ogcp.StopReason_STOP_REASON_LOCAL,
		StoppedAt: &ogcp.Timestamp{Millis: uint64(time.Now().UnixMilli())},
	}); err != nil {
		log.Error("停止交易失败", "err", err)
		return
	}
	log.Info("业务: 结束充电", "cp", cpID, "tx", tx, "meterStop", energy)

	if err := svc.Order().TransactionSettledReq(ctx, &ogcp.TransactionSettledReq{
		TransactionId: tx, TotalWh: uint64(energy - meterStart),
		TotalCost: (energy - meterStart) * 3 / 10, DurationS: 2,
	}); err != nil {
		log.Warn("结算上报失败", "err", err)
	}
}
