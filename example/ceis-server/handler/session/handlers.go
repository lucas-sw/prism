// Package session 是 CEIS 终端会话业务：登录、配置下发、心跳。
package session

import (
	"time"

	"example.com/ceis-pb/ceis"
	appdb "example.com/ceis-server/db"
	appp "example.com/ceis-server/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 SessionHandler。
type Handlers struct{}

// New 构造业务实现。
func New() *Handlers { return &Handlers{} }

// LoginReqDCPS 终端登录：deviceSN 由协议绑定为连接身份，这里落台账。
func (h *Handlers) LoginReqDCPS(c *interaction.Context, req *ceis.LoginReqDCPS) (*ceis.LoginAnsDcps, error) {
	sn := req.GetDeviceSN()
	now := time.Now().UnixMilli()

	if cur, ok, err := appp.DB.Terminals.Query().
		Where(appdb.TerminalsCol.DeviceSn.Eq(sn)).First(c.Ctx()); err == nil && ok {
		_, _ = appp.DB.Terminals.Update().
			SetOnline(1).SetLastSeenMs(now).
			Where(appdb.TerminalsCol.Id.Eq(cur.Id)).Exec(c.Ctx())
	} else {
		if _, err := appp.DB.Terminals.Insert(c.Ctx(), &appdb.Terminals{
			DeviceSn: sn, Online: 1, State: "IDLE", LastSeenMs: now, CreatedAtMs: now,
		}); err != nil {
			appp.Log.Warn("终端台账落库失败", "sn", sn, "err", err)
		}
	}

	// 登录态缓存 10 分钟，便于业务快速判断而不用回库
	appp.Cache.KV.SetString("login:"+sn, "ok")

	appp.Log.Info("业务: 终端登录", "sn", sn, "sw", req.GetSwVersion(), "online", onlineCount(c))
	return &ceis.LoginAnsDcps{Ans: ceis.AnsResult_successAns, Interval: 30}, nil
}

// ConfigV3Req 终端拉取配置。
func (h *Handlers) ConfigV3Req(c *interaction.Context, req *ceis.ConfigV3Req) (*ceis.ConfigAns, error) {
	appp.Log.Info("业务: 拉取配置", "sn", c.ClientID, "msg_id", req.GetMsgId())
	return &ceis.ConfigAns{RespTime: &ceis.DateTime{Millis: uint64(time.Now().UnixMilli())}}, nil
}

// HeartbeatReqDcps 心跳：刷新台账活跃时间。
func (h *Handlers) HeartbeatReqDcps(c *interaction.Context, req *ceis.HeartbeatReqDcps) (*ceis.HeartbeatAnsDcps, error) {
	sn := c.ClientID
	_, _ = appp.DB.Terminals.Update().
		SetOnline(1).SetLastSeenMs(time.Now().UnixMilli()).
		Where(appdb.TerminalsCol.DeviceSn.Eq(sn)).Exec(c.Ctx())

	return &ceis.HeartbeatAnsDcps{
		IssueTime: &ceis.DateTime{Millis: uint64(time.Now().UnixMilli())},
	}, nil
}

// onlineCount 返回在线终端数。
func onlineCount(c *interaction.Context) int64 {
	n, err := appp.DB.Terminals.Query().
		Where(appdb.TerminalsCol.Online.Eq(1)).Count(c.Ctx())
	if err != nil {
		return 0
	}
	return n
}
