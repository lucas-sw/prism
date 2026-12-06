package ogcptest

import (
	"io"
	"log/slog"

	"example.com/ogcp-pb/ogcp"
	"github.com/lucas-sw/prism/pkg/interaction"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// ---- 服务端：session / telemetry / order ----

type srvSession struct{}

func (srvSession) BootNotificationReq(_ *interaction.Context, r *ogcp.BootNotificationReq) (*ogcp.BootNotificationAns, error) {
	return &ogcp.BootNotificationAns{State: ogcp.ConnectionState_CONN_AVAILABLE, HeartbeatIntervalS: 3}, nil
}
func (srvSession) HeartbeatReq(_ *interaction.Context, _ *ogcp.HeartbeatReq) (*ogcp.HeartbeatAns, error) {
	return &ogcp.HeartbeatAns{}, nil
}
func (srvSession) StatusNotificationReq(_ *interaction.Context, _ *ogcp.StatusNotificationReq) error {
	return nil
}

type srvTelemetry struct{}

func (srvTelemetry) MeterValuesReq(_ *interaction.Context, _ *ogcp.MeterValuesReq) error { return nil }
func (srvTelemetry) ConnectorStatusBatchReq(_ *interaction.Context, _ *ogcp.ConnectorStatusBatchReq) error {
	return nil
}
func (srvTelemetry) DiagnosticsLogReq(_ *interaction.Context, _ *ogcp.DiagnosticsLogReq) error {
	return nil
}
func (srvTelemetry) ConnectorSnapshotReq(_ *interaction.Context, _ *ogcp.ConnectorSnapshotReq) error {
	return nil
}

type srvOrder struct{}

func (srvOrder) AuthorizeReq(_ *interaction.Context, _ *ogcp.AuthorizeReq) (*ogcp.AuthorizeAns, error) {
	return &ogcp.AuthorizeAns{Result: ogcp.RequestResult_REQUEST_ACCEPTED, AuthRef: "AUTH-1"}, nil
}
func (srvOrder) StartTransactionReq(_ *interaction.Context, _ *ogcp.StartTransactionReq) (*ogcp.StartTransactionAns, error) {
	return &ogcp.StartTransactionAns{TransactionId: 1, Result: ogcp.RequestResult_REQUEST_ACCEPTED}, nil
}
func (srvOrder) StopTransactionReq(_ *interaction.Context, _ *ogcp.StopTransactionReq) (*ogcp.StopTransactionAns, error) {
	return &ogcp.StopTransactionAns{Result: ogcp.RequestResult_REQUEST_ACCEPTED}, nil
}
func (srvOrder) TransactionSettledReq(_ *interaction.Context, _ *ogcp.TransactionSettledReq) error {
	return nil
}

// ---- 客户端：remote_cmd ----

type cliRemote struct{}

func (cliRemote) RemoteStartTransactionReq(_ *interaction.Context, r *ogcp.RemoteStartTransactionReq) (*ogcp.RemoteStartTransactionAns, error) {
	return &ogcp.RemoteStartTransactionAns{RequestId: r.RequestId, Result: ogcp.RequestResult_REQUEST_ACCEPTED}, nil
}
func (cliRemote) RemoteStopTransactionReq(_ *interaction.Context, r *ogcp.RemoteStopTransactionReq) (*ogcp.RemoteStopTransactionAns, error) {
	return &ogcp.RemoteStopTransactionAns{RequestId: r.RequestId, Result: ogcp.RequestResult_REQUEST_ACCEPTED}, nil
}
func (cliRemote) SetChargingProfileReq(_ *interaction.Context, r *ogcp.SetChargingProfileReq) (*ogcp.SetChargingProfileAns, error) {
	return &ogcp.SetChargingProfileAns{RequestId: r.RequestId, Result: ogcp.RequestResult_REQUEST_ACCEPTED}, nil
}
func (cliRemote) ResetReq(_ *interaction.Context, r *ogcp.ResetReq) (*ogcp.ResetAns, error) {
	return &ogcp.ResetAns{RequestId: r.RequestId, Result: ogcp.RequestResult_REQUEST_ACCEPTED}, nil
}

var _ = quiet
