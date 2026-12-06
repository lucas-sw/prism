// Package ogcptest 把 OGCP 两端接入 Prism test 引擎。
package ogcptest

import (
	"context"
	"fmt"

	clientgen "example.com/ogcp-client/gen/ogcp/client"
	"example.com/ogcp-pb/ogcp"
	servergen "example.com/ogcp-server/gen/ogcp/server"
	"github.com/lucas-sw/prism/pkg/assembly"
	"github.com/lucas-sw/prism/pkg/interaction"
	prismsession "github.com/lucas-sw/prism/pkg/session"
	"github.com/lucas-sw/prism/test/engine"
	"google.golang.org/protobuf/proto"
)

// Commands 与 proto/ogcp.toml 保持一致。
var Commands = []engine.Command{
	{Code: 0x10, Group: "session", Name: "BootNotificationReq", Initiator: "client", HasReply: true, BindField: "client_id"},
	{Code: 0x11, Group: "session", Name: "HeartbeatReq", Initiator: "client", HasReply: true, Periodic: "3s"},
	{Code: 0x12, Group: "session", Name: "StatusNotificationReq", Initiator: "client"},
	{Code: 0x20, Group: "telemetry", Name: "MeterValuesReq", Initiator: "client"},
	{Code: 0x21, Group: "telemetry", Name: "ConnectorStatusBatchReq", Initiator: "client"},
	{Code: 0x22, Group: "telemetry", Name: "DiagnosticsLogReq", Initiator: "client"},
	{Code: 0x23, Group: "telemetry", Name: "ConnectorSnapshotReq", Initiator: "client", Periodic: "4s"},
	{Code: 0x30, Group: "order", Name: "AuthorizeReq", Initiator: "client", HasReply: true},
	{Code: 0x31, Group: "order", Name: "StartTransactionReq", Initiator: "client", HasReply: true},
	{Code: 0x32, Group: "order", Name: "StopTransactionReq", Initiator: "client", HasReply: true},
	{Code: 0x33, Group: "order", Name: "TransactionSettledReq", Initiator: "client"},
	{Code: 0x40, Group: "remote_cmd", Name: "RemoteStartTransactionReq", Initiator: "server", HasReply: true, SeqField: "request_id"},
	{Code: 0x41, Group: "remote_cmd", Name: "RemoteStopTransactionReq", Initiator: "server", HasReply: true, SeqField: "request_id"},
	{Code: 0x42, Group: "remote_cmd", Name: "SetChargingProfileReq", Initiator: "server", HasReply: true, SeqField: "request_id"},
	{Code: 0x43, Group: "remote_cmd", Name: "ResetReq", Initiator: "server", HasReply: true, SeqField: "request_id"},
}

// Driver 实现 engine.Adapter。
type Driver struct{}

// New 创建驱动。
func New() *Driver { return &Driver{} }

func (*Driver) Name() string { return "ogcp" }

func (*Driver) Commands() []engine.Command {
	out := make([]engine.Command, len(Commands))
	copy(out, Commands)
	return out
}

func (*Driver) ServerProtocol() assembly.Protocol { return servergen.Protocol{} }
func (*Driver) ClientProtocol() assembly.Protocol { return clientgen.Protocol{} }
func (*Driver) ServerSetup() func(*prismsession.Peer) { return servergen.RegisterSeq }
func (*Driver) ClientSetup() func(*prismsession.Peer) { return clientgen.RegisterSeq }
func (*Driver) BindKey(m proto.Message) string        { return servergen.BindKey(m) }
func (*Driver) LoginCmd() uint32                      { return servergen.LoginCmd }
func (*Driver) NewMessage(cmd uint32) proto.Message {
	if m := servergen.NewMessage(cmd); m != nil {
		return m
	}
	return clientgen.NewMessage(cmd)
}

func (*Driver) ServerHandlers() map[uint32]interaction.Handler {
	svc := servergen.NewService(interaction.NewEgress(servergen.Protocol{}, 5e9, interaction.RetryPolicy{}, nil))
	svc.RegisterSessionHandler(&srvSession{})
	svc.RegisterTelemetryHandler(&srvTelemetry{})
	svc.RegisterOrderHandler(&srvOrder{})
	return svc.Handlers()
}

func (*Driver) ClientHandlers() map[uint32]interaction.Handler {
	svc := clientgen.NewService(nil, interaction.NewEgress(clientgen.Protocol{}, 5e9, interaction.RetryPolicy{}, nil))
	svc.RegisterRemoteCmdHandler(&cliRemote{})
	return svc.Handlers()
}

func (*Driver) ServerTasks() []interaction.Task { return nil }
func (*Driver) ClientTasks() []interaction.Task { return nil }

func (d *Driver) ClientCall(ctx context.Context, rt *assembly.Runtime, cmd uint32, req proto.Message) error {
	ps := rt.Peers()
	if len(ps) == 0 {
		return fmt.Errorf("客户端没有可用连接")
	}
	return call(ctx, rt, ps[0], cmd, req)
}

func (d *Driver) ServerCall(ctx context.Context, rt *assembly.Runtime, peer *prismsession.Peer, cmd uint32, req proto.Message) error {
	return call(ctx, rt, peer, cmd, req)
}

func call(ctx context.Context, rt *assembly.Runtime, conn *prismsession.Peer, cmd uint32, req proto.Message) error {
	for _, c := range Commands {
		if c.Code != cmd {
			continue
		}
		if !c.HasReply {
			return rt.Egress().Send(ctx, conn, cmd, req)
		}
		var resp proto.Message
		if r, ok := (servergen.Protocol{}).ReplyOf(cmd); ok {
			resp = servergen.NewMessage(r)
		} else if r, ok := (clientgen.Protocol{}).ReplyOf(cmd); ok {
			resp = clientgen.NewMessage(r)
		}
		if resp == nil {
			return fmt.Errorf("命令 0x%02X 没有对应应答消息", cmd)
		}
		return rt.Egress().Call(ctx, conn, cmd, req, resp)
	}
	return fmt.Errorf("未知命令 0x%02X", cmd)
}

var _ = ogcp.BootNotificationReq{}
