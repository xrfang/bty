package serve

import "sync"

// lastModel 记录会话最后使用（发送时）的模型。
// 唯一写入点是 WS send 帧处理：发送即权威，不等落盘。
// 重启丢失可接受：前端兜底链会退化到最后落盘 assistant 消息。
type lastModel struct {
	Vendor string
	Name   string
}

var sessionModels = struct {
	mu sync.RWMutex
	m  map[string]lastModel
}{
	m: make(map[string]lastModel),
}

// SetSessionModel 记录会话最后使用的模型；vendor/name 均为空串时不记录。
func SetSessionModel(sid, vendor, name string) {
	if vendor == "" && name == "" {
		return
	}
	sessionModels.mu.Lock()
	defer sessionModels.mu.Unlock()
	sessionModels.m[sid] = lastModel{Vendor: vendor, Name: name}
}

// SessionModel 返回会话最后使用的模型；不存在时 ok=false。
func SessionModel(sid string) (lastModel, bool) {
	sessionModels.mu.RLock()
	defer sessionModels.mu.RUnlock()
	lm, ok := sessionModels.m[sid]
	return lm, ok
}

// DeleteSessionModel 删除会话的最后模型记录（会话关闭/清理时调用）。
func DeleteSessionModel(sid string) {
	sessionModels.mu.Lock()
	defer sessionModels.mu.Unlock()
	delete(sessionModels.m, sid)
}
