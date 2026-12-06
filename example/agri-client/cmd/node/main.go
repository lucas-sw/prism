// 大棚节点入口：注册 → 周期上报环境 → 响应云端下发 → 事件告警。
package main

import (
	appp "example.com/agri-client/p"
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	client "example.com/agri-client/gen/agri/client"
	handlerRemote "example.com/agri-client/handler/remote_cmd"
	handlerSession "example.com/agri-client/handler/session"
	handlerTelemetry "example.com/agri-client/handler/telemetry"
	"example.com/agri-pb/agri"
	"github.com/lucas-sw/prism/pkg/assembly"
	prismsession "github.com/lucas-sw/prism/pkg/session"
)

func main() {
	cfgPath := flag.String("config", "proto/agri.toml", "runtime config")
	nodeID := flag.String("node", "", "override service.client_id")
	site := flag.String("site", "A-01", "greenhouse site")
	noObserve := flag.Bool("no-observe", false, "disable the observe endpoint")
	flag.Parse()

	logger := assembly.NewLogger(assembly.LogOptions{Level: slog.LevelInfo})
	cfg, err := assembly.Load(*cfgPath)
	if err != nil {
		logger.Error("load config", "err", err)
		os.Exit(1)
	}
	if *nodeID != "" {
		cfg.Service.ClientID = *nodeID
	}
	if *noObserve {
		cfg.UI.Enabled = false
	}

	var svc client.Service
	rt, err := assembly.Build(cfg, assembly.Blueprint{
		Protocol:  client.Protocol{},
		SetupPeer: client.RegisterSeq,
		Logger:    logger,
		OnReconnect: func(ctx context.Context, peer *prismsession.Peer) error {
			_, err := svc.Session().RegisterReq(ctx, &agri.RegisterReq{
				NodeId: cfg.Service.ClientID, Site: *site,
				Model: "AGRI-N1", Firmware: "1.0.0",
			})
			if err != nil {
				logger.Error("重连注册失败", "err", err)
				return err
			}
			logger.Info("重连后重新注册成功", "node", cfg.Service.ClientID)
			return nil
		},
	})
	if err != nil {
		logger.Error("build", "err", err)
		os.Exit(1)
	}

	svc = client.NewService(rt.ClientConn(), rt.Egress())

	if err := appp.Init(appp.Options{Log: logger, Svc: svc}); err != nil {
		logger.Error("p init", "err", err)
		os.Exit(1)
	}
	defer appp.Close()

	sessionH := handlerSession.New()
	telemetryH := handlerTelemetry.New()
	sessionH.ClientID = cfg.Service.ClientID
	telemetryH.ClientID = cfg.Service.ClientID
	sessionH.Init()
	telemetryH.Init()

	remoteH := handlerRemote.New()
	remoteH.Sensor = telemetryH.Sensor

	svc.RegisterRemoteCmdHandler(remoteH)
	if err := rt.RegisterHandlers(svc.Handlers()); err != nil {
		logger.Error("register handlers", "err", err)
		os.Exit(1)
	}
	if err := rt.RegisterTasks(client.RegisterSessionTasks(svc, sessionH)...); err != nil {
		logger.Error("register session tasks", "err", err)
		os.Exit(1)
	}
	if err := rt.RegisterTasks(client.RegisterTelemetryTasks(svc, telemetryH)...); err != nil {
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

	ans, err := svc.Session().RegisterReq(ctx, &agri.RegisterReq{
		NodeId: cfg.Service.ClientID, Site: *site,
		Model: "AGRI-N1", Firmware: "1.0.0",
	})
	if err != nil {
		logger.Error("注册失败", "err", err)
		os.Exit(1)
	}
	logger.Info("注册成功", "node", cfg.Service.ClientID, "site", *site,
		"sample_s", ans.GetSampleIntervalS(), "report_s", ans.GetReportIntervalS())
	rt.Scheduler().Resume()

	// 告警仿真：每 3 秒检查一次阈值，事件驱动上报
	go alarmLoop(ctx, telemetryH, logger)
	<-ctx.Done()
}

func alarmLoop(ctx context.Context, h *handlerTelemetry.Handlers, log *slog.Logger) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			h.AutoAlarm(ctx)
		}
	}
}
