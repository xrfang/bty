package serve

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
)

// TestMetaHistoryAppendParams 校验参数快照的唯一写入点：Append 在落盘前把本轮用户请求的
// 参数写进待落盘的 user 消息 Params（覆盖 SDK「温度 0 即不设该字段」的行为），
// 广播的 msg-committed.params 与落盘消息是同一份数据；无参数的轮次整段省略。
func TestMetaHistoryAppendParams(t *testing.T) {
	loadConfig(18904, t.TempDir())
	register()
	db := cf.DB()
	dbop.Exec(db, `INSERT INTO users (login, passwd) VALUES ('p', 'x')`)
	uid := dbop.QueryRow(db, `SELECT id FROM users WHERE login='p'`).Uint("id")
	const sid = "s-history-meta-params"
	dbop.Exec(db, `INSERT INTO sessions (id, user_id) VALUES (?, ?)`, sid, uid)

	folder, err := newBoundHistory(uid, sid)
	if err != nil {
		t.Fatalf("bind history: %v", err)
	}

	prevEmit := onMetaEmit
	var events []metaEvent
	onMetaEmit = func(_ string, m metaEvent) {
		if m.Type == "msg-committed" {
			events = append(events, m)
		}
	}
	defer func() { onMetaEmit = prevEmit }()

	tZero := 0.0
	round := &openai.Params{Temperature: &tZero, Reasoning: "high", MaxTokens: 4096, MaxRounds: 40}
	mh := &metaHistory{historySession: folder, sink: newSessionSink(sid), round: round}
	if err := mh.Append(openai.SystemText("sys")); err != nil {
		t.Fatalf("append system: %v", err)
	}
	user := openai.UserText("hello")
	user.ID = "cli-1"
	if err := mh.Append(user); err != nil {
		t.Fatalf("append user: %v", err)
	}

	// bind 时 SetMeta 追加了一条 meta 版本戳（raw 0），故 system 占 raw 1，
	// user 的 seq = 2：事件 seq 与落盘位置同一口径。
	if len(events) != 1 {
		t.Fatalf("应广播 1 条 msg-committed，实际 %d", len(events))
	}
	ev := events[0]
	if ev.Seq == nil || *ev.Seq != 2 || ev.ClientID != "cli-1" {
		t.Fatalf("事件坐标不符: %+v", ev)
	}

	// 落盘后从 history 读回：温度 0.0 必须还在（bty 用本轮用户请求值补全，不信 SDK 的省略）。
	msgs, err := folder.Range(0, 0)
	if err != nil {
		t.Fatalf("读回历史: %v", err)
	}
	if len(msgs) != 3 {
		t.Fatalf("落盘消息 %d 条（含 1 条 meta），期望 3", len(msgs))
	}
	onDisk := msgs[2]
	if onDisk.Role != "user" || onDisk.ID != "cli-1" {
		t.Fatalf("落盘消息不符: role=%q id=%q", onDisk.Role, onDisk.ID)
	}
	if onDisk.Params == nil {
		t.Fatalf("user 消息应带 Params")
	}
	if onDisk.Params.Temperature == nil || *onDisk.Params.Temperature != 0 {
		t.Fatalf("温度 0.0 必须落盘: %+v", onDisk.Params)
	}
	if onDisk.Params.Reasoning != "high" || onDisk.Params.MaxTokens != 4096 || onDisk.Params.MaxRounds != 40 {
		t.Fatalf("其余参数落盘不符: %+v", onDisk.Params)
	}
	// 两态同源：实时事件与 history 读回是同一份 Params，仅转成线上形态。
	if !reflect.DeepEqual(ev.Params, toParamsWire(onDisk.Params)) {
		t.Fatalf("事件 params 与落盘消息不一致: event=%+v disk=%+v", ev.Params, onDisk.Params)
	}

	// 线上契约：params 是单层对象，逐字段 omitempty；温度 0 因指针而不被省略。
	var wire map[string]any
	wb, werr := json.Marshal(ev)
	if werr != nil {
		t.Fatalf("marshal event: %v", werr)
	}
	if werr := json.Unmarshal(wb, &wire); werr != nil {
		t.Fatalf("unmarshal event: %v", werr)
	}
	if _, ok := wire["selected"]; ok {
		t.Fatalf("不应再有 selected 字段: %s", wb)
	}
	if _, ok := wire["sent"]; ok {
		t.Fatalf("不应再有 sent 字段: %s", wb)
	}
	got, _ := wire["params"].(map[string]any)
	if got["temperature"] != float64(0) || got["reasoning"] != "high" ||
		got["max_tokens"] != float64(4096) || got["max_rounds"] != float64(40) {
		t.Fatalf("事件 params 线上取值不符: %s", wb)
	}

	// SDK 合成消息不广播（也不改写其 Params）。
	synth := openai.UserText("synthetic")
	synth.Origin = "length-feedback"
	if err := mh.Append(synth); err != nil {
		t.Fatalf("append synthetic: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("合成消息不应广播，实际 %d 条", len(events))
	}

	// 本轮没有参数（round == nil）：照常广播气泡，但事件省略 params、消息落盘也不带。
	mh.round = nil
	if err := mh.Append(openai.UserText("no params")); err != nil {
		t.Fatalf("append plain: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("应广播 2 条，实际 %d", len(events))
	}
	if events[1].Params != nil {
		t.Fatalf("无参数时应省略 params: %+v", events[1].Params)
	}
	b, err := json.Marshal(events[1])
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if bytes.Contains(b, []byte(`"params"`)) {
		t.Fatalf("无参数事件不应出现 params 字段: %s", b)
	}
	if msgs, err = folder.Range(0, 0); err != nil {
		t.Fatalf("读回历史: %v", err)
	}
	if len(msgs) != 5 {
		t.Fatalf("落盘消息 %d 条（含 1 条 meta），期望 5", len(msgs))
	}
	if last := msgs[4]; last.Role != "user" || last.Params != nil {
		t.Fatalf("无参数消息不应带 Params: role=%q params=%+v", last.Role, last.Params)
	}
}

// recWriter 记录 sink 推给前端的帧，便于断言异常路径上的用户可见输出。
type recWriter struct {
	mu  sync.Mutex
	got []struct {
		typ  string
		data json.RawMessage
	}
}

func (w *recWriter) WriteMessage(typ string, data json.RawMessage) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.got = append(w.got, struct {
		typ  string
		data json.RawMessage
	}{typ, append(json.RawMessage(nil), data...)})
	return nil
}

// frames 返回已收帧的类型清单（诊断用）。
func (w *recWriter) frames() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, 0, len(w.got))
	for _, m := range w.got {
		out = append(out, m.typ)
	}
	return out
}

// find 把首个同类型帧反序列化进 out；没有则返回 false。
func (w *recWriter) find(typ string, out any) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, m := range w.got {
		if m.typ != typ {
			continue
		}
		_ = json.Unmarshal(m.data, out)
		return true
	}
	return false
}

// TestRunChatModelUnavailableWritesNoParams 校验异常早退路径的写入不变量：模型不可用时
// runChat 在装配 metaHistory 之前就退回错误卡片，故既不落盘 user 消息、也不广播
// msg-committed（参数的唯一落盘点是 user 消息本身）；重复发送同一 client id 亦然。
func TestRunChatModelUnavailableWritesNoParams(t *testing.T) {
	loadConfig(18905, t.TempDir())
	register()
	db := cf.DB()
	dbop.Exec(db, `INSERT INTO users (login, passwd) VALUES ('p2', 'x')`)
	uid := dbop.QueryRow(db, `SELECT id FROM users WHERE login='p2'`).Uint("id")
	const sid = "s-runchat-no-model"
	dbop.Exec(db, `INSERT INTO sessions (id, user_id) VALUES (?, ?)`, sid, uid)

	prevEmit := onMetaEmit
	var mu sync.Mutex
	var metas []metaEvent
	onMetaEmit = func(_ string, m metaEvent) {
		mu.Lock()
		metas = append(metas, m)
		mu.Unlock()
	}
	defer func() { onMetaEmit = prevEmit }()

	sink := getOrCreate(sid)
	w := &recWriter{}
	unsub := sink.Subscribe(w)
	defer unsub()

	// vendor/model 都不存在 → GetModelByName 返回 ErrModelNotAvailable，runChat 早退。
	sel := testDefaults()
	runChat(uid, sid, "hello", "no-such-vendor", "no-such-model", sel, nil, "cli-early")
	// 同一 client id 重发同一轮：仍不应留下任何落盘消息。
	runChat(uid, sid, "hello", "no-such-vendor", "no-such-model", sel, nil, "cli-early")

	folder, err := newBoundHistory(uid, sid)
	if err != nil {
		t.Fatalf("bind history: %v", err)
	}
	// Count 含 bind 时追加的 meta 版本戳；异常早退不应落盘任何业务消息。
	msgs, err := folder.Load()
	if err != nil {
		t.Fatalf("load history: %v", err)
	}
	for _, m := range msgs {
		if m.Role != "meta" {
			t.Fatalf("异常早退不应落盘消息: role=%q", m.Role)
		}
	}

	var chatErr chatError
	if !w.find("error", &chatErr) {
		t.Fatalf("应退回错误卡片，实际帧: %v", w.frames())
	}
	if !strings.Contains(chatErr.Detail, ErrModelNotAvailable.Error()) {
		t.Fatalf("错误卡片详情应含模型不可用原因: %+v", chatErr)
	}

	mu.Lock()
	defer mu.Unlock()
	var finished bool
	for _, m := range metas {
		switch {
		case m.Type == "msg-committed":
			t.Fatalf("未落盘时不应广播 msg-committed: %+v", m)
		case m.Type == "chat-finished" && m.Reason == "error":
			finished = true
		}
	}
	if !finished {
		t.Fatalf("应以 error 收尾，实际 meta: %+v", metas)
	}
}
