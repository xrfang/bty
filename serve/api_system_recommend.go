package serve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// recResp 是 GET /api/system/recommend 的响应体。
type recResp struct {
	System recSystem  `json:"system"`
	Groups []recGroup `json:"groups"`
}

// recByID 把静态目录按条目 ID 索引，供请求参数校验用。
func recByID() map[string]recItem {
	m := make(map[string]recItem, 24)
	for _, g := range recGroups {
		for _, it := range g.Items {
			m[it.ID] = it
		}
	}
	return m
}

// handleGetRecommend GET /api/system/recommend — 返回当前系统指纹与推荐套餐目录
// （每个条目带 installed 标记）。
func handleGetRecommend(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return hap.Reply(http.StatusOK).WithData(recResp{
		System: detectSystem(),
		Groups: recCatalog(),
	})
}

// recItemsParam 取 items 参数：JSON 字符串数组（hap 会拆成多个值，或整段 JSON 文本）
// 或逗号分隔的 ID 串，统一成 ID 列表。
func recItemsParam(a *arg.Args) ([]string, error) {
	out := make([]string, 0, 8)
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	for _, v := range arg.Gets[string](a, "items") {
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, "[") {
			var arr []string
			if err := json.Unmarshal([]byte(v), &arr); err != nil {
				return nil, fmt.Errorf("items 不是合法的 JSON 字符串数组: %v", err)
			}
			for _, s := range arr {
				add(s)
			}
			continue
		}
		for s := range strings.SplitSeq(v, ",") {
			add(s)
		}
	}
	return out, nil
}

// handlePostInstallCmd POST /api/system/install-command — 按勾选条目生成一条安装命令。
// 未知条目返回 400；生成失败（模型不可用/输出不合规）仍返回 200，结果体的 error 非空
// 并附 manual（需手动安装的条目名），前端据此提示用户。
func handlePostInstallCmd(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	ids, err := recItemsParam(a)
	if err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("%v", err)
	}
	catalog := recByID()
	seen := map[string]bool{}
	items := make([]recItem, 0, len(ids))
	for _, id := range ids {
		it, ok := catalog[id]
		if !ok {
			return hap.Reply(http.StatusBadRequest).WithHelp("未知的软件条目: %s", id)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if recInstalled(id) {
			continue
		}
		items = append(items, it)
	}
	if len(items) == 0 {
		return hap.Reply(http.StatusBadRequest).WithHelp("没有需要安装的软件（未勾选或所选条目都已安装）")
	}
	req := installCmdRequest{
		Items:  ids,
		Vendor: strings.TrimSpace(arg.Get[string](a, "vendor")),
		Model:  strings.TrimSpace(arg.Get[string](a, "model")),
	}
	res := generateInstallCmd(currentUserUID(a), detectSystem(), items, req)
	return hap.Reply(http.StatusOK).WithData(res)
}

func registerRecommend() {
	hap.Register(api.New("/api/system/recommend").WithHandlers(
		handler.GET().WithActions(requireLogin, handleGetRecommend).WithHelp("推荐软件套餐清单与当前系统指纹"),
	))

	hap.Register(api.New("/api/system/install-command").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("items").IsRequired().WithHelp(`勾选的条目 ID：JSON 数组（如 ["pandoc","git"]）或逗号分隔串`),
			param.New[string]("vendor").WithHelp("当前会话使用的供应商名（可选，用于挑生成命令的模型）"),
			param.New[string]("model").WithHelp("当前会话使用的模型名（可选，用于挑生成命令的模型）"),
		).WithActions(requireLogin, handlePostInstallCmd).WithHelp("按勾选条目生成一条整合式系统包安装命令"),
	))
}
