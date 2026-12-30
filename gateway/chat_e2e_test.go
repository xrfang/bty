//go:build e2e

// 真实 gateway 进程内 e2e：启动完整 gateway HTTP 服务，用 Agent API Key 走通聊天协议，
// 并用两个并发客户端验证长轮询分发。运行：go test -tags e2e ./gateway -run TestChatE2E -v
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"
	"uuid"

	"bty/internal"
	"bty/internal/keyex"

	"github.com/urfave/cli/v3"
	"go.xrfang.cn/dbop/v2"
)

// e2eResp 是一次真实 HTTP 请求的解析结果。
type e2eResp struct {
	Status int
	Code   int
	Data   json.RawMessage
	Mesg   string
	Raw    string
}

// e2eEnv 持有真实 gateway 的地址与 HTTP 客户端。
type e2eEnv struct {
	t      *testing.T
	base   string
	client *http.Client
}

// do 发真实 HTTP 请求并解析 hap 响应。
func (e *e2eEnv) do(method, path string, body any, bearer string) e2eResp {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("序列化 body 失败: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.base+path, rdr)
	if err != nil {
		e.t.Fatalf("构造请求失败: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("请求失败 %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var cr struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
		Mesg string          `json:"mesg"`
	}
	_ = json.Unmarshal(raw, &cr)
	return e2eResp{Status: resp.StatusCode, Code: cr.Code, Data: cr.Data, Mesg: cr.Mesg, Raw: string(raw)}
}

// expect 断言 hap 响应码（hap 的 JSON 响应 HTTP 恒为 200，状态在 body.code 里）。
func (e *e2eEnv) expect(r e2eResp, code int, what string) {
	e.t.Helper()
	if r.Code != code {
		e.t.Fatalf("%s: code %d，期望 %d；body=%s", what, r.Code, code, r.Raw)
	}
}

// expectReason 断言 401 响应 data.reason。
func (e *e2eEnv) expectReason(r e2eResp, reason, what string) {
	e.t.Helper()
	var d struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(r.Data, &d)
	if d.Reason != reason {
		e.t.Fatalf("%s: reason=%q，期望 %q；body=%s", what, d.Reason, reason, r.Raw)
	}
}

// waitAsync 在后台发起一次长轮询等待，结果通过 channel 返回。
func (e *e2eEnv) waitAsync(bearer string, timeoutSec int) <-chan e2eResp {
	ch := make(chan e2eResp, 1)
	go func() {
		ch <- e.do(http.MethodGet, fmt.Sprintf("/api/chat/wait?timeout=%d", timeoutSec), nil, bearer)
	}()
	return ch
}

// e2eNewUUID 生成客户端消息 uuidv4。
func e2eNewUUID() string { return uuid.NewV4().String() }

// e2eFreePort 取一个空闲本地端口。
func e2eFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("取空闲端口失败: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// e2eStartGateway 用临时 workdir 启动真实 gateway HTTP 服务（调用生产 Handler），
// 预置两个 Agent 的 API Key，返回可访问的 e2eEnv。
func e2eStartGateway(t *testing.T, keyA, keyB string) *e2eEnv {
	t.Helper()
	dir := t.TempDir()
	port := e2eFreePort(t)

	// 预置两个 Agent（真实 gateway 的 Bearer 鉴权查 agents 表）。
	db := internal.OpenDB(filepath.Join(dir, "botany.db"), "gateway")
	for _, a := range []struct{ name, key string }{{"agentA", keyA}, {"agentB", keyB}} {
		dbop.Exec(db, `INSERT INTO agents (name, key_hash, created, updated) VALUES (?,?,?,?)`,
			a.name, keyex.HashAPIKey(a.key), time.Now().Unix(), time.Now().Unix())
	}
	db.Close()

	cmd := &cli.Command{
		Name: "bty",
		Flags: []cli.Flag{
			&cli.IntFlag{Name: "port"},
			&cli.StringFlag{Name: "workdir"},
		},
		Commands: []*cli.Command{{
			Name: "gateway",
			Flags: []cli.Flag{
				&cli.StringFlag{Name: "https"},
				&cli.StringFlag{Name: "data-ports"},
			},
			Arguments: []cli.Argument{&cli.StringArg{Name: "name"}},
			Action:    Handler,
		}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	args := []string{"bty", "--port", strconv.Itoa(port), "--workdir", dir, "gateway", "e2egw"}
	go func() {
		_ = cmd.Run(ctx, args)
	}()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: 40 * time.Second}
	// 轮询 /api/version 直到服务就绪。
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, err := client.Get(base + "/api/version")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("gateway 未在 15 秒内就绪（%s）", base)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return &e2eEnv{t: t, base: base, client: client}
}

// TestChatE2E 在真实运行的 gateway 上验证聊天协议：Agent API Key 鉴权、频道/成员/消息/
// 提及/退出/分页/幂等，以及双客户端并发长轮询分发。
func TestChatE2E(t *testing.T) {
	const keyA = "e2e-key-agentA"
	const keyB = "e2e-key-agentB"
	e := e2eStartGateway(t, keyA, keyB)

	// ---- 1. Agent API Key 鉴权与首次自动登记 ----
	e.expect(e.do(http.MethodGet, "/api/chat/me", nil, ""), 401, "无凭据 /api/chat/me")
	e.expectReason(e.do(http.MethodGet, "/api/chat/me", nil, ""), "no_session", "无凭据")
	e.expect(e.do(http.MethodGet, "/api/chat/me", nil, "bad-key"), 401, "无效 key")
	e.expectReason(e.do(http.MethodGet, "/api/chat/me", nil, "bad-key"), "invalid_key", "无效 key")

	type meView struct {
		UUID     string  `json:"uuid"`
		Nickname string  `json:"nickname"`
		IsAgent  bool    `json:"is_agent"`
		Owner    *string `json:"owner"`
		Login    *string `json:"login"`
	}
	r := e.do(http.MethodGet, "/api/chat/me", nil, keyA)
	e.expect(r, 200, "Agent A /api/chat/me")
	var meA meView
	if err := json.Unmarshal(r.Data, &meA); err != nil {
		t.Fatalf("解析 meA 失败: %v", err)
	}
	if meA.UUID == "" || !meA.IsAgent || meA.Owner == nil || *meA.Owner != "agentA" ||
		meA.Nickname != "agentA" || meA.Login != nil {
		t.Fatalf("Agent A 身份字段不符: %+v", meA)
	}
	r = e.do(http.MethodGet, "/api/chat/me", nil, keyA)
	var meA2 meView
	json.Unmarshal(r.Data, &meA2)
	if meA2.UUID != meA.UUID {
		t.Fatalf("Agent 自动登记应幂等: %s vs %s", meA.UUID, meA2.UUID)
	}
	r = e.do(http.MethodGet, "/api/chat/me", nil, keyB)
	e.expect(r, 200, "Agent B /api/chat/me")
	var meB meView
	json.Unmarshal(r.Data, &meB)
	if meB.UUID == "" || meB.UUID == meA.UUID || meB.Owner == nil || *meB.Owner != "agentB" {
		t.Fatalf("Agent B 身份字段不符: %+v", meB)
	}

	// ---- 2. 创建频道并自动成为成员 ----
	type chView struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Memo        string `json:"memo"`
		Created     int64  `json:"created"`
		MemberCount int64  `json:"member_count"`
		MaxSeq      int64  `json:"max_seq"`
		LastTime    int64  `json:"last_time"`
	}
	r = e.do(http.MethodPost, "/api/chat/channels", map[string]any{"name": "产品讨论", "memo": "e2e 测试"}, keyA)
	e.expect(r, 200, "创建频道")
	var ch1 chView
	json.Unmarshal(r.Data, &ch1)
	if ch1.ID == "" || ch1.Name != "产品讨论" || ch1.Memo != "e2e 测试" ||
		ch1.MemberCount != 1 || ch1.MaxSeq != 0 || ch1.LastTime != ch1.Created {
		t.Fatalf("创建频道返回不符: %+v", ch1)
	}
	// 空名 / 超长名 400。
	e.expect(e.do(http.MethodPost, "/api/chat/channels", map[string]any{"name": "   "}, keyA), 400, "空频道名")
	longName := ""
	for range 33 {
		longName += "字"
	}
	e.expect(e.do(http.MethodPost, "/api/chat/channels", map[string]any{"name": longName}, keyA), 400, "超长频道名")

	// 频道列表含该频道，且字段齐全。
	r = e.do(http.MethodGet, "/api/chat/channels", nil, keyB)
	e.expect(r, 200, "频道列表")
	var list struct {
		Channels []chView `json:"channels"`
	}
	json.Unmarshal(r.Data, &list)
	if len(list.Channels) != 1 || list.Channels[0].ID != ch1.ID || list.Channels[0].MemberCount != 1 {
		t.Fatalf("频道列表不符: %+v", list.Channels)
	}

	// 成员列表：仅创建者 A。
	type memberView struct {
		UUID     string  `json:"uuid"`
		Nickname string  `json:"nickname"`
		Login    *string `json:"login"`
		Owner    *string `json:"owner"`
	}
	membersOf := func(chID string) []memberView {
		t.Helper()
		rr := e.do(http.MethodGet, "/api/chat/channels/"+chID+"/members", nil, keyB)
		e.expect(rr, 200, "成员列表")
		var ml struct {
			Members []memberView `json:"members"`
		}
		json.Unmarshal(rr.Data, &ml)
		return ml.Members
	}
	if ms := membersOf(ch1.ID); len(ms) != 1 || ms[0].UUID != meA.UUID || ms[0].Owner == nil || *ms[0].Owner != "agentA" {
		t.Fatalf("创建者应自动成为成员: %+v", ms)
	}

	// ---- 3. 无 ACL：非成员 B 可读可写，发言自动成为成员 ----
	type msgView struct {
		UUID           string   `json:"uuid"`
		Seq            int64    `json:"seq"`
		Sender         string   `json:"sender"`
		SenderNickname string   `json:"sender_nickname"`
		SenderIsAgent  bool     `json:"sender_is_agent"`
		Created        int64    `json:"created"`
		Content        string   `json:"content"`
		Mentions       []string `json:"mentions"`
	}
	type msgsView struct {
		Messages []msgView `json:"messages"`
		MaxSeq   int64     `json:"max_seq"`
		HasMore  bool      `json:"has_more"`
	}
	listMsgs := func(chID, query string) msgsView {
		t.Helper()
		rr := e.do(http.MethodGet, "/api/chat/channels/"+chID+"/messages"+query, nil, keyA)
		e.expect(rr, 200, "拉取消息")
		var mv msgsView
		json.Unmarshal(rr.Data, &mv)
		return mv
	}
	if mv := listMsgs(ch1.ID, ""); len(mv.Messages) != 0 || mv.MaxSeq != 0 || mv.HasMore {
		t.Fatalf("空频道消息不符: %+v", mv)
	}
	u1 := e2eNewUUID()
	r = e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/messages",
		map[string]any{"uuid": u1, "content": "hello"}, keyB)
	e.expect(r, 200, "非成员 B 发言")
	var postRes map[string]any
	json.Unmarshal(r.Data, &postRes)
	if len(postRes) != 1 || postRes["max_seq"] == nil {
		t.Fatalf("POST 消息响应应只含 max_seq: %s", r.Raw)
	}
	if postRes["max_seq"].(float64) != 1 {
		t.Fatalf("首条消息 max_seq 应为 1: %v", postRes["max_seq"])
	}
	if ms := membersOf(ch1.ID); len(ms) != 2 {
		t.Fatalf("B 发言后应自动成为成员，实际成员数 %d", len(ms))
	}
	mv := listMsgs(ch1.ID, "")
	if len(mv.Messages) != 1 || mv.Messages[0].UUID != u1 || mv.Messages[0].Seq != 1 ||
		mv.Messages[0].Sender != meB.UUID || mv.Messages[0].SenderNickname != "agentB" ||
		!mv.Messages[0].SenderIsAgent || mv.Messages[0].Content != "hello" || len(mv.Messages[0].Mentions) != 0 {
		t.Fatalf("消息内容不符: %+v", mv.Messages)
	}

	// ---- 4. 客户端 UUID 幂等（含跨频道碰撞） ----
	r = e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/messages",
		map[string]any{"uuid": u1, "content": "重复提交"}, keyB)
	e.expect(r, 200, "重复 uuid 提交")
	json.Unmarshal(r.Data, &postRes)
	if postRes["max_seq"].(float64) != 1 {
		t.Fatalf("重复 uuid 应返回当前 max_seq=1: %v", postRes["max_seq"])
	}
	if mv := listMsgs(ch1.ID, ""); len(mv.Messages) != 1 {
		t.Fatalf("重复 uuid 不应新增消息行，实际 %d 条", len(mv.Messages))
	}
	// 同一 uuid 发到另一频道：不插入，返回目标频道当前 max_seq=0。
	r = e.do(http.MethodPost, "/api/chat/channels", map[string]any{"name": "第二频道"}, keyA)
	e.expect(r, 200, "创建第二频道")
	var ch2 chView
	json.Unmarshal(r.Data, &ch2)
	r = e.do(http.MethodPost, "/api/chat/channels/"+ch2.ID+"/messages",
		map[string]any{"uuid": u1, "content": "跨频道碰撞"}, keyB)
	e.expect(r, 200, "跨频道 uuid 碰撞")
	json.Unmarshal(r.Data, &postRes)
	if postRes["max_seq"].(float64) != 0 {
		t.Fatalf("跨频道碰撞应返回目标频道 max_seq=0: %v", postRes["max_seq"])
	}
	if mv := listMsgs(ch2.ID, ""); len(mv.Messages) != 0 {
		t.Fatalf("跨频道碰撞不应插入消息，实际 %d 条", len(mv.Messages))
	}
	// 非法 uuid 400。
	e.expect(e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/messages",
		map[string]any{"uuid": "not-a-uuid", "content": "x"}, keyB), 400, "非法 uuid")

	// ---- 5. 结构化 @ 提及：被提及者自动成为成员，目标不存在 400 ----
	r = e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/messages",
		map[string]any{"uuid": e2eNewUUID(), "content": "@agentA 看一下", "mentions": []string{meA.UUID}}, keyB)
	e.expect(r, 200, "带提及发言")
	e.expect(e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/messages",
		map[string]any{"uuid": e2eNewUUID(), "content": "x", "mentions": []string{e2eNewUUID()}}, keyB), 400, "提及不存在")
	// 新频道里 B 提及 A → A 自动成为成员。
	r = e.do(http.MethodPost, "/api/chat/channels", map[string]any{"name": "第三频道"}, keyA)
	e.expect(r, 200, "创建第三频道")
	var ch3 chView
	json.Unmarshal(r.Data, &ch3)
	r = e.do(http.MethodPost, "/api/chat/channels/"+ch3.ID+"/messages",
		map[string]any{"uuid": e2eNewUUID(), "content": "hi", "mentions": []string{meA.UUID}}, keyB)
	e.expect(r, 200, "第三频道发言并提及 A")
	if ms := membersOf(ch3.ID); len(ms) != 2 {
		t.Fatalf("被 @ 后应自动成为成员，实际成员数 %d", len(ms))
	}

	// ---- 6. 分页：默认最新、after/before、limit 上限、has_more ----
	for i := 3; i <= 5; i++ {
		e.expect(e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/messages",
			map[string]any{"uuid": e2eNewUUID(), "content": fmt.Sprintf("m%d", i)}, keyA), 200, "追加消息")
	}
	if mv := listMsgs(ch1.ID, "?limit=2"); len(mv.Messages) != 2 || mv.Messages[0].Seq != 4 ||
		mv.Messages[1].Seq != 5 || !mv.HasMore || mv.MaxSeq != 5 {
		t.Fatalf("limit=2 分页不符: %+v", mv)
	}
	if mv := listMsgs(ch1.ID, "?after=3"); len(mv.Messages) != 2 || mv.Messages[0].Seq != 4 || mv.Messages[1].Seq != 5 {
		t.Fatalf("after=3 增量不符: %+v", mv)
	}
	if mv := listMsgs(ch1.ID, "?before=4"); len(mv.Messages) != 3 || mv.Messages[0].Seq != 1 || mv.Messages[2].Seq != 3 {
		t.Fatalf("before=4 回补不符: %+v", mv)
	}
	if mv := listMsgs(ch1.ID, "?limit=999"); len(mv.Messages) != 5 || mv.HasMore {
		t.Fatalf("limit 上限应截断到 200 且返回全部 5 条: %+v", mv)
	}

	// ---- 7. 退出频道：移除成员、保留频道与历史、幂等、可再次发言重新加入 ----
	e.expect(e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/leave", nil, keyB), 200, "B 退出频道")
	if ms := membersOf(ch1.ID); len(ms) != 1 || ms[0].UUID != meA.UUID {
		t.Fatalf("退出后成员应只剩 A: %+v", ms)
	}
	e.expect(e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/leave", nil, keyB), 200, "重复退出幂等")
	if mv := listMsgs(ch1.ID, ""); len(mv.Messages) != 5 {
		t.Fatalf("退出后历史消息应保留，实际 %d 条", len(mv.Messages))
	}
	// 退出后仍可读写（无 ACL），发言重新成为成员。
	r = e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/messages",
		map[string]any{"uuid": e2eNewUUID(), "content": "回来了"}, keyB)
	e.expect(r, 200, "退出后仍可发言")
	if ms := membersOf(ch1.ID); len(ms) != 2 {
		t.Fatalf("再次发言应重新成为成员，实际成员数 %d", len(ms))
	}

	// ---- 8. @ 候选：排除自己、q 过滤 ----
	r = e.do(http.MethodGet, "/api/chat/participants", nil, keyA)
	e.expect(r, 200, "@ 候选")
	var parts struct {
		Participants []memberView `json:"participants"`
	}
	json.Unmarshal(r.Data, &parts)
	if len(parts.Participants) != 1 || parts.Participants[0].UUID != meB.UUID {
		t.Fatalf("@ 候选应排除自己且含 B: %+v", parts.Participants)
	}
	r = e.do(http.MethodGet, "/api/chat/participants?q=agentB", nil, keyA)
	json.Unmarshal(r.Data, &parts)
	if len(parts.Participants) != 1 || parts.Participants[0].UUID != meB.UUID {
		t.Fatalf("q=agentB 过滤不符: %+v", parts.Participants)
	}
	r = e.do(http.MethodGet, "/api/chat/participants?q=zzz", nil, keyA)
	json.Unmarshal(r.Data, &parts)
	if len(parts.Participants) != 0 {
		t.Fatalf("q=zzz 应无结果: %+v", parts.Participants)
	}

	// ---- 9. 404 频道不存在 ----
	e.expect(e.do(http.MethodGet, "/api/chat/channels/"+e2eNewUUID()+"/messages", nil, keyA), 404, "不存在频道消息")
	e.expect(e.do(http.MethodGet, "/api/chat/channels/"+e2eNewUUID()+"/members", nil, keyA), 404, "不存在频道成员")

	// ---- 10. 长轮询：双客户端并发等待，新消息到达时同时收到 {channel, max_id} ----
	type waitView struct {
		Channels []struct {
			Channel string `json:"channel"`
			MaxID   int64  `json:"max_id"`
		} `json:"channels"`
	}
	wa := e.waitAsync(keyA, 5)
	wb := e.waitAsync(keyB, 5)
	time.Sleep(500 * time.Millisecond) // 等两个等待请求完成注册
	r = e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/messages",
		map[string]any{"uuid": e2eNewUUID(), "content": "触发分发"}, keyA)
	e.expect(r, 200, "触发分发的发言")
	json.Unmarshal(r.Data, &postRes)
	wantMax := int64(postRes["max_seq"].(float64))
	for _, ch := range []<-chan e2eResp{wa, wb} {
		select {
		case rr := <-ch:
			e.expect(rr, 200, "并发 wait")
			var wv waitView
			json.Unmarshal(rr.Data, &wv)
			if len(wv.Channels) != 1 || wv.Channels[0].Channel != ch1.ID || wv.Channels[0].MaxID != wantMax {
				t.Fatalf("并发 wait 载荷不符: %s（期望 channel=%s max_id=%d）", rr.Raw, ch1.ID, wantMax)
			}
		case <-time.After(6 * time.Second):
			t.Fatalf("并发 wait 未在 6 秒内返回")
		}
	}

	// 超时无事件：200 + {"channels":[]}。
	start := time.Now()
	r = e.do(http.MethodGet, "/api/chat/wait?timeout=1", nil, keyA)
	e.expect(r, 200, "wait 超时")
	var wv waitView
	json.Unmarshal(r.Data, &wv)
	if len(wv.Channels) != 0 {
		t.Fatalf("超时应返回空 channels: %s", r.Raw)
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("wait 超时过早返回: %v", elapsed)
	}

	// 幂等命中不触发分发：B 等待期间 A 重复提交已有 uuid，B 应超时返回空。
	wb = e.waitAsync(keyB, 1)
	time.Sleep(300 * time.Millisecond)
	e.expect(e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/messages",
		map[string]any{"uuid": u1, "content": "幂等不广播"}, keyA), 200, "幂等重提")
	select {
	case rr := <-wb:
		e.expect(rr, 200, "幂等后 wait")
		json.Unmarshal(rr.Data, &wv)
		if len(wv.Channels) != 0 {
			t.Fatalf("幂等命中不应触发分发: %s", rr.Raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("幂等后 wait 未返回")
	}

	// 非成员不接收分发：A 在 ch4 发言，非成员 B 的等待应超时返回空。
	r = e.do(http.MethodPost, "/api/chat/channels", map[string]any{"name": "第四频道"}, keyA)
	e.expect(r, 200, "创建第四频道")
	var ch4 chView
	json.Unmarshal(r.Data, &ch4)
	wb = e.waitAsync(keyB, 1)
	time.Sleep(300 * time.Millisecond)
	e.expect(e.do(http.MethodPost, "/api/chat/channels/"+ch4.ID+"/messages",
		map[string]any{"uuid": e2eNewUUID(), "content": "只通知成员"}, keyA), 200, "ch4 发言")
	select {
	case rr := <-wb:
		e.expect(rr, 200, "非成员 wait")
		json.Unmarshal(rr.Data, &wv)
		if len(wv.Channels) != 0 {
			t.Fatalf("非成员不应收到分发: %s", rr.Raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("非成员 wait 未返回")
	}

	// ---- 11. 限流：创建频道 10 次/分钟，第 11 次 429 ----
	for i := 0; i < 10; i++ {
		e.expect(e.do(http.MethodPost, "/api/chat/channels",
			map[string]any{"name": fmt.Sprintf("限流频道%d", i)}, keyB), 200, "创建频道限流内")
	}
	e.expect(e.do(http.MethodPost, "/api/chat/channels",
		map[string]any{"name": "限流频道溢出"}, keyB), 429, "创建频道超限")

	// ---- 12. 限流：发言 60 次/分钟，超限 429 ----
	hit429 := false
	okCount := 0
	for i := 0; i < 70; i++ {
		rr := e.do(http.MethodPost, "/api/chat/channels/"+ch1.ID+"/messages",
			map[string]any{"uuid": e2eNewUUID(), "content": "限流测试"}, keyB)
		if rr.Code == 429 {
			hit429 = true
			break
		}
		e.expect(rr, 200, "发言限流内")
		okCount++
	}
	if !hit429 || okCount < 40 {
		t.Fatalf("发言限流未按预期触发: hit429=%v okCount=%d", hit429, okCount)
	}
}
