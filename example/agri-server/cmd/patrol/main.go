// 云端巡检：起服务、维护节点台账、对在线节点周期下发快照采集。
package main

import (
	"context"
	appdb "example.com/agri-server/db"
	appddl "example.com/agri-server/ddl"
	appp "example.com/agri-server/p"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"example.com/agri-pb/agri"
	server "example.com/agri-server/gen/agri/server"
	handlerSession "example.com/agri-server/handler/session"
	handlerTelemetry "example.com/agri-server/handler/telemetry"
	"github.com/lucas-sw/prism/pkg/assembly"
	pkgdb "github.com/lucas-sw/prism/pkg/db"
)

func main() {
	cfgPath := flag.String("config", "proto/agri.toml", "runtime config")
	flag.Parse()

	logger := assembly.NewLogger(assembly.LogOptions{Level: slog.LevelInfo})
	cfg, err := assembly.Load(*cfgPath)
	if err != nil {
		logger.Error("load config", "err", err)
		os.Exit(1)
	}

	var svc server.Service
	rt, err := assembly.Build(cfg, assembly.Blueprint{
		Protocol:  server.Protocol{},
		SetupPeer: server.RegisterSeq,
		LoginCmd:  server.LoginCmd,
		LoginKey:  server.BindKey,
		Logger:    logger,
	})
	if err != nil {
		logger.Error("build", "err", err)
		os.Exit(1)
	}

	svc = server.NewService(rt.PeerConn, rt.Egress())

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	rawDB, err := pkgdb.Open(cfg.DB.DSN,
		pkgdb.WithLogger(logger),
		pkgdb.WithLogSQL(cfg.DB.LogSQL),
		pkgdb.WithSlowThreshold(cfg.DB.SlowThresholdDuration),
		pkgdb.WithMaxReadConns(cfg.DB.MaxReadConns),
		pkgdb.WithBusyTimeout(cfg.DB.BusyTimeoutDuration),
	)
	if err != nil {
		logger.Error("open db", "err", err)
		os.Exit(1)
	}
	if err := rawDB.Migrate(ctx, appddl.FS); err != nil {
		logger.Error("migrate", "err", err)
		os.Exit(1)
	}
	dbStore := appdb.New(rawDB)
	defer func() { _ = dbStore.Close() }()

	if err := appp.Init(appp.Options{Log: logger, Svc: svc, DB: dbStore}); err != nil {
		logger.Error("p init", "err", err)
		os.Exit(1)
	}
	defer appp.Close()
	sessionH := handlerSession.New()
	telemetryH := handlerTelemetry.New()

	svc.RegisterSessionHandler(sessionH)
	svc.RegisterTelemetryHandler(telemetryH)
	if err := rt.RegisterHandlers(svc.Handlers()); err != nil {
		logger.Error("register handlers", "err", err)
		os.Exit(1)
	}

	if err := rt.Start(ctx); err != nil {
		logger.Error("start", "err", err)
		os.Exit(1)
	}
	defer func() {
		shut, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		_ = rt.Shutdown(shut)
	}()

	go patrolLoop(ctx, rt, svc, sessionH, telemetryH, logger)
	<-ctx.Done()
}

// patrolLoop 每 15 秒巡检一次在线节点：取快照，按环境阈值决定是否下发执行器指令。
func patrolLoop(ctx context.Context, rt *assembly.Runtime, svc server.Service, sessions *handlerSession.Handlers, tel *handlerTelemetry.Handlers, log *slog.Logger) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	var seq uint32
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for _, n := range sessions.Nodes() {
			if !n.Online {
				continue
			}
			seq++
			ans, err := svc.To(n.ID).RemoteCmd().SnapshotReq(ctx, &agri.SnapshotReq{RequestId: seq})
			if err != nil {
				log.Warn("巡检: 取快照失败", "node", n.ID, "err", err)
				continue
			}
			log.Info("巡检: 快照", "node", n.ID,
				"temp", fmt.Sprintf("%.1f", ans.GetTempC()),
				"soil", fmt.Sprintf("%.2f", ans.GetSoilMoisture()),
				"co2", ans.GetCo2Ppm())

			// 依据快照做云端侧调控
			if ans.GetSoilMoisture() > 0 && ans.GetSoilMoisture() < 0.55 {
				seq++
				act, err := svc.To(n.ID).RemoteCmd().ActuatorReq(ctx, &agri.ActuatorReq{
					RequestId: seq, Actuator: "irrigate", On: true, DurationS: 90,
				})
				if err != nil {
					log.Warn("巡检: 下发灌溉失败", "node", n.ID, "err", err)
					continue
				}
				log.Info("巡检: 已下发灌溉", "node", n.ID, "ok", act.GetOk(), "state", act.GetState())
			}
		}
		_ = tel
	}
}
