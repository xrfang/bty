package serve

import (
	"strings"

	"go.xrfang.cn/openai"
)

// metaHistory 包装 historySession：user 消息落盘即广播 msg-committed meta 事件，
// 携带该消息的 jsonl raw 序号（区别于 chunk 流序号）与 client id，前端据此回填/
// 插入气泡的 data-seq。Append 同步写盘并刷新缓存，故 Append 前的 Count() 即首条
// 新消息的 raw 序号。
//
// 风险标注：history.Replace（会话压缩）会整体重排 raw 序号，一旦启用必须广播
// "坐标失效"并让前端整批刷新，否则所有 data-seq 都是旧坐标。现网未调用 Replace。
//
// 参数快照同样在 Append 处落定：round 是本轮用户请求的参数，写进待落盘的 user 消息后随
// jsonl 一起持久化，实时事件与重载后的 history 因此读到同一份数据；这份快照同时充当
// 下一轮参数继承的基线（取最后一条真实 user 消息的 Params）。
type metaHistory struct {
	*historySession
	sink *sessionSink
	// round 本轮用户请求的参数（runChat 组装后填入），落盘前写入 user 消息的 Params。
	round *openai.Params
}

func (h *metaHistory) Append(msgs ...openai.Message) error {
	defer lockSession(h.sid)()
	base, err := h.Manager.Count()
	if err != nil {
		// 取不到基数就无法给出正确 seq：照常落盘，只放弃广播。
		base = -1
	}
	// 落盘前补全参数快照：SDK 自己那份在温度为 0 时会省略该字段，改以 bty 组装的
	// 用户请求值为准。合成消息（Origin!=""）保留 SDK 写入的快照，不顺带改写。
	if h.round != nil {
		for i := range msgs {
			if msgs[i].Role == "user" && msgs[i].Origin == "" {
				msgs[i].Params = h.round
			}
		}
	}
	if err := h.appendLocked(msgs...); err != nil {
		return err
	}
	if base < 0 {
		return nil
	}
	for i := range msgs {
		if msgs[i].Role != "user" {
			continue
		}
		// SDK 合成消息（截断反馈/空响应重试等）不广播，避免前端出现实时绿泡泡
		if msgs[i].Origin != "" {
			continue
		}
		seq := base + i
		h.sink.EmitMeta(metaEvent{
			Type:     "msg-committed",
			Role:     "user",
			Seq:      &seq,
			ClientID: msgs[i].ID,
			Content:  userTextOf(msgs[i]),
			Time:     msgs[i].UnixSecs,
			Params:   toParamsWire(msgs[i].Params),
		})
	}
	return nil
}

// userTextOf 拼接消息中的文本 part；图片 part（base64 dataURL）不进 meta 事件。
func userTextOf(m openai.Message) string {
	var sb strings.Builder
	for _, p := range m.Content {
		if p.Type == "text" {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}
