// CEIS 终端模拟器：登录 → 上送状态 → 启动订单 → 充电采样 → 停止订单 → 结算。
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	appcache "example.com/ceis-client/cache"
	client "example.com/ceis-client/gen/ceis/client"
	handlerRemote "example.com/ceis-client/handler/remote_cmd"
	handlerSession "example.com/ceis-client/handler/session"
	appp "example.com/ceis-client/p"
	"example.com/ceis-pb/ceis"
	"github.com/lucas-sw/prism/pkg/assembly"
	pkgcache "github.com/lucas-sw/prism/pkg/cache"
	prismsession "github.com/lucas-sw/prism/pkg/session"
)

func main() {
	cfgPath := flag.String("config", "proto/ceis.toml", "runtime config")
	sn := flag.String("sn", "", "override service.client_id")
	every := flag.Duration("every", 12*time.Second, "charging cycle interval")
	flag.Parse()

	logger := assembly.NewLogger(assembly.LogOptions{Level: slog.LevelInfo})
	cfg, err := assembly.Load(*cfgPath)
	if err != nil {
		logger.Error("load config", "err", err)
		os.Exit(1)
	}
	if *sn != "" {
		cfg.Service.ClientID = *sn
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var svc client.Service
	rt, err := assembly.Build(cfg, assembly.Blueprint{
		Protocol:  client.Protocol{},
		SetupPeer: client.RegisterSeq,
		OnReconnect: func(ctx context.Context, peer *prismsession.Peer) error {
			if _, err := svc.Session().LoginReqDCPS(ctx, &ceis.LoginReqDCPS{
				DeviceSN: cfg.Service.ClientID, SwVersion: "1.0.0",
			}); err != nil {
				logger.Error("relogin", "err", err)
				return err
			}
			logger.Info("relogin ok", "sn", cfg.Service.ClientID)
			return nil
		},
		Logger: logger,
	})
	if err != nil {
		logger.Error("build", "err", err)
		os.Exit(1)
	}

	svc = client.NewService(rt.ClientConn(), rt.Egress())

	cacheStore := appcache.New(pkgcache.New(
		pkgcache.WithShards(cfg.Cache.Shards),
		pkgcache.WithTTL(cfg.Cache.DefaultTTLDuration),
		pkgcache.WithMaxEntries(cfg.Cache.MaxEntries),
	))
	if err := appp.Init(appp.Options{Log: logger, Svc: svc, Cache: cacheStore}); err != nil {
		logger.Error("p init", "err", err)
		os.Exit(1)
	}
	defer appp.Close()

	remote := handlerRemote.New()
	sessionH := handlerSession.New()
	sessionH.ClientID = cfg.Service.ClientID
	sessionH.Init()

	svc.RegisterRemoteCmdHandler(remote)
	if err := rt.RegisterHandlers(svc.Handlers()); err != nil {
		logger.Error("register handlers", "err", err)
		os.Exit(1)
	}
	if err := rt.RegisterTasks(client.RegisterSessionTasks(svc, sessionH)...); err != nil {
		logger.Error("register tasks", "err", err)
		os.Exit(1)
	}

	if err := rt.Start(ctx); err != nil {
		logger.Error("start", "err", err)
		os.Exit(1)
	}
	defer func() {
		shut, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = rt.Shutdown(shut)
	}()

	if _, err := svc.Session().LoginReqDCPS(ctx, &ceis.LoginReqDCPS{
		DeviceSN: cfg.Service.ClientID, SwVersion: "1.0.0",
	}); err != nil {
		logger.Error("login", "err", err)
		os.Exit(1)
	}
	logger.Info("注册成功", "sn", cfg.Service.ClientID)
	rt.Scheduler().Resume()

	// 上送终端状态（单向）
	_ = svc.Telemetry().DcpspTermStateV3Req(ctx, &ceis.DcpspTermStateV3Req{LimitPower: remote.LimitPower()})

	tick := time.NewTicker(*every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		runCycle(ctx, svc, cfg.Service.ClientID, remote.LimitPower(), logger)
	}
}

// runCycle 跑一笔完整充电订单。
func runCycle(ctx context.Context, svc client.Service, sn string, limitW uint32, log *slog.Logger) {
	start, err := svc.Order().DcpspOcpsStartOrderReq(ctx, &ceis.DcpspOcpsStartOrderReq{TerminalID: 1, MeterID: 1})
	if err != nil {
		log.Warn("启动订单失败", "err", err)
		return
	}
	orderNo := start.GetOrderID()
	log.Info("业务: 订单已创建", "sn", sn, "order", orderNo)

	if _, err := svc.Order().DcpspOcpsStartSuccessReq(ctx, &ceis.DcpspOcpsStartSuccessReq{
		OrderID: orderNo, OcpsSate: ceis.DCPSOcpsStateM_OCPS_STATE_CHARGING,
		StartMeterReadOut: 1000, StartSoc: 20,
	}); err != nil {
		log.Warn("启动确认失败", "err", err)
	}

	soc := uint32(20)
	for i := 0; i < 3; i++ {
		time.Sleep(800 * time.Millisecond)
		soc += 10
		voltage := uint32(3800) // 0.1V
		current := uint32(limitW * 100 / 38)
		if err := svc.Telemetry().DcpspOcpsChargingOrderV2Req(ctx, &ceis.DcpspOcpsChargingOrderV2Req{
			TerminalID: 1,
			OrderRunning: &ceis.DcpspOrderRunM{
				OrderID: orderNo,
				RunningOrder: &ceis.DcpspRunningOrderM{
					NowSoc: soc, VolMeasured: voltage, CurMeasured: current,
				},
			},
		}); err != nil {
			log.Warn("充电过程上报失败", "err", err)
			return
		}
		log.Info("业务: 充电中", "sn", sn, "order", orderNo, "soc", soc)
	}

	if _, err := svc.Order().DcpspOcpsStopOrderReq(ctx, &ceis.DcpspOcpsStopOrderReq{TerminalID: 1, MeterID: 1}); err != nil {
		log.Warn("停止订单失败", "err", err)
		return
	}
	if _, err := svc.Order().DcpspOcpsOrderResultReq(ctx, &ceis.DcpspOcpsOrderResultReq{
		OrderID: orderNo, SettlementResult: ceis.DCPSResultEnum_RESULT_SUCCESS,
	}); err != nil {
		log.Warn("结算上报失败", "err", err)
		return
	}
	log.Info("业务: 订单结算完成", "sn", sn, "order", orderNo)
}
