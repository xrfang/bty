# vendor 模型接入：extra_hdr 与 UA 机制

---

## Vendor 自定义 HTTP Header 机制（extra_hdr）

## 数据流

`vendors.extra_hdr` 列存 `map[string]string` 的 JSON 序列化（`TEXT NOT NULL DEFAULT '{}'`）。

- **写**：`serve/api_vendors.go` 的 `handleCreateVendor` / `handleUpdateVendor` 接受 `extra_hdr` 参数，经 `parseExtraHeadersJSON` 校验（必须是合法 JSON object，空串视为 `{}`）后 `json.Marshal` 规范化存储。
- **读**：`handleListVendors` / `handleGetVendor` 返回前经 `decodeExtraHeadersField` 把 JSON 字符串解析回 `map[string]string`（前端期望 `Record<string, string>`）。非管理员路径 `stripVendorForUser` 已剥离该字段。
- **注入**：创建 `openai.Client` 时遍历 `m.ExtraHeaders`，每个 value 走 `expandHeader` 替换 `{session}` 后 `openai.WithHeader(k, expanded)`；**未配置 User-Agent 时注入后端默认 UA**（bty 身份）。

## 默认 User-Agent（后端专属）

UA 是 bty 作为 LLM 客户端发给 vendor API 的身份标识，**参数只能写在后端**（用户红线），前端 UI 不预填、不硬编码。

- `serve/vendor_client.go::defaultUserAgent()` 返回 `"bot.any " + ver.Version`（如 `bot.any 2612.0.1`，Version 构建时由 Makefile 注入）。
- 注入点：`newVendorClient` 与 `api_vendors.go` ListModels 路径，均用 `hasHeaderKey(eh, "User-Agent")`（大小写不敏感）判断——admin 在 extra_hdr 显式配了 User-Agent 则以其覆盖默认，否则注入默认。
- 前端 `DEFAULT_EXTRA_HEADERS` 已删除；创建/编辑 vendor 时 extra_hdr 默认空对象 `{}`。

## 变量插值 expandHeader

`serve/extra_headers.go`：`expandHeader(tpl string, vars map[string]string) string`。

- 语法 `{name}`，用 `strings.NewReplacer` 自实现（不用 `os.Expand`，避免 shell 语义）。
- 第一个变量 `session`；调用约定 `vars := map[string]string{"session": sid}`。
- **语义（2026-09-06 与用户确认）**：已定义的 name（含空值）替换为对应值；**未定义的 name 保留字面**（拼错变量名时花括号残留可见，便于第一现场定位配置错误）。
- vars 为空（len==0）时直接返回 tpl 不展开（vars 空 = 无任何定义 = 全部保留）。

## 三条注入路径（统一走 expandHeader）

| 路径 | sid | vars["session"] |
|---|---|---|
| runChat (aux_chat.go) | 真实 sid | 真实 sid |
| 标题生成 (aux_titles.go) | 真实 sid | 真实 sid |
| ListModels (api_vendors.go) | 无 | `""`（机制统一优先于错误归因） |

## 关键实现细节

- `modelInfo`（aux_profiles.go）有 `ExtraHeaders map[string]string` 字段；`GetModelByName` / `GetModelByTask` 的 SQL JOIN 取 `v.extra_hdr` 并扫描。
- `serve/vendor_client.go` 的 `newVendorClient(m *modelInfo, sid string, extraOpts ...openai.ClientOption) (*openai.Client, error)`：不用 reflect，直接构造 `[]openai.ClientOption`（`WithVendor` + `WithHeader`）传 `openai.New`。
- `api_vendors.go` ListModels 路径同样直接构造 opts（不 reflect）。
- 底层库（go.xrfang.cn/openai）导出 `ClientOption` + `WithHeader(key, value)`；headerTransport 跳过 req 已存在的同名 header。
- 依赖版本：go.mod 中 `go.xrfang.cn/openai` 当前为 v0.71.4（ClientOption 机制从 v0.59.0 起可用）。

## 前端

- `frontend/lib/api/admin.ts`：`Vendor.extra_hdr?: Record<string, string>`。
- `frontend/pages/agent/settings/vendor-view.tsx`：`ExtraHeadersEditor` 折叠组件（参考 ReasoningDialectMap）；空 key 自动滤除；非空 key/value 用 `validateExtraHeaders`（RFC 7230 token）校验，失败 toast 报错。
- 无默认 UA 预填：extra_hdr 从空对象开始，UA 由后端兜底注入（前端不硬编码 bty 身份参数）。

## 单元测试

`serve/extra_headers_test.go`（package serve 白盒）：
- `TestExpandHeader`：占位符替换边界（已定义含空值替换 / 未定义保留字面）
- `TestParseExtraHeadersJSON`：JSON 合法性校验
- `TestDecodeExtraHeadersField`：db 行 JSON → map
- `TestNewVendorClientExpandsSession`：httptest 起假 /models 上游，端到端验证 `{session}` 注入
- `TestNewVendorClientDefaultUserAgent`：未配 UA 时注入 `bot.any <ver.Version>`

---

## models/vendors 创建 API 的 UNIQUE 冲突处理约定

- models 创建（handleCreateModel）：用 `cf.DB().Exec` 普通 INSERT，捕获 `SQLITE_CONSTRAINT_UNIQUE` 返回 409"厂商+模型已存在"；失败 `panic(err)`。
  - 历史：曾用 `INSERT OR IGNORE` + `getModel(dbop.LastInsertId(res))`，重复插入时 LastInsertId 为 0 → `getModel(0)` 查空 → `recs[0]` panic（index out of range）。
- vendors 创建（handleCreateVendor）：`INSERT OR IGNORE` + `dbop.RowsAffected(res) == 0` → 409"供应商名称已存在"，**不要**改成 models 那种捕获错误的方式（两处风格不同，改动前先对齐语义）。
- getModel 现在对空结果返回 nil 兜底；调用方需自行处理 nil（handleGetModel 走 rows 长度检查，创建/更新路径依赖 409 前置）。
- 注意 `dbop.Exec` 失败会 panic（见 aux_sessions.go 注释），需要捕获错误时用 `cf.DB().Exec`。


---

## vendor/model 归属（owner_uid）

- `vendors.owner_uid`：`0` = 全局（管理员维护），非 0 = 该用户私有。唯一约束 `(owner_uid,name,charge_by)`，索引 `idx_vendors_owner_charge`。
- `models` **不加 owner_uid 列**，归属一律由所属 vendor 派生：查询统一 `SELECT m.*, v.owner_uid AS owner_uid FROM models m JOIN vendors v ON v.id=m.vendor_id`（`serve/api_models.go` 的 `modelCols/modelFrom/modelSelect`）。
- 可见性判定收敛在 `serve/aux_vendors.go`：`vendorVisibleTo(uid,isAdmin,ownerUID)`、`requireOwnedVendor(a,id)`（返回行 + 拒绝响应，写接口逐条调用）、`currentUserUID`、`currentUserIsAdmin`。
- 角色语义：**admin 只见全局、写一律落 owner_uid=0**（不提供个人配置）；非管理员 = 全局（active，strip 只读视图）+ 自己的行（完整可编辑视图）。他人行/停用全局行一律 404，非管理员写他人行 403。
- 聊天解析 `GetModelByName(db, uid, vendor, model)` 用 `v.owner_uid IN (0, uid)` + `ORDER BY (v.owner_uid = uid) DESC`：同名时个人版优先，杜绝借用他人 vendor/model。
- 旁路按全局隔离：配置复制（`api_config_copy.go` 查重/插入都带 owner_uid=0）、sync dump（`sync_fetch.go` 只导出全局）、token 价格列表、`aux_status.go` 的 llmStatus 就绪判定。
- 前端：`lib/api/admin.ts` 的 Vendor/Model 都有 `owner_uid`；设置页用 `pages/agent/settings/owner-badge.tsx`（`isGlobalOwned` / `OwnerBadge`）。个人/全局标记只有一处实现 `components/ui/personal-mark.tsx` 的 `PersonalMark`（绿色 `PersonFillIcon` + tooltip），聊天输入框（`chat/composer.tsx`）与设置页 `OwnerBadge` 都复用它：个人 = 图标，全局 = 中性文字徽标「全局」。新增第三处标记时不要再写一份。
- 新增列、换唯一约束这类需要重建表的变更，由升级流程整库重建自动完成（`assets/schema` 是唯一 DDL 权威），代码里没有兼容/迁移逻辑。

---

## 改 UNIQUE 约束与差异比对的盲区

- `internal/schema_check.go` 的 `readSchemaObjects` **跳过 `sqlite_*` 自动索引**，UNIQUE 约束（隐式 autoindex，sql 为 NULL）不在比对范围内。因此「只改 UNIQUE 约束、列与显式索引都没动」的变更 `DiffDB` 报 0 差异 → 不产 `.new`、不重建，旧唯一约束原样留在主库（静默半升级）。改 UNIQUE 时务必同时带一处比对能识别的变化（一般就是新增列），或按一次性运维 SQL 处理。
- 新增列、改列类型、删表、多余索引都会被 `DiffDB`/`DiffTasksDB` 识别并触发整库重建。重建用显式列名纯 INSERT 搬数据，旧库里比对残留的对象（如老的 `idx_vendors_name_charge`）随之消失——此时不需要人工 DROP INDEX。
- 旧库缺 `owner_uid` 的现场判据：`logs/log` 出现 `[dbop] ERR: ... no such column: owner_uid` + `PANIC`，`pragma_table_info('vendors')` 无该列。dbop 的 `QueryRow` 遇 SQL 错误直接 panic，`/api/status` 500；前端 `frontend/lib/api/status.ts` 的 `getLlmStatus()` 把失败降级成 `{status:1}`，于是聊天页显示"尚未配置 LLM"——看着像没配模型，实际是库结构没跟上。这种情况让升级流程重建，不要手改库。

---

## 「测试连接」实际发出的请求（排查 404 的入口）

按钮链路：前端 `frontend/pages/agent/settings/vendor-form.tsx` 的 `testVendorConnection` → `listVendorRemoteModels(targetId, ...)`（创建模式 `targetId="0"`，body 带 base_url+api_key）→ `POST /api/vendors/{id}/models/list` → `serve/api_vendors.go::handleListVendorModels` → `openai.Client.ListModels(ctx)`。

最终出网请求是 **`GET {base_url 去尾斜杠、剥掉 /chat/completions} + /models`**，实现在 `go.xrfang.cn/openai` 的 `list_models.go::resolveModelsURL`（`New()` 内部会先给 baseUrl 追加 `/chat/completions`，ListModels 再剥掉）。所以 base_url 填 `https://host/api/v1` 时测试打的是 `https://host/api/v1/models`。

错误文案映射：上游非 2xx 时 SDK 返回 `upstream status <code>: <body>`，`api_vendors.go` 以 `upstreamStatusPrefix` 解析，返回 HTTP 503 + `data.status`；body 为空时 mesg 是「上游 API 返回 N（无响应体）」，前端 `vendor-form.tsx` 有 status 时只显示「上游 API 返回 N」，detail 进 tooltip。**看到裸「上游 API 返回 404」基本可判定上游该路径无 /models 端点且响应体为空。**

### 火山方舟（ark.cn-beijing.volces.com）的坑（2026-11 实测定稿）

方舟按套餐拆分 Base URL：

| 前缀 | 用途 | 协议 | GET /models | 探测方式 |
|---|---|---|---|---|
| `/api/v3` | 常规按量付费 | OpenAI 兼容 | 有（无鉴权 401） | /models 可用 |
| `/api/plan/v3` | Agent Plan 套餐 | **同时支持 Chat Completions 与 Responses**（网关按请求路由，实测 chat/completions 200） | **无**（有效 key 实测 404 空体） | 降级用 chat/completions 发 max_tokens=1 最小请求；模型列表官方走控制面 API `ListAgentPlanVirtualModelID`（按订阅档位返回），数据面无此接口 |
| `/api/coding/v3` | Coding Plan 套餐 | OpenAI 兼容 | 有，200，动态目录随账号 entitlement | /models 可用；官方别名 `ark-code-latest` |

- Coding Plan 的 Anthropic 协议前缀是 `/api/coding`（无 /v3），Claude Code 类工具用。
- Coding Plan key 打 `/api/v3` **不消耗套餐额度、按量另计费**；Agent Plan key 打 `/api/v3` 直接 401（两套 key 不通用）。
- `/api/plan/v3/chat/completions` 模型不支持时返回 404 + `UnsupportedModel: The requested model does not support the agent plan feature`（结构化 JSON，有响应体）。实测 200 的模型：doubao-seed-2.1-turbo、doubao-seed-2.0-mini、deepseek-v4-flash。
- **404 在方舟不等于路径不存在**，要先看响应体：空体=路径不存在，有 JSON error=业务层拒绝。

### 坑：模型配置页「保存时验证模型可用性」会放过错误模型名

现象：模型名末位去掉一个字符（如 `kimi-2.8-preview` → `kimi-2.8-previe`）保存前校验不报错，真聊时气泡里显示上游原文 `The requested model does not support the agent plan feature`。

根因不在请求（verify 与真聊打的是同一个 URL、同一个 model 字符串、同一份鉴权，上游回同一份 404 结构化 JSON），而在**响应的包装与判定**：

1. 后端 `serve/api_vendors.go::probeViaChatCompletion` 把「上游 404 且有响应体」这种否定结论包装成 **HTTP 200 + data.hint=「模型 X 不被上游支持」**，并丢弃上游 `error.message`。看 HTTP 状态码的调用方会以为是成功。
2. `/models` 那跳的同类分支更越界：只要 404 有体且带了 model 参数，就直接断言「模型不被上游支持」，连探测都不做。
3. 前端 `useModelVerify`（`frontend/pages/agent/settings/model-form.tsx`）只判 `throw`，`listVendorRemoteModels` 不 throw 就 `setVerifyOk(true)` 并 `return null`（放行），把 hint 当「降级探测通过」。
4. 真聊链路是如实失败的：SDK `client.go` 非 200 即 panic(状态+body)，`serve/aux_chat.go::errCategory` 命中 4xx → 「请求被拒绝」+ `parseErrorBody` 取出的上游原文。

修的方向：`model != ""` 且上游明确拒绝时后端必须返回非 2xx（或显式的 `model_supported=false` 字段），前端按显式字段判定，不要用「hint 是否存在」当通过标志；顺手把上游 error.message 透传到 help。注意 `model == ""` 的纯列表调用（`vendor-form.tsx` 测试连接、模型下拉）必须保持 200+hint 语义。
