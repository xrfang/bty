package serve

import (
	"net/http"
	"slices"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// paramsPatch 是 WS send 帧携带的参数补丁：指针 nil = 未携带（不改该项），
// Reasoning 指向空串 = 清除该项会话覆盖（回落默认）。
type paramsPatch struct {
	Temperature *float64 `json:"temperature,omitempty"`
	MaxTokens   *int     `json:"max_tokens,omitempty"`
	MaxRounds   *int     `json:"max_rounds,omitempty"`
	Reasoning   *string  `json:"reasoning,omitempty"`
}

// reasoningGears 是合法的推理档位集合，用于校验落盘与帧值。
// 方言映射后的下发值不进这里，故落盘始终是可读回的档位原值。
var reasoningGears = map[string]bool{"none": true, "low": true, "medium": true, "high": true, "xhigh": true}

// loadSessionBaseline 取会话参数基线：jsonl 中最后一条真实 user 消息落盘的 Params。
// 合成消息（Origin!=""，截断反馈/重试）不是用户请求，跳过。取不到时返回零值，
// 即全部字段跟随全局默认。
func loadSessionBaseline(uid uint64, sid string) chatParam {
	var base chatParam
	folder, err := newBoundHistory(uid, sid)
	if err != nil {
		chatlog("session baseline bind fail", "sid", sid, "err", err.Error())
		return base
	}
	entries := folder.List("user")
	for _, entrie := range slices.Backward(entries) {
		msgs, err := folder.Range(entrie.Index, 1)
		if err != nil || len(msgs) == 0 {
			continue
		}
		m := msgs[0]
		p := m.Params
		if m.Origin != "" || p == nil {
			continue
		}
		if p.Temperature != nil {
			base.Temperature = *p.Temperature
		}
		if p.MaxTokens > 0 {
			base.MaxTokens = p.MaxTokens
		}
		if p.MaxRounds > 0 {
			base.MaxRounds = p.MaxRounds
		}
		if reasoningGears[p.Reasoning] {
			base.Reasoning = p.Reasoning
		}
		return base
	}
	return base
}

// resolveChatParams 逐字段解析本轮生效参数：帧值 > 会话基线 > 全局默认。
// base 的零值字段代表该项无基线，故 0 温 / 0 档位无法被基线表达（视为跟随默认）。
// frame 为 nil 表示本轮未携带参数；解析结果不回写任何持久状态。
func resolveChatParams(defaults, base chatParam, frame *paramsPatch) chatParam {
	eff := defaults
	if base.Temperature != 0 {
		eff.Temperature = base.Temperature
	}
	if base.MaxTokens != 0 {
		eff.MaxTokens = base.MaxTokens
	}
	if base.MaxRounds != 0 {
		eff.MaxRounds = base.MaxRounds
	}
	if base.Reasoning != "" {
		eff.Reasoning = base.Reasoning
	}
	if frame != nil {
		if frame.Temperature != nil {
			eff.Temperature = *frame.Temperature
		}
		if frame.MaxTokens != nil {
			eff.MaxTokens = *frame.MaxTokens
		}
		if frame.MaxRounds != nil {
			eff.MaxRounds = *frame.MaxRounds
		}
		if frame.Reasoning != nil {
			switch {
			case *frame.Reasoning == "":
				eff.Reasoning = defaults.Reasoning // 帧值空串 = 清除会话覆盖
			case reasoningGears[*frame.Reasoning]:
				eff.Reasoning = *frame.Reasoning
			}
		}
	}
	return eff
}

// paramsOf 把 chatParam 转成前端消费的参数快照形态（与 msg-committed 同一种形状）。
func paramsOf(cp chatParam) paramsWire {
	t := cp.Temperature
	return paramsWire{Temperature: &t, Reasoning: cp.Reasoning, MaxTokens: cp.MaxTokens, MaxRounds: cp.MaxRounds}
}

// handleGetSessionParams GET /api/sessions/{id}/params — 返回当前生效参数与全局默认值。
func handleGetSessionParams(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "id")
	if !sessionOwned(uid, sid) {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	var cp chatParam
	cp.Load(cf.DB())
	cur := resolveChatParams(cp, loadSessionBaseline(uid, sid), nil)
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"current":  paramsOf(cur),
		"defaults": paramsOf(cp),
	})
}

func registerSessionParams() {
	hap.Register(api.New("/api/sessions/{id}/params").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("id").IsRequired().WithHelp("会话 ID"),
		).WithActions(requireLogin, handleGetSessionParams).WithHelp("读取会话当前参数与全局默认"),
	))
}
