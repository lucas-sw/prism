// CEIS 云端入口：起服务、维护终端台账、对在线终端周期下发功率限制。
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"example.com/ceis-pb/ceis"
	appcache "example.com/ceis-server/cache"
	appdb "example.com/ceis-server/db"
	appddl "example.com/ceis-server/ddl"
	server "example.com/ceis-server/gen/ceis/server"
	handlerOrder "example.com/ceis-server/handler/order"
	handlerSession "example.com/ceis-server/handler/session"
	handlerTelemetry "example.com/ceis-server/handler/telemetry"
	appp "example.com/ceis-server/p"
	"github.com/lucas-sw/prism/pkg/assembly"
	pkgcache "github.com/lucas-sw/prism/pkg/cache"
	pkgdb "github.com/lucas-sw/prism/pkg/db"
)

func main() {
	cfgPath := flag.String("config", "proto/ceis.toml", "runtime config")
	push := flag.Duration("push", 15*time.Second, "远端功率限制下发周期")
	limitW := flag.Uint("limit", 120, "下发的功率上限（W）")
	flag.Parse()

	logger := assembly.NewLogger(assembly.LogOptions{Level: slog.LevelInfo})
	cfg, err := assembly.Load(*cfgPath)
	if err != nil {
		logger.Error("load config", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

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

	svc := server.NewService(rt.PeerConn, rt.Egress())

	cacheStore := appcache.New(pkgcache.New(
		pkgcache.WithShards(cfg.Cache.Shards),
		pkgcache.WithTTL(cfg.Cache.DefaultTTLDuration),
		pkgcache.WithMaxEntries(cfg.Cache.MaxEntries),
	))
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

	if err := appp.Init(appp.Options{Log: logger, Svc: svc, Cache: cacheStore, DB: dbStore}); err != nil {
		logger.Error("p init", "err", err)
		os.Exit(1)
	}
	defer appp.Close()

	svc.RegisterSessionHandler(handlerSession.New())
	svc.RegisterOrderHandler(handlerOrder.New())
	svc.RegisterTelemetryHandler(handlerTelemetry.New())
	if err := rt.RegisterHandlers(svc.Handlers()); err != nil {
		logger.Error("register handlers", "err", err)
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

	go pushLoop(ctx, svc, dbStore, *push, uint32(*limitW), logger)
	<-ctx.Done()
}

// pushLoop 对在线终端周期下发功率限制（服务端主动请求-应答）。
func pushLoop(ctx context.Context, svc server.Service, db *appdb.Store, every time.Duration, limitW uint32, log *slog.Logger) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	var seq uint32
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		list, err := db.Terminals.Query().Where(appdb.TerminalsCol.Online.Eq(1)).All(ctx)
		if err != nil {
			log.Warn("查询在线终端失败", "err", err)
			continue
		}
		for _, t := range list {
			seq++
			ans, err := svc.To(t.DeviceSn).RemoteCmd().RcmdCallPowerLimitReq(ctx, &ceis.RcmdCallPowerLimitReq{
				MsgId: seq, PileLimitPower: limitW,
			})
			if err != nil {
				log.Warn("下发功率限制失败", "sn", t.DeviceSn, "err", err)
				continue
			}
			log.Info("业务: 已下发功率限制", "sn", t.DeviceSn, "limit_w", limitW, "msg_id", ans.GetMsgId())
		}
	}
}
