// OGCP 充电点模拟器：注册 → 交易循环（授权/开始/计量/停止/结算）。
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"example.com/ogcp-client/gen/ogcp/client"
	handlerremote "example.com/ogcp-client/handler/remote_cmd"
	"example.com/ogcp-client/internal/pb/ogcp"
	"github.com/lucas-sw/prism/pkg/assembly"
	"github.com/lucas-sw/prism/pkg/interaction"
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

	remote := handlerremote.New(logger)
	probe := client.NewService(nil, interaction.NewEgress(client.Protocol{}, 5*time.Second, interaction.RetryPolicy{}, nil))
	probe.RegisterRemoteCmdHandler(remote)

	var mu sync.Mutex
	var svc client.Service
	var rt *assembly.Runtime
	snap := &snapshotTask{}
	hb := &heartbeatTask{}
	rt, err = assembly.Build(cfg, assembly.Blueprint{
		Protocol:  client.Protocol{},
		SetupPeer: client.RegisterSeq,
		Handlers:  probe.Handlers(),
		Tasks:     []interaction.Task{hb, snap},
		Logger:    logger,
		OnReconnect: func(ctx context.Context, peer *session.Peer) {
			s := client.NewService(peer, rt.Egress())
			mu.Lock()
			svc = s
			mu.Unlock()
			if _, err := s.Session().BootNotificationReq(ctx, &ogcp.BootNotificationReq{
				ChargePointId: *cpID, ChargePointVendor: "PrismEV", ChargePointModel: "CP-X1",
				FirmwareVersion: "2.0.0", SerialNumber: *cpID + "-SN",
			}); err != nil {
				logger.Error("重连注册失败", "err", err)
				return
			}
			logger.Info("重连后重新注册成功", "cp", *cpID)
			hb.Set(func(c context.Context) error {
				_, err := s.Session().HeartbeatReq(c, &ogcp.HeartbeatReq{ChargePointId: *cpID})
				return err
			})
		},
	})
	if err != nil {
		logger.Error("build", "err", err)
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

	first := client.NewService(rt.Peers()[0], rt.Egress())
	mu.Lock()
	svc = first
	mu.Unlock()

	ans, err := first.Session().BootNotificationReq(ctx, &ogcp.BootNotificationReq{
		ChargePointId: *cpID, ChargePointVendor: "PrismEV", ChargePointModel: "CP-X1",
		FirmwareVersion: "2.0.0", SerialNumber: *cpID + "-SN",
	})
	if err != nil {
		logger.Error("注册失败", "err", err)
		os.Exit(1)
	}
	logger.Info("注册成功", "cp", *cpID, "state", ans.GetState().String(), "hb", ans.GetHeartbeatIntervalS())

	for i := 1; i <= *connectors; i++ {
		_ = first.Session().StatusNotificationReq(ctx, &ogcp.StatusNotificationReq{
			ConnectorId: uint32(i), Status: ogcp.ConnectorStatus_CONNECTOR_IDLE, ErrorCode: "NoError",
			UpdatedAt: &ogcp.Timestamp{Millis: uint64(time.Now().UnixMilli())},
		})
	}

	// 心跳：周期 + 有应答
	hb.Set(func(c context.Context) error {
		_, err := first.Session().HeartbeatReq(c, &ogcp.HeartbeatReq{ChargePointId: *cpID})
		return err
	})

	// 定时单推：每 4s 上报一次连接器快照（单向，不等应答）
	snap.Set(func(c context.Context) error {
		mu.Lock()
		s := svc
		mu.Unlock()
		if s == nil {
			return nil
		}
		conns := make([]*ogcp.StatusNotificationReq, 0, *connectors)
		for i := 1; i <= *connectors; i++ {
			conns = append(conns, &ogcp.StatusNotificationReq{
				ConnectorId: uint32(i), Status: ogcp.ConnectorStatus_CONNECTOR_IDLE, ErrorCode: "NoError",
			})
		}
		return s.Telemetry().ConnectorSnapshotReq(c, &ogcp.ConnectorSnapshotReq{
			ChargePointId:  *cpID,
			State:          ogcp.ConnectionState_CONN_AVAILABLE,
			ConnectorCount: uint32(*connectors),
			Connectors:     conns,
			SnapshotAt:     &ogcp.Timestamp{Millis: uint64(time.Now().UnixMilli())},
		})
	})

	tick := time.NewTicker(*every)
	defer tick.Stop()
	done := 0
	for {
		for i := 1; i <= *connectors; i++ {
			if ctx.Err() != nil {
				return
			}
			mu.Lock()
			s := svc
			mu.Unlock()
			runTransaction(ctx, s, logger, *cpID, uint32(i), remote, i)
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

// snapshotTask 是定时单推任务：每 4s 发一次连接器快照，不等应答。
type snapshotTask struct {
	mu   sync.Mutex
	fn   func(context.Context) error
}

func (t *snapshotTask) Name() string { return "connector-snapshot" }

func (t *snapshotTask) Interval() time.Duration { return 4 * time.Second }

func (t *snapshotTask) Set(fn func(context.Context) error) {
	t.mu.Lock()
	t.fn = fn
	t.mu.Unlock()
}

func (t *snapshotTask) Run(c *interaction.Context) error {
	t.mu.Lock()
	fn := t.fn
	t.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn(c.Ctx())
}

// heartbeatTask 是周期心跳任务（有应答），间隔取自 proto 的 periodic 声明。
type heartbeatTask struct {
	mu  sync.Mutex
	fn  func(context.Context) error
}

func (t *heartbeatTask) Name() string { return "heartbeat" }

func (t *heartbeatTask) Interval() time.Duration { return 3 * time.Second }

func (t *heartbeatTask) Set(fn func(context.Context) error) {
	t.mu.Lock()
	t.fn = fn
	t.mu.Unlock()
}

func (t *heartbeatTask) Run(c *interaction.Context) error {
	t.mu.Lock()
	fn := t.fn
	t.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn(c.Ctx())
}
