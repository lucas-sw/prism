package session

import "sync"

// PeerRegistry 维护「设备身份 → 连接」的寻址表。
type PeerRegistry struct {
	mu    sync.RWMutex
	peers []*Peer
	byID  map[string]*Peer
}

// NewPeerRegistry 创建空注册表。
func NewPeerRegistry() *PeerRegistry {
	return &PeerRegistry{byID: make(map[string]*Peer)}
}

// Add 登记一条新连接（未绑定身份时也可登记）。
func (r *PeerRegistry) Add(p *Peer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.peers = append(r.peers, p)
}

// Remove 移除连接及其身份绑定。
func (r *PeerRegistry) Remove(p *Peer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, q := range r.peers {
		if q == p {
			r.peers = append(r.peers[:i], r.peers[i+1:]...)
			break
		}
	}
	if k := p.ClientID(); k != "" && r.byID[k] == p {
		delete(r.byID, k)
	}
}

// Bind 把设备身份绑定到连接。重复绑定、空身份均被拒绝。
func (r *PeerRegistry) Bind(p *Peer, clientID string) error {
	if clientID == "" {
		return ErrReservedKey
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	// handler 可能在对端断开、Remove 已完成之后才跑完登录校验。
	// 此时再登记会留下永远不会被摘除的失效指针。
	select {
	case <-p.Done():
		return ErrOffline
	default:
	}
	if old := r.byID[clientID]; old != nil && old != p {
		select {
		case <-old.Done():
			// 旧连接已断开，允许接替
		default:
			return ErrKeyInUse
		}
	}
	if cur := p.ClientID(); cur != "" && cur != clientID {
		return ErrKeyInUse
	}
	r.byID[clientID] = p
	p.setClientID(clientID)
	return nil
}

// To 按设备身份寻址。
func (r *PeerRegistry) To(clientID string) (*Peer, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byID[clientID]
	return p, ok
}

// All 返回全部连接快照（框架不做扇出，由业务遍历）。
func (r *PeerRegistry) All() []*Peer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Peer, len(r.peers))
	copy(out, r.peers)
	return out
}

// Len 返回当前在线连接数。
func (r *PeerRegistry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.peers)
}

// Devices 返回当前已绑定身份的副本。
func (r *PeerRegistry) Devices() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.byID))
	for k := range r.byID {
		out = append(out, k)
	}
	return out
}
