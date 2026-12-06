// Package session 是节点会话业务：注册、心跳、在线台账。
package session

import (
	appdb "example.com/agri-server/db"
	appp "example.com/agri-server/p"
	"sync"
	"time"

	"example.com/agri-pb/agri"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Node 是云端维护的节点台账。
type Node struct {
	ID           string
	Site         string
	Model        string
	Firmware     string
	Online       bool
	UptimeS      uint32
	RegisteredAt time.Time
	LastSeen     time.Time
}

// Handlers 实现 Session 组接口。
type Handlers struct {
	mu    sync.RWMutex
	nodes map[string]*Node
}

// New 构造业务实现。
func New() *Handlers {
	return &Handlers{nodes: map[string]*Node{}}
}

// RegisterReq 节点注册：node_id 由协议绑定为连接身份，这里只记录台账。
func (h *Handlers) RegisterReq(c *interaction.Context, req *agri.RegisterReq) (*agri.RegisterAns, error) {
	h.mu.Lock()
	n := h.nodes[req.NodeId]
	if n == nil {
		n = &Node{ID: req.NodeId}
		h.nodes[req.NodeId] = n
	}
	n.Site, n.Model, n.Firmware = req.Site, req.Model, req.Firmware
	n.Online = true
	n.RegisteredAt = time.Now()
	n.LastSeen = time.Now()
	h.mu.Unlock()

	// 台账落库：已存在则更新，否则插入
	nowMs := time.Now().UnixMilli()
	if cur, ok, err := appp.DB.Nodes.Query().
		Where(appdb.NodesCol.NodeId.Eq(req.NodeId)).
		First(c.Ctx()); err == nil && ok {
		_, _ = appp.DB.Nodes.Update().
			SetSite(req.Site).SetModel(req.Model).SetFirmware(req.Firmware).
			SetOnline(1).SetLastSeenMs(nowMs).
			Where(appdb.NodesCol.Id.Eq(cur.Id)).Exec(c.Ctx())
	} else {
		if _, err := appp.DB.Nodes.Insert(c.Ctx(), &appdb.Nodes{
			NodeId: req.NodeId, Site: req.Site, Model: req.Model, Firmware: req.Firmware,
			Online: 1, LastSeenMs: nowMs, CreatedAtMs: nowMs,
		}); err != nil {
			appp.Log.Warn("节点台账落库失败", "node", req.NodeId, "err", err)
		}
	}

	appp.Log.Info("业务: 节点接入", "node", req.NodeId, "site", req.Site,
		"model", req.Model, "fw", req.Firmware, "online", h.OnlineCount())
	return &agri.RegisterAns{Accepted: true, SampleIntervalS: 5, ReportIntervalS: 30}, nil
}

// HeartbeatReq 心跳：刷新最后活跃时间。
func (h *Handlers) HeartbeatReq(c *interaction.Context, req *agri.HeartbeatReq) (*agri.HeartbeatAns, error) {
	h.mu.Lock()
	if n := h.nodes[req.NodeId]; n != nil {
		n.LastSeen = time.Now()
		n.Online = true
		n.UptimeS = req.UptimeS
	}
	pending := 0
	h.mu.Unlock()

	// 心跳刷新台账
	_, _ = appp.DB.Nodes.Update().
		SetLastSeenMs(time.Now().UnixMilli()).
		SetOnline(1).
		Where(appdb.NodesCol.NodeId.Eq(req.NodeId)).Exec(c.Ctx())

	return &agri.HeartbeatAns{
		ServerTime:      now(),
		CommandsPending: uint32(pending),
	}, nil
}

// OnlineCount 返回在线节点数。
func (h *Handlers) OnlineCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	n := 0
	for _, v := range h.nodes {
		if v.Online {
			n++
		}
	}
	return n
}

// Nodes 返回节点台账快照。
func (h *Handlers) Nodes() []Node {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]Node, 0, len(h.nodes))
	for _, v := range h.nodes {
		out = append(out, *v)
	}
	return out
}

// MarkOffline 在连接断开时更新台账。
func (h *Handlers) MarkOffline(nodeID string) {
	h.mu.Lock()
	if n := h.nodes[nodeID]; n != nil {
		n.Online = false
	}
	h.mu.Unlock()
}

// Init 本组无周期任务字段，保留以对齐生成调用。
func (h *Handlers) Init() {}

func now() *agri.Timestamp { return &agri.Timestamp{Millis: uint64(time.Now().UnixMilli())} }
