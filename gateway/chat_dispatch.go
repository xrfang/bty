package gateway

import "sync"

// chatEvent 是长轮询下发的载荷：只报"哪个频道有新消息、最大序号是多少"。
type chatEvent struct {
	Channel string `json:"channel"`
	MaxID   int64  `json:"max_id"`
}

// chatWaiter 是一个在线等待者（一次 /api/chat/wait 请求）。
type chatWaiter struct {
	participant string
	ch          chan chatEvent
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

// register 登记一个等待者。
func (d *chatDispatcher) register(participant string) *chatWaiter {
	w := &chatWaiter{participant: participant, ch: make(chan chatEvent, 1)}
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

// notify 新消息落库后调用：查 channel_members 得到该频道成员，只通知其中在线的等待者。
// 非阻塞投递（缓冲 1），已满则丢弃——通知只是"有新消息"的提示，客户端会自行拉取。
func (d *chatDispatcher) notify(channelID string, maxSeq int64) {
	members := chatChannelMemberSet(channelID)
	if len(members) == 0 {
		return
	}
	ev := chatEvent{Channel: channelID, MaxID: maxSeq}
	d.mu.Lock()
	defer d.mu.Unlock()
	for w := range d.waiters {
		if !members[w.participant] {
			continue
		}
		select {
		case w.ch <- ev:
		default:
		}
	}
}
