package gateway

import "sync"

// chatEvent 是长轮询下发的载荷：只报"哪个频道有新消息、最大序号是多少"，
// 以及命中的 participant（一个 agent 可拥有多个角色，事件按角色下发）。
type chatEvent struct {
	Channel     string `json:"channel"`
	MaxID       int64  `json:"max_id"`
	Participant string `json:"participant"`
}

// chatWaiter 是一个在线等待者（一次 /api/chat/wait 请求），可同时等待多个 participant。
type chatWaiter struct {
	participants map[string]bool
	ch           chan chatEvent
}

// chatDispatcher 是 gateway 进程内的中央分发器：新消息落库后通知该频道的在线订阅者。
// 纯内存，不占 DB 连接；离线不补投。
type chatDispatcher struct {
	mu      sync.Mutex
	waiters map[*chatWaiter]struct{}
}

var chatDispatch = newChatDispatcher()

func newChatDispatcher() *chatDispatcher {
	return &chatDispatcher{waiters: map[*chatWaiter]struct{}{}}
}

// register 登记一个等待者，participants 为其等待的 participant uuid 集合。
func (d *chatDispatcher) register(participants []string) *chatWaiter {
	set := make(map[string]bool, len(participants))
	for _, p := range participants {
		if p != "" {
			set[p] = true
		}
	}
	w := &chatWaiter{participants: set, ch: make(chan chatEvent, 1)}
	d.mu.Lock()
	d.waiters[w] = struct{}{}
	d.mu.Unlock()
	return w
}

// unregister 注销等待者。
func (d *chatDispatcher) unregister(w *chatWaiter) {
	d.mu.Lock()
	delete(d.waiters, w)
	d.mu.Unlock()
}

// onlineParticipants 返回当前正在 wait 的全部 participant uuid（去重，顺序不定）。
// 在线 = 正在 wait 长轮询（人类与 Agent 角色同一标准）。
func (d *chatDispatcher) onlineParticipants() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	seen := map[string]bool{}
	out := []string{}
	for w := range d.waiters {
		for p := range w.participants {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// notify 新消息落库后调用：查 channel_members 得到该频道成员，只通知其中在线的等待者。
// 非阻塞投递（缓冲 1），已满则丢弃——通知只是"有新消息"的提示，客户端会自行拉取。
func (d *chatDispatcher) notify(channelID string, maxSeq int64) {
	members := chatChannelMemberSet(channelID)
	if len(members) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for w := range d.waiters {
		for p := range w.participants {
			if !members[p] {
				continue
			}
			ev := chatEvent{Channel: channelID, MaxID: maxSeq, Participant: p}
			select {
			case w.ch <- ev:
			default:
			}
		}
	}
}
