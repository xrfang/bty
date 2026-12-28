package serve

import (
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/history"
)

// setupParamSession 起一套干净的 config（内存 DB + 临时 workDir），并建一个归属 uid 的空会话。
// 参数基线按 login 定位历史目录，故 users/sessions 两行必须先落盘。
func setupParamSession(t *testing.T, port int) (uint64, string) {
	t.Helper()
	loadConfig(port, t.TempDir())
	register()
	db := cf.DB()
	dbop.Exec(db, `INSERT INTO users (login, passwd) VALUES ('pb', 'x')`)
	uid := dbop.QueryRow(db, `SELECT id FROM users WHERE login='pb'`).Uint("id")
	const sid = "s-param-baseline"
	dbop.Exec(db, `INSERT INTO sessions (id, user_id) VALUES (?, ?)`, sid, uid)
	return uid, sid
}

// paramHistory 返回新建的已绑定历史，供用例追加消息（每实例读盘，模拟下一轮重新打开会话）。
func paramHistory(t *testing.T, uid uint64, sid string) history.Manager {
	t.Helper()
	folder, err := newBoundHistory(uid, sid)
	if err != nil {
		t.Fatalf("bind history: %v", err)
	}
	return folder
}

// f64/strp 生成指针，省去每个用例都写临时变量。
//
//go:fix inline
func f64(v float64) *float64 { return new(v) }

//go:fix inline
func strp(v string) *string { return new(v) }

// TestLoadSessionBaseline 校验继承基线只来自 jsonl 里最后一条真实 user 消息落盘的 Params。
func TestLoadSessionBaseline(t *testing.T) {
	uid, sid := setupParamSession(t, 18906)

	// 空会话（无 jsonl）没有任何基线，全部字段跟随全局默认。
	if base := loadSessionBaseline(uid, sid); base != (chatParam{}) {
		t.Fatalf("空会话基线应为零值: %+v", base)
	}

	folder := paramHistory(t, uid, sid)
	u1 := openai.UserText("q1")
	u1.Params = &openai.Params{Temperature: new(0.9), Reasoning: "high"}
	a1 := openai.Message{Role: "assistant", Content: []openai.ContentPart{{Type: "text", Text: "a1"}}}
	u2 := openai.UserText("q2")
	u2.Params = &openai.Params{Temperature: new(0.3)}
	if err := folder.Append(u1, a1, u2); err != nil {
		t.Fatalf("append: %v", err)
	}

	// 基线取最后一条 user 消息（0.3），不是首条的 0.9、也不是逐字段合并出来的混合体。
	base := loadSessionBaseline(uid, sid)
	if base.Temperature != 0.3 {
		t.Fatalf("基线温度 = %v，期望取最后一条的 0.3", base.Temperature)
	}
	if base.Reasoning != "" || base.MaxTokens != 0 || base.MaxRounds != 0 {
		t.Fatalf("基线应只是最后一条的完整快照: %+v", base)
	}
}

// TestLoadSessionBaselineSkipsUnreal 校验合成消息与非法档位值都不进基线。
func TestLoadSessionBaselineSkipsUnreal(t *testing.T) {
	uid, sid := setupParamSession(t, 18907)
	folder := paramHistory(t, uid, sid)

	u1 := openai.UserText("q1")
	u1.Params = &openai.Params{Temperature: new(0.3), MaxTokens: 2048}
	if err := folder.Append(u1); err != nil {
		t.Fatalf("append: %v", err)
	}

	// 合成消息（截断反馈/重试）不是用户请求：即便排在其后也不覆盖真实基线。
	synth := openai.UserText("继续")
	synth.Origin = "length-feedback"
	synth.Params = &openai.Params{Temperature: new(0.7)}
	if err := folder.Append(synth); err != nil {
		t.Fatalf("append synthetic: %v", err)
	}
	base := loadSessionBaseline(uid, sid)
	if base.Temperature != 0.3 || base.MaxTokens != 2048 {
		t.Fatalf("合成消息不应成为基线: %+v", base)
	}

	// 落盘档位非法（大写 HIGH）时该项被忽略：不去猜近似值，也不留下半截基线。
	bad := openai.UserText("q2")
	bad.Params = &openai.Params{Reasoning: "HIGH"}
	if err := folder.Append(bad); err != nil {
		t.Fatalf("append bad gear: %v", err)
	}
	if base := loadSessionBaseline(uid, sid); base != (chatParam{}) {
		t.Fatalf("非法档位不应污染基线: %+v", base)
	}

	// 合法档位与其余字段照常读回，证明上面忽略的只是 reasoning 一项、不是整条快照。
	good := openai.UserText("q3")
	good.Params = &openai.Params{Temperature: new(0.6), MaxTokens: 4096, MaxRounds: 40, Reasoning: "medium"}
	if err := folder.Append(good); err != nil {
		t.Fatalf("append good gear: %v", err)
	}
	base = loadSessionBaseline(uid, sid)
	if base.Temperature != 0.6 || base.MaxTokens != 4096 || base.MaxRounds != 40 || base.Reasoning != "medium" {
		t.Fatalf("合法快照读回不符: %+v", base)
	}
}

// testDefaults 是一组用于参数解析测试的全局默认参数。
func testDefaults() chatParam {
	return chatParam{Temperature: 0.5, MaxTokens: 4096, MaxRounds: 100, Reasoning: "low"}
}

// TestResolveChatParams 校验逐字段优先级：帧值 > 会话基线 > 全局默认。
func TestResolveChatParams(t *testing.T) {
	def := testDefaults()

	// 无基线、无帧值：三层里只剩全局默认。
	if eff := resolveChatParams(def, chatParam{}, nil); eff != def {
		t.Fatalf("应完全回落默认: %+v", eff)
	}

	// 基线覆盖部分字段；未覆盖项仍取默认。
	base := chatParam{Temperature: 0.8, MaxRounds: 30}
	eff := resolveChatParams(def, base, nil)
	if eff.Temperature != 0.8 || eff.MaxRounds != 30 {
		t.Fatalf("基线未生效: %+v", eff)
	}
	if eff.MaxTokens != def.MaxTokens || eff.Reasoning != def.Reasoning {
		t.Fatalf("未覆盖项应取默认: %+v", eff)
	}

	// 帧值压过基线（同字段），其余字段仍由基线/默认决定。
	frame := &paramsPatch{Temperature: new(0.9), Reasoning: new("high")}
	eff = resolveChatParams(def, base, frame)
	if eff.Temperature != 0.9 || eff.Reasoning != "high" {
		t.Fatalf("帧值未压过基线: %+v", eff)
	}
	if eff.MaxRounds != 30 || eff.MaxTokens != def.MaxTokens {
		t.Fatalf("帧未携带的字段应回落基线/默认: %+v", eff)
	}

	// 帧 reasoning 空串 = 清除基线覆盖，回落默认（而非保留基线值）。
	eff = resolveChatParams(def, chatParam{Reasoning: "high"}, &paramsPatch{Reasoning: new("")})
	if eff.Reasoning != def.Reasoning {
		t.Fatalf("空串应清除覆盖并回落默认: %+v", eff)
	}

	// 帧 reasoning 非法档位：忽略该帧值，基线原值继续生效。
	eff = resolveChatParams(def, chatParam{Reasoning: "high"}, &paramsPatch{Reasoning: new("HIGH")})
	if eff.Reasoning != "high" {
		t.Fatalf("非法帧档位不应生效: %+v", eff)
	}

	// 空 params 对象（前端总带 params 字段）：未携带的字段不得抹掉基线值。
	eff = resolveChatParams(def, base, &paramsPatch{})
	if eff.Temperature != 0.8 || eff.MaxRounds != 30 {
		t.Fatalf("空 params 对象不应抹除基线: %+v", eff)
	}
}

// TestXhighGearBaseline 校验 xhigh 档位落盘成功且基线读回为 xhigh。
func TestXhighGearBaseline(t *testing.T) {
	uid, sid := setupParamSession(t, 18908)
	folder := paramHistory(t, uid, sid)

	u1 := openai.UserText("q1")
	u1.Params = &openai.Params{Temperature: new(0.4), Reasoning: "xhigh"}
	if err := folder.Append(u1); err != nil {
		t.Fatalf("append xhigh: %v", err)
	}
	base := loadSessionBaseline(uid, sid)
	if base.Reasoning != "xhigh" || base.Temperature != 0.4 {
		t.Fatalf("xhigh 基线未生效: %+v", base)
	}
}

// TestXhighGearFrame 校验 WS 帧值 xhigh 通过校验并覆盖会话基线。
func TestXhighGearFrame(t *testing.T) {
	def := testDefaults()
	base := chatParam{Reasoning: "high"}
	frame := &paramsPatch{Reasoning: new("xhigh")}
	eff := resolveChatParams(def, base, frame)
	if eff.Reasoning != "xhigh" {
		t.Fatalf("帧 xhigh 未覆盖基线: %+v", eff)
	}
	if eff.Temperature != def.Temperature {
		t.Fatalf("其余字段应回落默认: %+v", eff)
	}
}
