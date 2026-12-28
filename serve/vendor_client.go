package serve

import (
	"strings"

	"bty/internal"

	"go.xrfang.cn/openai"
)

// defaultUserAgent 返回 bty 调用 LLM vendor 时的默认 User-Agent（bty 自身身份 + 版本）。
// vendor 在 extra_hdr 中显式配置了 User-Agent 时以配置为准。
func defaultUserAgent() string {
	return "bot.any " + internal.Version()
}

// hasHeaderKey 大小写不敏感判断 headers 中是否已存在 key（HTTP header 名不区分大小写）。
func hasHeaderKey(headers map[string]string, key string) bool {
	for k := range headers {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

// newVendorClient 基于 modelInfo 创建 openai.Client，自动把 m.ExtraHeaders 应用为
// 每个请求的 HTTP header。value 先经 expandHeader 替换变量（vars["session"]=sid），
// 再走 openai.WithHeader；同名 header 后写覆盖前写，req 上已有的同名 header 由
// headerTransport 内部保护（不覆盖 SDK 内部 Authorization/Accept/Content-Type）。
// 未配置 User-Agent 时注入后端默认 UA（bty 身份）。
//
// sid 可空：ListModels 路径无 session id，{session} 变量会被替换为空串（机制统一优先于错误归因）。
func newVendorClient(m *modelInfo, sid string, extraOpts ...openai.ClientOption) (*openai.Client, error) {
	opts := []openai.ClientOption{openai.WithVendor(m.Vendor)}
	opts = append(opts, extraOpts...)
	vars := map[string]string{"session": sid}
	for k, v := range m.ExtraHeaders {
		opts = append(opts, openai.WithHeader(k, expandHeader(v, vars)))
	}
	if !hasHeaderKey(m.ExtraHeaders, "User-Agent") {
		opts = append(opts, openai.WithHeader("User-Agent", defaultUserAgent()))
	}
	return openai.New(m.APIKey, m.BaseURL, opts...)
}
